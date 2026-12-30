// SPDX-License-Identifier: GPL-3.0-or-later
package msx

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/i8251"
	"go.one-one.info/emulation/i8253"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

// SerialCartridge is the 8251A/8253 pair used by the Yamaha Serial I/O Unit
// and the standard MSX RS-232C cartridge. The base selects the board wiring.
type SerialCartridge struct {
	UART                    *i8251.USART
	Timer                   *i8253.PIT
	rom                     []byte
	port                    byteport.Port
	buffer                  *networkBuffer
	receiveQueue            *serialReceiveQueue[byteport.Word]
	base, dips, mask        byte
	now, txEdges, rxReadyAt uint64
	rxPeriod                uint64 // oscillator ticks, local to this machine
	rxClockDirty            bool   // A write can change the next receive opportunity.
}

type SerialInputLines uint8

const (
	SerialCTS SerialInputLines = 1 << iota
	SerialDSR
	SerialDCD
	SerialRI
)

type SerialOutputLines uint8

const (
	SerialDTR SerialOutputLines = 1 << iota
	SerialRTS
)

// SerialPort is a nonblocking completed-character endpoint with modem lines.
// The machine borrows it and calls its methods on the machine lane.
type SerialPort interface {
	byteport.Port
	InputLines() SerialInputLines
	SetOutputLines(SerialOutputLines)
}

func (n *SerialCartridge) standard() bool { return n.base == 0x80 }

func (n *SerialCartridge) decodes(port byte) bool { return port-n.base < 8 }

func (n *SerialCartridge) inputLines() SerialInputLines {
	if port, ok := n.port.(SerialPort); ok {
		return port.InputLines()
	}
	return 0
}

func (n *SerialCartridge) sampleModem() {
	if n.standard() {
		lines := n.inputLines()
		// MSX RS-232C exposes CTS through the card's status register. The
		// BIOS reads it before writing TX when CTS flow control is selected.
		n.UART.DSR = lines&SerialDSR != 0
	}
}

func (n *SerialCartridge) outputLines() (lines SerialOutputLines) {
	if n.UART.Command&2 != 0 {
		lines |= SerialDTR
	}
	if n.UART.Command&0x20 != 0 {
		lines |= SerialRTS
	}
	return lines
}

func newSerialCartridge(rom []byte) *SerialCartridge {
	if len(rom) != 8192 {
		panic("msx: RS232 ROM must be 8192 bytes")
	}
	n := &SerialCartridge{UART: i8251.New(), Timer: i8253.New(), mask: 255, dips: 0x90}
	n.UART.CTS, n.UART.DSR = true, true // both active-low pins are grounded on board
	n.rom = make([]byte, PageSize)
	copy(n.rom, rom)
	copy(n.rom[8192:], rom) // 2728 has thirteen address inputs
	return n
}

// The board's separate 1.8432MHz oscillator is exact in the common reference
// domain: (1,843,200)/(630,000,000/11) = 704/21875. No rounded divider or host
// clock is involved. Absolute scaling retains the full fractional phase.
func serialOscillator(tick uint64) uint64 { return pcm.MulDiv64(tick, 704, 21875) }

func serialMasterTick(at uint64) uint64 {
	if at > pcm.MulDiv64(sn.MaxUint64, 704, 21875) {
		return sn.MaxUint64
	}
	tick := pcm.MulDiv64(at, 21875, 704)
	if serialOscillator(tick) < at {
		tick++
	}
	return tick
}

func (n *SerialCartridge) nextEvent() uint64 {
	next := n.Timer.Channels[1].NextEvent(n.UART.TXClocksToEvent())
	if n.buffer != nil {
		next = min(next, n.Timer.Channels[0].NextEvent(0))
		if n.rxPeriod != 0 && !n.buffer.rxUnobserved {
			next = min(next, n.rxReadyAt)
		}
	}
	return min(serialMasterTick(next), n.receiveQueue.next())
}

func (n *SerialCartridge) advance(tick uint64) {
	now := serialOscillator(tick)
	if now < n.now {
		panic("msx: serial clock moved backwards")
	}
	for {
		// Preserve each shifter boundary even when a service charges many clocks.
		// Empty transmitters advance the PIT in one operation, not clock by clock.
		next := min(now, n.Timer.Channels[1].NextEvent(n.UART.TXClocksToEvent()))
		n.now = next
		n.Timer.Advance(next)
		edges := n.Timer.Channels[1].Falling
		n.UART.AdvanceTX(edges - n.txEdges)
		n.txEdges = edges
		if next == now {
			break
		}
	}
}
func (n *SerialCartridge) SetStation(station byte) { n.dips = 0x90 | station&15 }
func (n *SerialCartridge) IRQAsserted() bool {
	return n.mask&1 == 0 && n.UART.Status()&i8251.RxReady != 0
}
func (n *SerialCartridge) read(port byte, tick uint64) byte {
	n.advance(tick)
	return n.readRegister(port)
}

