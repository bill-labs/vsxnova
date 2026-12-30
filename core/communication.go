package msx

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/serialstream"
)

type clockedNetworkInput interface {
	AdmitInput()
	ReceiveAdmittedFrame() (serialstream.Frame, bool)
}

type queuedNetworkWords interface {
	PendingInputWords() int
}

// AdmitNetworkInput makes completed host input available at a paced boundary.
// Call after the host clock has reached MasterTicks, including a deferred IN.
func (m *Machine) AdmitNetworkInput() {
	b := m.activeNetworkBuffer()
	if b == nil || !b.checkpointsInput() {
		return
	}
	if b.clockInput != nil {
		b.clockInput.AdmitInput()
	}
	if b.rawPending != nil {
		b.rawAdmitted = b.rawPending()
	}
	b.rxCheckedAt = m.MasterTicks()
	b.rxUnobserved = false
}

// DeferInput stops at the port cycle when an unchecked RX opportunity can
// change its result. The host can wait without holding the machine lane.
func (m *Machine) DeferInput(port uint16) bool {
	if !m.schedule.paced {
		return false
	}
	b := m.activeNetworkBuffer()
	if b == nil || !b.checkpointsInput() {
		return false
	}
	tick := m.MasterTicks()
	if tick <= b.rxCheckedAt || b.player.Queued() != 0 || b.rawAdmitted != 0 || b.rxCount != 0 {
		return false
	}
	if n := m.Serial; n != nil {
		return byte(port)-n.base <= 1 && n.UART.Command&4 != 0 && n.receiveCharacterTicks() != 0 &&
			(n.rxClockDirty || tick >= serialMasterTick(n.rxReadyAt))
	}
	if p := byte(port); p >= 0x08 && p <= 0x0f && m.Network.Chip.receiveEnabled() && tick >= masterFromYM(m.Network.rxReadyAt) {
		switch m.Network.Chip.address(p) {
		case 0, 2, 0x34, 0x36:
			return true
		}
	}
	return false
}

func (b *networkBuffer) streamReady(tick, period uint64) bool {
	if p, ok := b.port.(serialstream.Port); ok {
		return b.player.Ready(tick, period, p.ReceiveFrame)
	}
	return false
}

func (b *networkBuffer) inputPeriod(fallback uint64) uint64 {
	if _, ok := b.port.(serialstream.Port); ok {
		return b.player.Period(fallback)
	}
	return fallback
}

func (m *Machine) inputCharacterPeriod() uint64 {
	if n := m.Serial; n != nil {
		return serialMasterTick(uint64(n.Timer.Channels[0].Period()) * n.UART.CharacterClocks())
	}
	if n := m.Network; n != nil {
		return masterFromYM(ymBitPeriod(n.Chip.regs[0x24]) * uint64(ymFrameBits(n.Chip.regs[0x25])))
	}
	return 0
}

func (m *Machine) receiveNetworkInput(b *networkBuffer) (byteport.Word, bool) {
	if p, ok := b.port.(serialstream.Port); ok {
		tick, period := m.MasterTicks(), m.inputCharacterPeriod()
		pull := p.ReceiveFrame
		if m.schedule.paced && b.clockInput != nil {
			pull = b.clockInput.ReceiveAdmittedFrame
		}
		word, ok := b.player.Receive(tick, period, pull)
		if ok {
			// Stage the next wire deadline while its data is already local.
			// Discovering it only at the following UART opportunity would
			// mistake instruction overshoot for a late transport arrival.
			b.player.Ready(tick, period, pull)
		} else if m.schedule.paced && b.clockInput != nil && b.player.Deadline() == 0 && tick > b.rxCheckedAt {
			// The next RX slot is still open to host input. Keep it due for
			// the next admission without repeatedly cutting the CPU budget.
			b.rxUnobserved = true
		}
		return word, ok
	}
	if m.schedule.paced && b.rawPending != nil {
		if b.rxCount != 0 {
			return b.take()
		}
		if b.rawAdmitted != 0 {
			b.rawAdmitted--
			return b.port.Receive()
		}
		b.rxUnobserved = m.MasterTicks() > b.rxCheckedAt
		return byteport.Word{}, false
	}

	return b.receive()
}

func (m *Machine) refreshCommunicationRead() {
	// The current /INT or RX state cannot acquire another completed word
	// before the scheduled local character opportunity. Polling status in a
	// tight guest loop must not re-enter host transport/clock work in between.
	m.pollNetworkPort()
}

// uartStatusBeforeDeadline is valid for latched status registers only. The
// admitted slice includes UART transitions and receive service slots. Compare
// the bus timestamp so an instruction crossing the limit still services them.
func (m *Machine) uartStatusBeforeDeadline() bool {
	return m.schedule.running && m.CPU.EventCycles() < m.schedule.limitCycles
}

func nextReceiveSlot(slot, now, period uint64, clocked bool) uint64 {
	if clocked && period != 0 {
		// A host checkpoint can be several character slots late. Carry the
		// receiver phase forward without replaying those empty slots.
		slot = now - (now-slot)%period
	}
	return networkDeadline(slot, period)
}

func (m *Machine) recordSerialReceive(b *networkBuffer, slot uint64) {
	if m.schedule.paced && b.checkpointsInput() {
		slot = m.MasterTicks()
	}
	m.recordSchedulerEvent(schedulerSerialRX, slot)
}
