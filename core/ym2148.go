package msx

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/serialstream"
)

const (
	ym2148TXReady   byte = 0x01
	ym2148RXReady   byte = 0x02
	ym2148Overrun   byte = 0x10
	ym2148Framing   byte = 0x20
	ym2148TXEnable  byte = 0x01
	ym2148TXIRQ     byte = 0x02
	ym2148RXEnable  byte = 0x04
	ym2148RXIRQ     byte = 0x08
	ym2148ResetErr  byte = 0x10
	ym2148Reset     byte = 0x80
	ym2148CharTicks      = MasterClockNumerator / 3125 // 10 bits at 31,250 baud
)

// ym2148SerialClock keeps both the fractional tick and absolute start of each
// character when consecutive bytes share the same wire.
type ym2148SerialClock struct {
	deadline, remainder uint64
}

func (c *ym2148SerialClock) start(tick uint64, continuous bool) {
	if !continuous {
		c.remainder = MasterClockDenominator - 1
	}
	scaled := ym2148CharTicks + c.remainder
	c.deadline = tick + scaled/MasterClockDenominator
	c.remainder = scaled % MasterClockDenominator
}

type ym2148 struct {
	port         byteport.Port
	command      byte
	flags        byte
	tx, buffer   byte
	buffered     bool
	txClock      ym2148SerialClock
	rxClock      ym2148SerialClock
	rxWord       byteport.Word
	rx           byte
	receiveQueue *serialReceiveQueue[byteport.Word]
}

func (u *ym2148) status() byte {
	status := u.flags
	if u.command&ym2148TXEnable != 0 && !u.buffered {
		status |= ym2148TXReady
	}
	return status
}

func (u *ym2148) irq() bool {
	status := u.status()
	return u.command&ym2148TXIRQ != 0 && status&ym2148TXReady != 0 ||
		u.command&ym2148RXIRQ != 0 && status&ym2148RXReady != 0
}

func (u *ym2148) next() uint64 {
	next := u.receiveQueue.next()
	if u.txClock.deadline != 0 {
		next = min(next, u.txClock.deadline)
	}
	if u.rxClock.deadline != 0 {
		next = min(next, u.rxClock.deadline)
	}
	return next
}

func (u *ym2148) configure(value byte, tick uint64) {
	resident := u.receiveCount()
	if value&ym2148Reset != 0 {
		reset := ym2148{port: u.port, receiveQueue: u.receiveQueue}
		if u.receiveQueue != nil {
			reset.rxClock, reset.rxWord = u.rxClock, u.rxWord
		}
		*u = reset
		u.receiveQueue.reconfigure(tick, 0, false, resident)
		return
	}
	if value&ym2148ResetErr != 0 {
		u.flags &^= ym2148Overrun | ym2148Framing
	}
	u.command = value &^ ym2148ResetErr
	if value&ym2148TXEnable == 0 {
		u.txClock.deadline, u.buffered = 0, false
	}
	if value&ym2148RXEnable == 0 {
		if u.receiveQueue == nil {
			u.rxClock.deadline = 0
		}
		u.flags &^= ym2148RXReady
	}
	u.receiveQueue.reconfigure(tick, (ym2148CharTicks+MasterClockDenominator-1)/MasterClockDenominator,
		u.command&ym2148RXEnable != 0, resident-u.receiveCount())
}

func (u *ym2148) transmit(value byte, tick uint64) {
	if u.command&ym2148TXEnable == 0 {
		return
	}
	if u.txClock.deadline == 0 {
		u.tx = value
		u.txClock.start(tick, false)
	} else if !u.buffered {
		u.buffer, u.buffered = value, true
	}
}

func (u *ym2148) read(tick uint64) byte {
	value := u.rx
	ready := u.flags&ym2148RXReady != 0
	u.flags &^= ym2148RXReady
	if ready {
		u.receiveQueue.read(tick)
		u.presentReceive(tick)
		if u.receiveQueue != nil {
			u.stageRX(tick, false)
		}
	}
	return value
}

func (u *ym2148) stageRX(tick uint64, continuous bool) {
	if u.port != nil && u.rxClock.deadline == 0 && u.command&ym2148RXEnable != 0 && u.receiveQueue.space(1) {
		if word, ok := u.port.Receive(); ok {
			u.rxWord = word
			u.rxClock.start(tick, continuous)
		}
	}
}

func (u *ym2148) advance(tick uint64) {
	for next := u.next(); next <= tick; next = u.next() {
		if u.txClock.deadline == next {
			word := byteport.Word{Valid: true, Data: u.tx}
			if p, ok := u.port.(serialstream.Port); ok {
				p.SendAt(word, next, ym2148CharTicks/MasterClockDenominator)
			} else if u.port != nil {
				u.port.Send(word)
			}
			u.txClock.deadline = 0
			if u.buffered {
				u.tx, u.buffered = u.buffer, false
				u.txClock.start(next, true)
			}
		}
		received := u.rxClock.deadline == next
		if received {
			if !u.rxWord.Valid || u.rxWord.Faults != 0 {
				u.flags |= ym2148Framing
			} else if u.receiveQueue == nil {
				u.latchReceive(u.rxWord)
			} else {
				u.receiveQueue.add(next, u.rxWord)
			}
			u.rxClock.deadline = 0
		}
		u.presentReceive(next)
		if received {
			u.stageRX(next, true)
		}
	}
	u.stageRX(tick, false)
}

func (u *ym2148) receiveCount() int {
	if u.flags&ym2148RXReady != 0 {
		return 1
	}
	return 0
}

func (u *ym2148) presentReceive(tick uint64) {
	if u.receiveQueue != nil {
		u.receiveQueue.present(tick, u.receiveCount(), 0, u.command&ym2148RXEnable != 0, u.latchReceive)
	}
}

func (u *ym2148) latchReceive(word byteport.Word) {
	if u.flags&ym2148RXReady != 0 {
		u.flags |= ym2148Overrun
	}
	u.flags |= ym2148RXReady
	u.rx = word.Data
}
