// SPDX-License-Identifier: GPL-3.0-or-later
package msx

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/i8251"
	"go.one-one.info/emulation/i8253"
	"go.one-one.info/emulation/serialstream"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

// TurboRMIDI is the GT's internal 8251A/8254 interface, independent of Yamaha
// MIDI/Net-2. It transports MIDI bytes; synthesis and physical host ports belong
// to the embedding application. Its borrowed port is never closed here.
type TurboRMIDI struct {
	UART                  *i8251.USART
	Timer                 *i8253.PIT
	port                  byteport.Port
	now, txEdges, cascade uint64
	timerLatched          bool
	rx                    byteport.Word
	rxClocks              uint64
	receiveQueue          *serialReceiveQueue[byteport.Word]
}

func newTurboRMIDI() *TurboRMIDI {
	n := &TurboRMIDI{UART: i8251.New(), Timer: i8253.New8254()}
	n.UART.CTS = true
	n.UART.Output = func(w byteport.Word) {
		if p, ok := n.port.(serialstream.Port); ok {
			period := uint64(n.Timer.Channels[0].Period()) * n.UART.CharacterClocks()
			p.SendAt(w, midiMasterTick(n.now), midiMasterTick(period))
		} else if n.port != nil {
			n.port.Send(w)
		}
	}
	return n
}

// The independent 4 MHz crystal shares the exact rational master domain.
// No CPU-speed selection or rounded clocks-per-bit changes this phase.
func midiOscillator(tick uint64) uint64 { return pcm.MulDiv64(tick, 22, 315) }
func midiMasterTick(at uint64) uint64 {
	if at > pcm.MulDiv64(sn.MaxUint64, 22, 315) {
		return sn.MaxUint64
	}
	tick := pcm.MulDiv64(at, 315, 22)
	if midiOscillator(tick) < at {
		tick++
	}
	return tick
}

func (n *TurboRMIDI) stageInput() {
	if n.port == nil || n.rxClocks != 0 {
		return
	}
	clocks := n.UART.CharacterClocks()
	if clocks == 0 {
		return
	}
	if n.receiveQueue != nil && (!i8251ReceiveReady(n.UART) || !n.receiveQueue.space(1)) {
		return
	}
	if w, ok := n.port.Receive(); ok {
		n.rx, n.rxClocks = w, clocks
	}
}

func (n *TurboRMIDI) nextClockEvent() uint64 {
	clocks := n.UART.TXClocksToEvent()
	if n.rxClocks != 0 && (clocks == 0 || n.rxClocks < clocks) {
		clocks = n.rxClocks
	}
	return n.Timer.Channels[0].NextEvent(clocks)
}

func (n *TurboRMIDI) nextEvent() uint64 {
	next := n.nextClockEvent()
	if !n.timerLatched && n.UART.Command&2 != 0 {
		next = min(next, n.Timer.Channels[2].NextEvent(1))
	}
	return min(midiMasterTick(next), n.receiveQueue.next())
}

func (n *TurboRMIDI) advance(tick uint64) {
	now := midiOscillator(tick)
	if now < n.now {
		panic("msx: MIDI clock moved backwards")
	}
	n.stageInput()
	for {
		// Keep byte completion times even when a ROM service advances many clocks.
		next := min(now, n.nextClockEvent())
		n.now = next
		c0, c2 := &n.Timer.Channels[0], &n.Timer.Channels[2]
		previous := c2.Falling
		c0.Advance(next)
		c2.Advance(next)
		falls := c2.Falling - previous
		if falls != 0 {
			n.timerLatched = true
			n.cascade += falls
		}
		n.Timer.Channels[1].Advance(n.cascade)
		edges := c0.Falling - n.txEdges
		n.txEdges = c0.Falling
		n.clockUART(edges)
		n.stageInput()
		if next == now {
			break
		}
	}
	present8251(n.UART, n.receiveQueue, tick)
	n.updateDSR()
}

