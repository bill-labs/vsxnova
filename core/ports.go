package msx

import "go.one-one.info/pcm"

type portReader func(*Machine, byte) byte
type portWriter func(*Machine, byte, byte)

// The MSX I/O bus decodes the low byte. Tables are shared by all machines;
// handlers check optional devices and selected registers at access time.
var portReads [256]portReader
var portWrites [256]portWriter

func (m *Machine) In(port uint16) byte {
	p := byte(port)
	if read := portReads[p]; read != nil {
		return read(m, p)
	}
	return 0xff
}

func (m *Machine) Out(port uint16, value byte) {
	p := byte(port)
	if write := portWrites[p]; write != nil {
		write(m, p, value)
	}
}

func setPortRange[T any](table *[256]T, first, last byte, handler T) {
	for port := int(first); port <= int(last); port++ {
		table[port] = handler
	}
}

func init() {
	initPortReads()
	initPortWrites()
}

func initPortReads() {
	readSerialPort := func(m *Machine, port byte) byte {
		if n := m.Serial; n != nil && n.decodes(port) {
			register := port - n.base
			if register == 1 && !n.rxClockDirty && m.uartStatusBeforeDeadline() {
				// DSR on the standard board is a live modem input.
				n.sampleModem()
				return n.UART.Status()
			}
			if register == 0 {
				// Consuming the RX register can lower /INT.
				defer m.refreshUARTSlice(irq8251)
			}
			if register <= 2 {
				m.refreshCommunicationRead()
				return n.readRegister(register)
			}
			return n.read(register, m.MasterTicks())
		}
		return 0xff
	}
	setPortRange(&portReads, 0x00, 0x07, readSerialPort)
	setPortRange(&portReads, 0x80, 0x87, readSerialPort)

	setPortRange(&portReads, 0x08, 0x0f, func(m *Machine, port byte) byte {
		if n := m.Network; n != nil {
			c := n.Chip
			address := c.address(port)
			switch address {
			case 2, 0x34, 0x54:
				if m.uartStatusBeforeDeadline() {
					return c.readRegister(address)
				}
			}
			if address == 0x36 {
				defer m.refreshUARTSlice(irqYM3802)
			}
			if m.Serial == nil {
				switch address {
				case 0, 2, 0x16, 0x34, 0x36, 0x64:
					m.refreshCommunicationRead()
					if n.port != nil {
						return c.readRegister(address)
					}
				}
			}
			return c.Read(port, m.MasterTicks())
		}
		return 0xff
	})

	setPortRange(&portReads, 0x14, 0x17, func(m *Machine, port byte) byte {
		if m.opna != nil {
			if port&2 != 0 {
				defer m.refreshCPUSlice()
			}
			return m.opna.Read(port-0x14, m.MasterTicks())
		}
		return 0xff
	})

	setPortRange(&portReads, 0x22, 0x27, func(m *Machine, port byte) byte {
		if m.MP3MSX != nil {
			if m.MP3MSX.IRQEnabled() {
				defer m.refreshCPUSlice()
			}
			return m.MP3MSX.Read(port, m.MasterTicks())
		}
		return 0xff
	})

	portReads[0x28] = func(m *Machine, _ byte) byte {
		if d := m.Memory.denyo; d != nil {
			return d.mapping
		}
		return 0xff
	}

	portReads[0x29] = func(m *Machine, _ byte) byte {
		if d := m.Memory.denyo; d != nil {
			return d.leds()
		}
		return 0xff
	}

	setPortRange(&portReads, 0x40, 0x4f, func(m *Machine, port byte) byte {
		return m.readSwitchedIO(port)
	})

	setPortRange(&portReads, 0x5e, 0x5f, func(m *Machine, port byte) byte {
		if g := m.Memory.gr8; g != nil {
			return g.in(port)
		}
		return 0xff
	})

	setPortRange(&portReads, 0x60, 0x67, func(m *Machine, port byte) byte {
		if m.GFX9000 != nil {
			if port == 0x62 {
				// Consuming the final command byte can raise /INT.
				defer m.refreshCPUSlice()
			}
			return m.GFX9000.in(m.MasterTicks(), port-0x60)
		}
		return 0xff
	})

	readMoonSoundPort := func(m *Machine, port byte) byte {
		return m.Sound.ReadMoonSound(port, m.MasterTicks())
	}
	for _, port := range [...]byte{0x7f, 0xc4, 0xc5, 0xc7} {
		portReads[port] = readMoonSoundPort
	}

	portReads[0x8e] = func(m *Machine, _ byte) byte {
		if m.Memory.hasMegaRAM {
			return m.Memory.megaRAM.enableWrites()
		}
		return 0xff
	}

	portReads[0x90] = func(m *Machine, _ byte) byte {
		return m.printer.status()
	}

	portReads[0x98] = func(m *Machine, _ byte) byte {
		tick := m.MasterTicks()
		m.advanceVDPPort(tick)
		value := m.VDP.ReadData(tick)
		m.refreshVDPSlice(tick)
		return value
	}

	portReads[0x99] = func(m *Machine, _ byte) byte {
		tick := m.MasterTicks()
		m.advanceVDPPort(tick)
		value := m.VDP.ReadStatus(tick)
		m.refreshVDPSlice(tick)
		return value
	}

	setPortRange(&portReads, 0x9a, 0x9b, func(m *Machine, _ byte) byte {
		tick := m.MasterTicks()
		m.advanceVDPPort(tick)
		value := m.VDP.ReadWriteOnly(tick)
		m.refreshVDPSlice(tick)
		return value
	})

	portReads[0xa2] = func(m *Machine, _ byte) byte {
		m.PSG.SetPins(0, m.inputPortA())
		return m.PSG.ReadData()
	}

	setPortRange(&portReads, 0xa4, 0xa5, func(m *Machine, port byte) byte {
		if m.PCM != nil {
			return m.PCM.Read(port, m.MasterTicks())
		}
		return 0xff
	})

	portReads[0xa7] = func(m *Machine, _ byte) byte {
		if m.r800.enabled {
			return 0 // no front-panel PAUSE press; FF would hold GT's IRQ loop
		}
		return 0xff
	}

	portReads[0xa8] = func(m *Machine, _ byte) byte {
		return m.PPI.Read(PPIPortA, 0)
	}

	portReads[0xa9] = func(m *Machine, _ byte) byte {
		row := m.PPI.Read(PPIPortC, 0xff) & 15
		return m.PPI.Read(PPIPortB, m.Keyboard.ReadRow(row, m.PPI.PortBInput()))
	}

	portReads[0xaa] = func(m *Machine, _ byte) byte {
		return m.PPI.Read(PPIPortC, 0xff)
	}

	portReads[0xab] = func(m *Machine, _ byte) byte {
		return m.PPI.Control
	}

	portReads[0xb5] = func(m *Machine, _ byte) byte {
		if m.RTC.clock == nil {
			m.RTC.Tick(pcm.MulDiv64(m.MasterTicks(), RTCClockHz*MasterClockDenominator,
				MasterClockNumerator))
		}
		return 0xf0 | m.RTC.DataRead()
	}

	setPortRange(&portReads, 0xc0, 0xc3, func(m *Machine, port byte) byte {
		if m.decodesMSXAudio(port) {
			if port&1 != 0 && m.Sound.MSXAudioDataAccessChangesIRQ(false) {
				defer m.refreshCPUSlice()
			}
			return m.Sound.ReadMSXAudio(port&^2, m.MasterTicks())
		}
		return 0xff
	})

	portReads[0xd9] = func(m *Machine, _ byte) byte {
		return m.Kanji.Data(0)
	}

	portReads[0xdb] = func(m *Machine, _ byte) byte {
		return m.Kanji.Data(1)
	}

	setPortRange(&portReads, 0xe4, 0xe7, func(m *Machine, port byte) byte {
		if m.r800.enabled {
			return m.r800.read(port, m.MasterTicks())
		}
		return 0xff
	})

	setPortRange(&portReads, 0xe8, 0xef, func(m *Machine, port byte) byte {
		if m.MIDI != nil {
			// Every access advances the board and can stage new input.
			defer m.refreshCPUSlice()
			return m.MIDI.read(port, m.MasterTicks())
		}
		return 0xff
	})

	portReads[0xf4] = func(m *Machine, _ byte) byte {
		return m.systemF4
	}

	setPortRange(&portReads, 0xfc, 0xff, func(m *Machine, port byte) byte {
		if m.Memory.flatRAM {
			return 0xff
		}
		return m.Memory.MapperRead(int(port - 0xfc))
	})
}

