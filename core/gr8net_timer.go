package msx

import sn "go.one-one.info/sn-go"

const (
	gr8TimerControl = 0xea
	gr8TimerLow     = 0xeb
	gr8TimerHigh    = 0xed
)

const (
	gr8TimerRun byte = 1 << iota
	gr8TimerReset
	gr8TimerHz
	gr8TimerWatchdog
	gr8TimerIRQEnable
	gr8TimerMSXClock
	gr8TimerError
	gr8TimerINT
)

const (
	gr8TimerFastHz = 10_000_000
	gr8TimerWrap   = 1 << 24
	// An internal quantum is 1/11 of a master tick. Both clocks are exact
	// on this grid, including recurring 10 MHz edges between master ticks.
	gr8TimerQuanta = MasterClockDenominator
	gr8TimerFast   = MasterClockNumerator / gr8TimerFastHz
	gr8TimerSlow   = MasterTicksPerTState * gr8TimerQuanta
)

// GR8NET Programmer's Guide §11.5.1. The reload value and a guest read
// snapshot use separate latches. Only the master-tick boundary rounds time.
type gr8NetTimer struct {
	control         byte
	writeLatch      uint32
	reload          uint32
	readLatch       uint32
	deadline        uint64
	remaining       uint64
	watchdogStopped bool
}

func (t *gr8NetTimer) clockStep() uint64 {
	if t.control&(gr8TimerHz|gr8TimerMSXClock) == gr8TimerMSXClock {
		return gr8TimerSlow
	}
	return gr8TimerFast
}

func (t *gr8NetTimer) period() uint64 {
	counts := uint64(t.reload)
	if t.control&gr8TimerHz != 0 {
		hz := uint64(uint16(t.reload))
		if hz == 0 {
			hz = 0xffff
		}
		counts = (gr8TimerFastHz + hz/2) / hz
	} else if counts == 0 {
		counts = gr8TimerWrap
	}
	return counts * t.clockStep()
}

func (t *gr8NetTimer) advance(now uint64) {
	if t.control&gr8TimerRun == 0 || now < t.deadline {
		return
	}
	period := t.period()
	elapsed := now - t.deadline
	missed := t.control&gr8TimerINT != 0 || elapsed >= period
	t.control |= gr8TimerINT
	if missed {
		t.control |= gr8TimerError
		if t.control&(gr8TimerWatchdog|gr8TimerIRQEnable) == gr8TimerWatchdog|gr8TimerIRQEnable {
			t.control &^= gr8TimerRun
			t.remaining = 0
			t.watchdogStopped = true
			return
		}
	}
	// Coalesce elapsed periods into the sticky status bits, retaining phase.
	t.deadline = now + (period - elapsed%period)
}

func (t *gr8NetTimer) read(reg byte, tick uint64) byte {
	now := tick * gr8TimerQuanta
	switch reg {
	case gr8TimerControl:
		t.advance(now)
		return t.control
	case gr8TimerLow:
		t.advance(now)
		remaining := t.remaining
		if t.control&gr8TimerRun != 0 {
			remaining = t.deadline - now
		}
		step := t.clockStep()
		t.readLatch = uint32((remaining+step-1)/step) & (gr8TimerWrap - 1)
	}
	return byte(t.readLatch >> (8 * (reg - gr8TimerLow)))
}

func (t *gr8NetTimer) writeCount(reg, value byte, tick uint64) {
	shift := 8 * (reg - gr8TimerLow)
	t.writeLatch = t.writeLatch&^(0xff<<shift) | uint32(value)<<shift
	if reg == gr8TimerHigh {
		t.advance(tick * gr8TimerQuanta)
		t.reload = t.writeLatch
	}
}

func (t *gr8NetTimer) writeControl(value byte, tick uint64) {
	const flags = gr8TimerError | gr8TimerINT
	now := tick * gr8TimerQuanta
	t.advance(now)
	if t.control&gr8TimerRun != 0 {
		t.remaining = t.deadline - now
	}
	oldStep := t.clockStep()
	t.control = (value &^ (flags | gr8TimerReset)) | (t.control & flags &^ value)
	if value&gr8TimerINT != 0 {
		t.watchdogStopped = false
	}
	if value&gr8TimerReset != 0 {
		t.control &^= flags
		t.watchdogStopped = false
		t.remaining = t.period()
	} else if newStep := t.clockStep(); newStep != oldStep {
		t.remaining = ((t.remaining + oldStep - 1) / oldStep) * newStep
	}
	if t.control&gr8TimerRun != 0 {
		if t.remaining == 0 {
			t.remaining = t.period()
		}
		t.deadline = now + t.remaining
	}
}

func (t *gr8NetTimer) interruptPending(tick uint64) bool {
	if t.control&gr8TimerIRQEnable == 0 {
		return false
	}
	t.advance(tick * gr8TimerQuanta)
	return t.control&gr8TimerINT != 0 && !t.watchdogStopped
}

func (t *gr8NetTimer) nextIRQ() uint64 {
	const armed = gr8TimerRun | gr8TimerIRQEnable
	if t.control&armed != armed || t.watchdogStopped {
		return sn.MaxUint64
	}
	if t.control&gr8TimerINT != 0 && t.control&gr8TimerWatchdog == 0 {
		return sn.MaxUint64
	}
	return 1 + (t.deadline-1)/gr8TimerQuanta
}
