package msx

// CBIOS identifies the entry points of the embedded firmware build.
type CBIOS struct {
	BASIC                                     map[uint16]uint16
	Keyboard, MusicInit, MusicStart, MusicIRQ uint16
	RAMInitCall, RAMInitReturn                uint16
	DOSBoot, CALSLTReturn                     uint16
	TriggerStore                              uint16
	ChangeCPU, GetCPU                         uint16
}

func (m *Machine) installCBIOS(roms ROMSet) {
	abi := roms.CBIOS
	if abi == nil {
		return
	}
	const fetch = 0x188
	if abi.RAMInitCall != 0 && len(roms.VSX) != 0 && m.Memory.mmm != nil {
		m.Memory.ArmROMTrap(ROMBIOS, abi.RAMInitCall, fetch)
	}
	m.Traps.RegisterFetch(fetch, func(m *Machine, call TrapCall) TrapDisposition {
		if call.Address == abi.RAMInitCall {
			// C-BIOS selects RAM by contiguous address range. VSX keeps
			// its BIOS workspace in the internal mapper, so initialize
			// that RAM before the firmware pushes its first return address.
			for _, address := range [...]uint16{0x8000, 0xc000} {
				if m.Memory.SelectedSlot(address) == musicalMemoryMapperSlot {
					m.SelectSlot(internalMapperSlot, address)
				}
			}
			returnAddress := call.Address + 3
			m.CPU.SP -= 2
			m.Write(m.CPU.SP, byte(returnAddress))
			m.Write(m.CPU.SP+1, byte(returnAddress>>8))
			m.CPU.PC = m.readWord(call.Address + 1)
			m.CPU.Cycles += 17
			m.CPU.R = m.CPU.R&0x80 | (m.CPU.R+1)&0x7f
			return TrapContinue
		}
		if call.Address == abi.RAMInitReturn {
			m.Write(0xf3f6, 3) // SCNCNT after C-BIOS clears the work area.
			m.Write(0xf3e8, 0xf1)
			if m.PCM != nil {
				m.Out(0xa4, 0x80)
				m.Out(0xa5, 0x02)
			}
			m.CPU.Cycles += 10
			return TrapReturn
		}
		if call.Address == abi.TriggerStore {
			// The ROM has already sampled Space. Complete the TRGFLG
			// store with both connectors' active-low trigger pins.
			triggers := m.CPU.A & 1
			for port := range m.Joysticks {
				lines := m.Joysticks[port].Lines()
				if m.Joysticks[port].Source() == JoystickMouse {
					lines = m.Mice[port].lines()
				}
				triggers |= (lines & (JoystickTriggerA | JoystickTriggerB)) << (2 * port)
			}
			m.Write(0xf3e8, triggers)
			m.CPU.Cycles += 13
			m.CPU.R = m.CPU.R&0x80 | (m.CPU.R+1)&0x7f
			m.CPU.PC += 3
			return TrapContinue
		}

		// The fork uses two-byte markers for these BIOS services.
		m.CPU.Cycles += 8
		m.CPU.R = m.CPU.R&0x80 | (m.CPU.R+2)&0x7f
		switch call.Address {
		case abi.Keyboard:
			m.CPU.PC += 2 // Inline IRQ marker. The firmware scans the matrix.
			return TrapContinue
		case abi.MusicInit:
			musicInitialize(m)
			return TrapReturn
		case abi.MusicStart:
			musicStart(m)
			return TrapReturn
		case abi.MusicIRQ:
			musicIRQ(m)
			m.CPU.PC += 2
			return TrapContinue
		case 0x01ae: // NEWPAD in the SUB ROM.
			m.CPU.A = m.pad(m.CPU.A)
			return TrapReturn
		}
		return TrapUnhandled
	})
	for _, offset := range []uint16{abi.RAMInitReturn, abi.Keyboard, abi.TriggerStore, abi.MusicInit, abi.MusicStart, abi.MusicIRQ} {
		m.Memory.ArmROMTrap(ROMBIOS, offset, fetch)
	}
	m.Memory.ArmROMTrap(ROMSub, 0x01ae, fetch)
}