func (n *SerialCartridge) readRegister(port byte) byte {
	switch port {
	case 0:
		return read8251(n.UART, n.receiveQueue, serialMasterTick(n.now))
	case 1:
		return n.UART.Status()
	case 2:
		value := n.dips | 0x20 // physical RxD idle high at completed-byte boundary
		if n.standard() {
			value = 0xbf // reserved bits and inactive active-low modem inputs
			lines := n.inputLines()
			if lines&SerialCTS != 0 {
				value &^= 0x80
			}
			if lines&SerialRI != 0 {
				value &^= 2
			}
			if lines&SerialDCD != 0 {
				value &^= 1
			}
		}
		if n.Timer.Channels[2].Output(n.now) {
			value |= 0x40
		}
		return value
	case 4, 5, 6:
		return n.Timer.Read(int(port-4), n.now)
	}
	return 255
}
func (n *SerialCartridge) write(port, value byte, tick uint64) {
	n.advance(tick)
	switch port {
	case 0:
		n.UART.WriteData(value)
	case 1:
		n.rxClockDirty = true
		previous := n.UART.Command
		resident := i8251Resident(n.UART)
		n.UART.WriteControl(value)
		now := serialMasterTick(n.now)
		n.receiveQueue.reconfigure(now, n.receiveCharacterTicks(), i8251ReceiveReady(n.UART), resident-i8251Resident(n.UART))
		present8251(n.UART, n.receiveQueue, now)
		if (previous^n.UART.Command)&0x22 != 0 {
			if port, ok := n.port.(SerialPort); ok {
				port.SetOutputLines(n.outputLines())
			}
		}
	case 2:
		n.mask = value // only D0 is wired into the LS74
	case 4, 5, 6:
		n.Timer.Write(int(port-4), value, n.now)
		if port == 4 {
			n.rxClockDirty = true
		}
	case 7:
		n.Timer.Control(value, n.now)
		if value>>6 == 0 {
			n.rxClockDirty = true
		}
	}
}

func (n *SerialCartridge) receiveCharacterTicks() uint64 {
	return serialMasterTick(uint64(n.Timer.Channels[0].Period()) * n.UART.CharacterClocks())
}

func (m *Machine) pollSerialPort() {
	n := m.Serial
	if n == nil {
		return
	}
	n.advance(m.MasterTicks())
	n.sampleModem()
	if n.rxClockDirty {
		n.rxClockDirty = false
		// A new RX rate can make the next slot due inside the old budget.
		defer m.refreshUARTSlice(irq8251)
	}
	if n.buffer == nil {
		return
	}
	now := m.MasterTicks()
	n.receiveQueue.reconfigure(now, n.receiveCharacterTicks(), i8251ReceiveReady(n.UART), 0)
	present8251(n.UART, n.receiveQueue, now)
	if m.schedule.paced && n.buffer.rxUnobserved {
		return
	}
	n.buffer.rxUnobserved = false
	period := uint64(n.Timer.Channels[0].Period()) * n.UART.CharacterClocks()
	if period == 0 {
		n.rxPeriod = 0
		return
	}
	if wire := n.buffer.inputPeriod(0); wire != 0 {
		period = serialOscillator(wire)
		if serialMasterTick(period) < wire {
			period++
		}
	}
	if n.rxPeriod != period {
		n.rxPeriod = period
		n.rxReadyAt = n.now
	}
	if n.now < n.rxReadyAt {
		return
	}
	if n.rxReadyAt == 0 {
		n.rxReadyAt = n.now
	}
	if n.receiveQueue == nil || i8251ReceiveReady(n.UART) && n.receiveQueue.space(1) {
		if w, ok := m.receiveNetworkInput(n.buffer); ok {
			m.recordSerialReceive(n.buffer, serialMasterTick(n.rxReadyAt))
			n.buffer.rxServiced++
			if n.UART.Command&4 == 0 {
				n.buffer.rxDiscarded++
			}
			receive8251(n.UART, n.receiveQueue, now, w)
		}
	}
	if n.buffer.rxUnobserved {
		return
	}
	n.rxReadyAt = nextReceiveSlot(n.rxReadyAt, n.now, period, m.schedule.paced && n.buffer.checkpointsInput())
	if due := n.buffer.player.Deadline(); due > m.MasterTicks() {
		n.rxReadyAt = serialOscillator(due)
		if serialMasterTick(n.rxReadyAt) < due {
			n.rxReadyAt++
		}
	}
}
func (m *Machine) HasNetwork() bool {
	return m.Network != nil || m.Serial != nil && !m.Serial.standard()
}
func (m *Machine) SetNetworkStation(station byte) {
	if m.Network != nil {
		m.Network.SetStation(station)
	}
	if m.Serial != nil && !m.Serial.standard() {
		m.Serial.SetStation(station)
	}
}
