package msx

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/serialstream"
	sn "go.one-one.info/sn-go"
)

const networkBufferSize = 4096

// NetworkIOStats is a detached machine-lane snapshot. Transport queue losses
// are reported separately by the connection owner. RX counters distinguish
// local servicing, RX-off discards and hardware FIFO losses.
type NetworkIOStats struct {
	RXQueued, TXQueued                  int
	TXDropped, TXRejected               uint64
	RXServiced, RXDiscarded, RXOverruns uint64
	RXCleared                           uint64
}

// networkBuffer belongs to the machine lane, not to transport workers. It is
// deliberately not a byteport.Port: its operations need no concurrent access.
type networkBuffer struct {
	player                     serialstream.Player
	port                       byteport.Port
	clockInput                 clockedNetworkInput
	rawPending                 func() int
	rawAdmitted                int
	rxCheckedAt                uint64
	rxUnobserved               bool
	rx                         [networkBufferSize]byteport.Word
	rxHead, rxCount            int
	depth                      int
	txRejected                 uint64
	rxServiced, rxDiscarded    uint64
	rxOverrunBase, rxClearBase uint64
}

func newNetworkBuffer(port byteport.Port, overruns, cleared uint64) *networkBuffer {
	if p, ok := port.(serialstream.Port); ok {
		p.ResetOutput()
	}
	input, _ := port.(clockedNetworkInput)
	return &networkBuffer{port: port, clockInput: input, rxOverrunBase: overruns, rxClearBase: cleared}
}

func (b *networkBuffer) checkpointsInput() bool { return b.clockInput != nil || b.rawPending != nil }

func (b *networkBuffer) replenish() {
	if _, ok := b.port.(serialstream.Port); ok {
		return
	}
	for b.rxCount < len(b.rx) {
		w, ok := b.port.Receive()
		if !ok {
			return
		}
		b.rx[(b.rxHead+b.rxCount)%len(b.rx)] = w
		b.rxCount++
	}
}

func (b *networkBuffer) begin() {
	if b.depth == 0 {
		b.replenish()
	}
	b.depth++
}

func (b *networkBuffer) end() {
	if b.depth == 0 {
		return
	}
	b.depth--
}

func networkDeadline(tick, delay uint64) uint64 {
	return tick + min(delay, sn.MaxUint64-tick)
}

func (b *networkBuffer) receive() (byteport.Word, bool) {
	if b.depth == 0 && b.rxCount == 0 {
		return b.port.Receive()
	}
	if b.rxCount == 0 {
		// The caller invokes this only at a local UART service opportunity.
		// Late data can enter the current cycle without waiting for its end.
		b.replenish()
	}
	return b.take()
}

func (b *networkBuffer) take() (byteport.Word, bool) {
	if b.rxCount == 0 {
		return byteport.Word{}, false
	}
	w := b.rx[b.rxHead]
	b.rxHead = (b.rxHead + 1) % len(b.rx)
	b.rxCount--
	return w, true
}

func (m *Machine) activeNetworkBuffer() *networkBuffer {
	if m.Serial != nil {
		return m.Serial.buffer
	}
	if m.Network != nil {
		return m.Network.buffer
	}
	return nil
}
func (m *Machine) beginNetworkFrame() *networkBuffer {
	b := m.activeNetworkBuffer()
	if b != nil {
		if b.depth == 0 {
			b.streamReady(m.MasterTicks(), m.inputCharacterPeriod())
		}
		b.begin()
	}
	return b
}

// BeginNetworkFrame brackets an instruction-level debugger's work cycle.
// RunField and RunToMasterTick do this automatically. Calls may nest on the
// machine lane.
func (m *Machine) BeginNetworkFrame() { m.beginNetworkFrame() }

func (m *Machine) EndNetworkFrame() {
	if b := m.activeNetworkBuffer(); b != nil {
		b.end()
	}
}

// NetworkIOStats must be sampled on the machine lane, like the UART itself.
func (m *Machine) NetworkIOStats() NetworkIOStats {
	b := m.activeNetworkBuffer()
	if b == nil {
		return NetworkIOStats{}
	}
	var overruns, cleared uint64
	waiting := b.rxCount + b.player.Queued()
	if m.Serial != nil {
		overruns, cleared = m.Serial.UART.Overruns, m.Serial.UART.Cleared
		waiting += m.Serial.receiveQueue.waiting(i8251Resident(m.Serial.UART))
	} else {
		overruns, cleared = m.Network.Chip.rxOverruns, m.Network.Chip.rxCleared
		waiting += m.Network.Chip.receiveQueue.waiting(m.Network.Chip.rxCount)
	}
	return NetworkIOStats{RXQueued: waiting, TXRejected: b.txRejected, RXServiced: b.rxServiced, RXDiscarded: b.rxDiscarded, RXOverruns: overruns - b.rxOverrunBase, RXCleared: cleared - b.rxClearBase}
}