func initPortWrites() {
	writeSerialPort := func(m *Machine, port byte, value byte) {
		if n := m.Serial; n != nil && n.decodes(port) {
			tick := m.MasterTicks()
			if schedulerStatsAvailable && port == n.base && n.buffer != nil {
				m.recordSchedulerEvent(schedulerSerialTXWrite, tick)
			}
			n.write(port-n.base, value, tick)
			m.refreshUARTSlice(irq8251)
		}
	}
	setPortRange(&portWrites, 0x00, 0x07, writeSerialPort)
	setPortRange(&portWrites, 0x80, 0x87, writeSerialPort)

	setPortRange(&portWrites, 0x08, 0x0f, func(m *Machine, port byte, value byte) {
		if m.Network != nil {
			// R1 only selects a register group unless the reset level changes.
			if port&7 != 1 || (value&0x80 != 0) != m.Network.Chip.resetHeld {
				defer m.refreshUARTSlice(irqYM3802)
			}
			tick := m.MasterTicks()
			if schedulerStatsAvailable && m.Network.buffer != nil && m.Network.Chip.address(port) == 0x56 {
				m.recordSchedulerEvent(schedulerSerialTXWrite, tick)
			}
			m.Network.Chip.Write(port, value, tick)
		}
	})

	setPortRange(&portWrites, 0x14, 0x17, func(m *Machine, port byte, value byte) {
		if m.opna != nil {
			if port&1 != 0 {
				defer m.refreshCPUSlice()
			}
			m.opna.Write(port-0x14, value, m.MasterTicks())
		}
	})

	writeMP3Port := func(m *Machine, port byte, value byte) {
		if m.MP3MSX != nil {
			if port == 0x21 || port == 0x23 || (port == 0x22 || port == 0x27) && m.MP3MSX.IRQEnabled() {
				defer m.refreshCPUSlice()
			}
			m.MP3MSX.Write(port, value, m.MasterTicks())
		}
	}
	for _, port := range [...]byte{0x21, 0x22, 0x23, 0x25, 0x26, 0x27} {
		portWrites[port] = writeMP3Port
	}

	portWrites[0x28] = func(m *Machine, _ byte, value byte) {
		if d := m.Memory.denyo; d != nil {
			d.mapping = value & 0x3f
		}
	}

	portWrites[0x3c] = func(m *Machine, _ byte, value byte) {
		if m.Memory.mmm != nil {
			m.Memory.mmm.writeControlPort(value)
		}
	}

	portWrites[0x3f] = func(m *Machine, _ byte, value byte) {
		if m.Memory.mmm != nil && m.Memory.mmm.control&mmmSoundAccess != 0 {
			m.Sound.WriteSN76489(value, m.MasterTicks())
		}
	}

	setPortRange(&portWrites, 0x40, 0x4f, func(m *Machine, port byte, value byte) {
		m.writeSwitchedIO(port, value)
	})

	setPortRange(&portWrites, 0x5e, 0x5f, func(m *Machine, port byte, value byte) {
		if g := m.Memory.gr8; g != nil {
			g.out(port, value)
		}
	})

	setPortRange(&portWrites, 0x60, 0x67, func(m *Machine, port byte, value byte) {
		if m.GFX9000 != nil {
			if port&2 != 0 {
				defer m.refreshCPUSlice()
			}
			m.GFX9000.out(m.MasterTicks(), port-0x60, value)
		}
	})

	setPortRange(&portWrites, 0x7c, 0x7d, func(m *Machine, port byte, value byte) {
		m.Sound.WriteOPLL(port, value, m.MasterTicks())
		if board := m.Memory.cartridge; board != nil && board.fmPAC != nil && board.fmPAC.control&1 != 0 {
			m.Sound.WriteFMPAC(port, value, m.MasterTicks())
		}
	})

	writeMoonSoundPort := func(m *Machine, port byte, value byte) {
		if (port == 0xc5 || port == 0xc7) && m.Sound.MoonSoundTimerWrite(port) {
			defer m.refreshCPUSlice()
		}
		m.Sound.WriteMoonSound(port, value, m.MasterTicks())
	}
	for _, port := range [...]byte{0x7e, 0x7f, 0xc4, 0xc5, 0xc6, 0xc7} {
		portWrites[port] = writeMoonSoundPort
	}

	portWrites[0x8e] = func(m *Machine, _ byte, value byte) {
		if m.Memory.hasMegaRAM {
			m.Memory.megaRAM.selectBanks()
		}
	}

	portWrites[0x90] = func(m *Machine, _ byte, value byte) {
		m.printer.strobe(value)
	}

	portWrites[0x91] = func(m *Machine, _ byte, value byte) {
		m.printer.data = value
	}

	portWrites[0x98] = func(m *Machine, _ byte, value byte) {
		tick := m.MasterTicks()
		m.advanceVDPPort(tick)
		m.VDP.WriteData(tick, value)
		m.refreshVDPSlice(tick)
	}

	portWrites[0x99] = func(m *Machine, _ byte, value byte) {
		tick := m.MasterTicks()
		m.advanceVDPPort(tick)
		m.VDP.WriteControl(tick, value)
		m.refreshVDPSlice(tick)
	}

	portWrites[0x9a] = func(m *Machine, _ byte, value byte) {
		tick := m.MasterTicks()
		m.advanceVDPPort(tick)
		m.VDP.WritePalette(tick, value)
		m.refreshVDPSlice(tick)
	}

	portWrites[0x9b] = func(m *Machine, _ byte, value byte) {
		tick := m.MasterTicks()
		m.advanceVDPPort(tick)
		m.VDP.WriteIndirect(tick, value)
		m.refreshVDPSlice(tick)
	}

	portWrites[0xa0] = func(m *Machine, _ byte, value byte) {
		m.Sound.WriteIndex(value, m.MasterTicks())
	}

	portWrites[0xa1] = func(m *Machine, _ byte, value byte) {
		m.Sound.WriteData(value, m.MasterTicks())
		m.clockMice()
	}

	setPortRange(&portWrites, 0xa4, 0xa5, func(m *Machine, port byte, value byte) {
		if m.PCM != nil {
			// A MUTE write can publish audio up to this bus timestamp. Deliver
			// completed external MIDI bytes before its receiver renders there.
			if m.MIDI != nil {
				m.MIDI.advance(m.MasterTicks())
			}
			m.PCM.Write(port, value, m.MasterTicks())
		}
	})

	portWrites[0xa8] = func(m *Machine, _ byte, value byte) {
		m.PPI.Write(PPIPortA, value)
		m.syncPPISlots()
	}

	portWrites[0xa9] = func(m *Machine, _ byte, value byte) {
		m.PPI.Write(PPIPortB, value)
	}

	portWrites[0xaa] = func(m *Machine, _ byte, value byte) {
		m.PPI.Write(PPIPortC, value)
		m.syncCassetteMotor()
		m.syncKeyClick()
	}

	portWrites[0xab] = func(m *Machine, _ byte, value byte) {
		m.PPI.WriteControl(value)
		m.syncPPISlots()
		m.syncCassetteMotor()
		m.syncKeyClick()
	}

	portWrites[0xb4] = func(m *Machine, _ byte, value byte) {
		m.RTC.AddressWrite(value)
	}

	portWrites[0xb5] = func(m *Machine, _ byte, value byte) {
		m.RTC.DataWrite(value)
	}

	setPortRange(&portWrites, 0xc0, 0xc3, func(m *Machine, port byte, value byte) {
		if m.decodesMSXAudio(port) {
			if port&1 != 0 && m.Sound.MSXAudioDataAccessChangesIRQ(true) {
				defer m.refreshCPUSlice()
			}
			m.Sound.WriteMSXAudio(port&^2, value, m.MasterTicks())
		}
	})

	portWrites[0xd8] = func(m *Machine, _ byte, value byte) {
		m.Kanji.WriteLow(0, value)
	}

	portWrites[0xd9] = func(m *Machine, _ byte, value byte) {
		m.Kanji.WriteHigh(0, value)
	}

	portWrites[0xda] = func(m *Machine, _ byte, value byte) {
		m.Kanji.WriteLow(1, value)
	}

	portWrites[0xdb] = func(m *Machine, _ byte, value byte) {
		m.Kanji.WriteHigh(1, value)
	}

	setPortRange(&portWrites, 0xe4, 0xe6, func(m *Machine, port byte, value byte) {
		if m.r800.enabled {
			m.r800.write(port, value, m.MasterTicks())
			if port == 0xe5 && m.r800.index == 6 {
				m.Memory.setDRAMMode(m.r800.dram)
				if !m.r800.stepping {
					m.applyCPUSelection()
				}
			}
		}
	})

	setPortRange(&portWrites, 0xe8, 0xef, func(m *Machine, port byte, value byte) {
		if m.MIDI != nil {
			defer m.refreshCPUSlice()
			m.MIDI.write(port, value, m.MasterTicks())
		}
	})

	portWrites[0xf4] = func(m *Machine, _ byte, value byte) {
		m.systemF4 = value
	}

	setPortRange(&portWrites, 0xfc, 0xff, func(m *Machine, port byte, value byte) {
		m.Memory.MapperWrite(int(port-0xfc), value)
	})
}

// The port operation itself advances the command engine at the bus timestamp.
// Visit the field planner here only when an event can affect that access.
func (m *Machine) advanceVDPPort(tick uint64) {
	if m.VDP.eventDue(tick) {
		m.planVDP(tick)
	}
}