func (n *TurboRMIDI) clockUART(edges uint64) {
	n.UART.AdvanceTX(edges)
	if n.rxClocks != 0 {
		if edges >= n.rxClocks {
			receive8251(n.UART, n.receiveQueue, midiMasterTick(n.now), n.rx)
			n.rxClocks = 0
		} else {
			n.rxClocks -= edges
		}
	}
}

func (n *TurboRMIDI) updateDSR() { n.UART.DSR = n.timerLatched && n.UART.Command&2 != 0 }
func (n *TurboRMIDI) IRQAsserted() bool {
	return n.timerLatched && n.UART.Command&2 != 0 ||
		n.UART.Command&0x20 != 0 && n.UART.Status()&i8251.RxReady != 0
}

func (n *TurboRMIDI) read(port byte, tick uint64) byte {
	n.advance(tick)
	switch port {
	case 0xe8:
		return read8251(n.UART, n.receiveQueue, tick)
	case 0xe9:
		return n.UART.Status()
	case 0xec, 0xed, 0xee:
		now := n.now
		if port == 0xed {
			now = n.cascade
		}
		return n.Timer.Read(int(port-0xec), now)
	}
	return 255
}

func (n *TurboRMIDI) write(port, value byte, tick uint64) {
	n.advance(tick)
	oldBaud := n.Timer.Channels[0].Output(n.now)
	oldOut := n.Timer.Channels[2].Output(n.now)
	switch port {
	case 0xe8:
		n.UART.WriteData(value)
	case 0xe9:
		resident := i8251Resident(n.UART)
		n.UART.WriteControl(value)
		if n.UART.CharacterClocks() == 0 && n.receiveQueue == nil {
			n.rxClocks = 0
		}
		n.receiveQueue.reconfigure(tick, n.receiveCharacterTicks(), i8251ReceiveReady(n.UART), resident-i8251Resident(n.UART))
	case 0xea, 0xeb:
		n.timerLatched = false
	case 0xec, 0xed, 0xee:
		now := n.now
		if port == 0xed {
			now = n.cascade
		}
		n.Timer.Write(int(port-0xec), value, now)
	case 0xef:
		n.Timer.ControlClocks(value, [3]uint64{n.now, n.cascade, n.now})
	}
	if oldBaud && !n.Timer.Channels[0].Output(n.now) {
		n.clockUART(1)
	}
	// Programming mode 0 can itself lower OUT2. This is a real pin edge,
	// separate from the periodic falls accumulated during Advance.
	if oldOut && !n.Timer.Channels[2].Output(n.now) {
		n.timerLatched = true
		n.cascade++
		n.Timer.Channels[1].Advance(n.cascade)
	}
	n.receiveQueue.reconfigure(tick, n.receiveCharacterTicks(), i8251ReceiveReady(n.UART), 0)
	present8251(n.UART, n.receiveQueue, tick)
	n.updateDSR()
	n.stageInput()
}

func (n *TurboRMIDI) receiveCharacterTicks() uint64 {
	return midiMasterTick(uint64(n.Timer.Channels[0].Period()) * n.UART.CharacterClocks())
}

// SetMIDIPort borrows an independent completed-character link on the machine
// lane. Queued input is clocked through the receiving shifter, never inserted
// directly into its holding register. Detaching does not reset guest hardware.
func (m *Machine) SetMIDIPort(port byteport.Port) error {
	if m.MIDI == nil {
		return localize.Errorf("msx: internal MSX-MIDI requires the GT/R800 profile")
	}
	n := m.MIDI
	n.advance(m.MasterTicks())
	n.port, n.rxClocks = port, 0
	n.receiveQueue = nil
	if port != nil {
		n.receiveQueue = newSerialReceiveQueue[byteport.Word](m.serialReceive, 1, i8251Resident(n.UART), 1)
	}
	if p, ok := port.(serialstream.Port); ok {
		p.ResetOutput()
	}
	n.stageInput()
	m.refreshCPUSlice()
	return nil
}
