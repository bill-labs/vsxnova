package msx

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/serialstream"
)

func (m *Machine) sendNetworkOutput(b *networkBuffer, w byteport.Word, tick, period uint64) {
	if m.activeNetworkBuffer() != b {
		return
	}
	m.recordSchedulerEvent(schedulerSerialTXComplete, tick)
	// Publish at the device timestamp. The CPU finishes the current
	// instruction before the frontend synchronizes the machine.
	if m.schedule.paced {
		m.schedule.transmitted = true
		if m.schedule.running {
			m.setCPUSliceLimit(m.MasterTicks())
		}
	}
	m.recordSchedulerEvent(schedulerSerialTX, tick)
	var accepted bool
	if p, ok := b.port.(serialstream.Port); ok {
		accepted = p.SendAt(w, tick, period)
	} else {
		accepted = b.port.Send(w)
	}
	if !accepted {
		b.txRejected++
	} else {
		m.recordSchedulerEvent(schedulerSerialTXEnqueue, tick)
	}
}
