package msx

import (
	"time"

	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/i8251"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

// SerialReceiveConfig enables an external receive queue for each virtual
// serial endpoint. Capacity counts waiting characters beyond the chip FIFO.
// A zero Grace uses the chip's normal receive behavior.
type SerialReceiveConfig struct {
	Grace    time.Duration
	Capacity int
}

// The chip holds copies of the visible prefix. During overflow grace, only
// reads advance that prefix. Outside grace, clearing the hardware latch or
// FIFO also discards its copies from the queue.
type serialReceiveQueue[T any] struct {
	words          []T
	head, count    int
	chipLimit      int
	hardwarePrefix int // unread hardware words from before attachment
	grace          uint64
	deadline       uint64
	expired        bool
	restarting     bool
	resumeAt       uint64
}

func newSerialReceiveQueue[T any](config SerialReceiveConfig, hardwareLimit, resident, batch int) *serialReceiveQueue[T] {
	if config.Grace <= 0 {
		return nil
	}
	capacity := config.Capacity
	if capacity <= 0 {
		capacity = 4096
	}
	ticks := pcm.MulDiv64(uint64(config.Grace), MasterClockNumerator, MasterClockDenominator*uint64(time.Second))
	return &serialReceiveQueue[T]{
		// Leave room for the rest of a receive batch even if its first
		// word fills the queue.
		words: make([]T, hardwareLimit+capacity+batch-1), chipLimit: hardwareLimit,
		hardwarePrefix: resident, grace: max(1, ticks),
	}
}

func (q *serialReceiveQueue[T]) space(needed int) bool {
	return q == nil || len(q.words)-q.count >= needed
}

func (q *serialReceiveQueue[T]) add(now uint64, word T) {
	q.words[(q.head+q.count)%len(q.words)] = word
	q.count++
	q.arm(now)
}

func (q *serialReceiveQueue[T]) arm(now uint64) {
	if q.deadline == 0 && !q.expired && q.count+q.hardwarePrefix > q.chipLimit {
		q.deadline = networkDeadline(now, q.grace)
	}
}

func (q *serialReceiveQueue[T]) next() uint64 {
	next := uint64(sn.MaxUint64)
	if q != nil {
		if q.deadline != 0 {
			next = q.deadline
		}
		if q.resumeAt != 0 {
			next = min(next, q.resumeAt)
		}
	}
	return next
}

// Reoffering a retained word after receiver initialization takes a character
// time, just like a new word on the line. This leaves a newly enabled data
// register empty during the firmware's initialization reads.
func (q *serialReceiveQueue[T]) reconfigure(now, period uint64, enabled bool, cleared int) {
	if q == nil {
		return
	}
	if cleared > 0 && (q.deadline == 0 || now >= q.deadline) {
		dropped := min(q.count, max(0, cleared-q.hardwarePrefix))
		q.head = (q.head + dropped) % len(q.words)
		q.count -= dropped
		q.hardwarePrefix = max(0, q.hardwarePrefix-cleared)
	}
	if q.count == 0 {
		q.restarting, q.resumeAt = false, 0
	}
	if q.count != 0 && (cleared > 0 || !enabled && q.resumeAt != 0) {
		q.restarting, q.resumeAt = true, 0
	}
	if enabled && q.restarting && period != 0 {
		q.restarting, q.resumeAt = false, networkDeadline(now, period)
	}
}

// drop removes index zero or one. The YM3802 preserves its first FIFO word
// on overrun, so its native overflow path discards index one.
func (q *serialReceiveQueue[T]) drop(index int) {
	if index == 1 {
		q.words[(q.head+1)%len(q.words)] = q.words[q.head]
	}
	q.head = (q.head + 1) % len(q.words)
	q.count--
}

func (q *serialReceiveQueue[T]) read(now uint64) {
	if q == nil {
		return
	}
	if q.hardwarePrefix != 0 {
		q.hardwarePrefix--
	} else if q.count != 0 {
		q.drop(0)
	}
	q.deadline, q.expired = 0, false
	q.arm(now)
}

func (q *serialReceiveQueue[T]) present(now uint64, resident, discard int, enabled bool, deliver func(T)) {
	if q == nil {
		return
	}
	if q.deadline != 0 && now >= q.deadline {
		q.deadline, q.expired = 0, true
	}
	q.hardwarePrefix = min(q.hardwarePrefix, resident)
	if q.resumeAt != 0 && now >= q.resumeAt {
		q.resumeAt = 0
	}
	if !enabled || q.restarting || q.resumeAt != 0 {
		return
	}
	for resident-q.hardwarePrefix < q.count {
		full := resident == q.chipLimit
		if full && !q.expired {
			break
		}
		deliver(q.words[(q.head+resident-q.hardwarePrefix)%len(q.words)])
		switch {
		case !full:
			resident++
		case discard < q.hardwarePrefix:
			q.hardwarePrefix--
		default:
			q.drop(discard - q.hardwarePrefix)
		}
	}
}

func i8251ReceiveReady(u *i8251.USART) bool {
	return u.Command&4 != 0 && u.Factor() != 0
}

func i8251Resident(u *i8251.USART) int {
	if u.Status()&i8251.RxReady != 0 {
		return 1
	}
	return 0
}

func (q *serialReceiveQueue[T]) waiting(resident int) int {
	if q == nil {
		return 0
	}
	return max(0, q.count-max(0, resident-q.hardwarePrefix))
}

func present8251(u *i8251.USART, q *serialReceiveQueue[byteport.Word], now uint64) {
	if q != nil {
		q.present(now, i8251Resident(u), 0, i8251ReceiveReady(u), u.Receive)
	}
}

func receive8251(u *i8251.USART, q *serialReceiveQueue[byteport.Word], now uint64, word byteport.Word) {
	if q == nil || !word.Valid {
		u.Receive(word)
		return
	}
	q.add(now, word)
	present8251(u, q, now)
}

func read8251(u *i8251.USART, q *serialReceiveQueue[byteport.Word], now uint64) byte {
	ready := q != nil && i8251Resident(u) != 0
	value := u.ReadData()
	if ready {
		q.read(now)
		present8251(u, q, now)
	}
	return value
}
