package msx

import (
	"context"
	"time"

	"go.one-one.info/clock/mono"
	sn "go.one-one.info/sn-go"
)

// Host requests are submitted and completed on the machine lane. The worker
// gets only the operation and its private buffers. A single worker at a time
// preserves order across the file and controller views of mounted storage.
type hostRequest struct {
	work, complete func()
}

type hostIOQueue struct {
	queued  []hostRequest
	storage *hostWork
	tasks   []*hostWork
	wake    chan struct{}
	clock   func(time.Time) uint64
}

type hostWork struct {
	done       <-chan struct{}
	complete   func()
	cancel     context.CancelFunc
	finishedAt time.Time
}

func (q *hostIOQueue) readyAt(w *hostWork) uint64 {
	if w == nil {
		return sn.MaxUint64
	}
	select {
	case <-w.done:
		if q.clock != nil {
			return q.clock(w.finishedAt)
		}
		return 0
	default:
		return sn.MaxUint64
	}
}

// EnableHostIO selects worker execution for a machine paced by a host clock.
// Deterministic machines execute host requests inline at the guest boundary.
func (m *Machine) EnableHostIO() {
	if m.hostIO == nil {
		m.hostIO = &hostIOQueue{wake: make(chan struct{}, 1)}
	}
}

// SetHostIOClock uses the frontend's monotonic epoch for worker completions.
// Set it on the machine lane, including when reanchoring after a pause.
func (m *Machine) SetHostIOClock(tickAt func(time.Time) uint64) {
	m.EnableHostIO()
	m.hostIO.clock = tickAt
}

func (m *Machine) HostIOEnabled() bool { return m.hostIO != nil }

// HostIOPending is sampled on the machine lane before changing mounted media.
func (m *Machine) HostIOPending() bool {
	return m.hostIO != nil && m.hostIO.storage != nil
}

// HostIOWake signals that a worker has published a completion for the lane.
// The frontend consumes notifications. A checkpoint reached under an older
// budget may be too early to deliver the completion.
func (m *Machine) HostIOWake() <-chan struct{} {
	if m.hostIO == nil {
		return nil
	}
	return m.hostIO.wake
}

// QueueHostIO executes work without access to the machine. complete runs on
// the machine lane at a virtual clock checkpoint.
func (m *Machine) QueueHostIO(work, complete func()) {
	q := m.hostIO
	if q == nil {
		work()
		complete()
		return
	}
	q.queued = append(q.queued, hostRequest{work, complete})
	q.start()
}

func (q *hostIOQueue) start() {
	if q.storage != nil || len(q.queued) == 0 {
		return
	}
	job := q.queued[0]
	q.queued[0] = hostRequest{}
	q.queued = q.queued[1:]
	q.storage = q.launch(job, nil)
}

func (q *hostIOQueue) launch(job hostRequest, cancel context.CancelFunc) *hostWork {
	done := make(chan struct{})
	w := &hostWork{done: done, complete: job.complete, cancel: cancel}
	go func() {
		job.work()
		w.finishedAt = mono.Mark()
		close(done)
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}()
	return w
}

// pollHostIO delivers due completions and returns the next known guest tick.
func (m *Machine) pollHostIO() uint64 {
	q := m.hostIO
	if q == nil || q.storage == nil && len(q.tasks) == 0 {
		return sn.MaxUint64
	}
	now := m.MasterTicks()
	storageDue := q.readyAt(q.storage)
	for storageDue != sn.MaxUint64 && storageDue <= now {
		m.recordSchedulerEvent(schedulerStorage, storageDue)
		q.storage.complete()
		q.storage = nil
		q.start()
		storageDue = q.readyAt(q.storage)
	}
	next := storageDue
	for i := 0; i < len(q.tasks); {
		task := q.tasks[i]
		due := q.readyAt(task)
		if due == sn.MaxUint64 || due > now {
			next = min(next, due)
			i++
			continue
		}
		copy(q.tasks[i:], q.tasks[i+1:])
		q.tasks[len(q.tasks)-1] = nil
		q.tasks = q.tasks[:len(q.tasks)-1]
		task.cancel()
		m.recordSchedulerEvent(schedulerHostTask, due)
		task.complete()
	}
	return next
}

// AwaitHostIO holds the CPU at a synchronous service boundary. The machine
// continues to clock devices and update interrupt lines during the wait. The
// CPU can acknowledge a pending interrupt once the service releases the bus.
func (m *Machine) AwaitHostIO(work func(), complete func() TrapDisposition) TrapDisposition {
	if m.hostIO == nil {
		work()
		return complete()
	}
	m.QueueHostIO(work, m.holdForHostCompletion(complete))
	return TrapContinue
}

// AwaitHostTask waits for an independent operation, such as a frame sent by
// an Ethernet backend. It shares the lane's wakeup with storage completions.
func (m *Machine) AwaitHostTask(ctx context.Context, work func(context.Context), complete func() TrapDisposition) TrapDisposition {
	q := m.hostIO
	if q == nil {
		work(ctx)
		return complete()
	}
	ctx, cancel := context.WithCancel(ctx)
	job := hostRequest{func() { work(ctx) }, m.holdForHostCompletion(complete)}
	q.tasks = append(q.tasks, q.launch(job, cancel))
	return TrapContinue
}

func (m *Machine) holdForHostCompletion(complete func() TrapDisposition) func() {
	release := m.HoldCPU()
	return func() {
		release()
		finishTrap(m, complete())
	}
}

// HoldCPU suspends instruction issue while the machine continues to clock its
// devices. Acquire and release the hold on the machine lane.
func (m *Machine) HoldCPU() (release func()) {
	m.cpuHolds++
	if m.schedule.running {
		m.setCPUSliceLimit(m.MasterTicks())
	}
	return func() { m.cpuHolds-- }
}

func (m *Machine) cpuExecutionHeld() bool {
	return m.cpuHolds != 0
}

func (m *Machine) holdCPUUntil(tick uint64) {
	m.clockTicks, m.clockCycle = tick, m.CPU.Cycles
}

// CloseHostIO drains outstanding requests on the stopped machine before its
// owner closes or replaces storage. Completions also publish ownership of
// newly opened handles so the service can close them during teardown.
func (m *Machine) CloseHostIO() {
	q := m.hostIO
	if q == nil {
		return
	}
	q.clock = nil // The stopped machine drains work without advancing guest time.
	for m.HostIOPending() || len(q.tasks) != 0 {
		m.pollHostIO()
		if m.HostIOPending() || len(q.tasks) != 0 {
			for _, task := range q.tasks {
				task.cancel()
			}
			<-q.wake
		}
	}
	m.hostIO = nil
}
