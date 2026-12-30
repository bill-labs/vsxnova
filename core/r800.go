package msx

import "go.one-one.info/emulation/z80"

const (
	r800Fetch uint16 = 0x182
	// The S1990 counter divides the base Z80 reference by 14, independently
	// of the selected CPU: 16*14 master ticks, about 3.911 microseconds.
	r800TimerDivider uint64 = MasterTicksPerTState * 14
)

// This is a software compatibility profile, not a complete S1990 or GT board.
// ROM/DRAM selects system ROM backing without changing the slot topology.
type r800State struct {
	enabled    bool
	stepping   bool
	parked     z80.CPU // independent state of the processor off the shared bus
	mode       byte
	dram       bool
	index      byte
	timerStart uint64
	kanjiCopy  MemoryMapping
}

func (r *r800State) read(port byte, now uint64) byte {
	if port == 0xe6 || port == 0xe7 {
		count := uint16((now - r.timerStart) / r800TimerDivider)
		if port == 0xe7 {
			return byte(count >> 8)
		}
		return byte(count)
	}
	if port == 0xe5 && r.index == 6 {
		var value byte
		if r.mode == 0 {
			value |= 0x20
		}
		if !r.dram {
			value |= 0x40
		}
		return value
	}
	return 0xff
}

func (r *r800State) write(port, value byte, now uint64) {
	switch port {
	case 0xe6:
		r.timerStart = now
	case 0xe4:
		r.index = value
	case 0xe5:
		if r.index != 6 {
			return
		}
		r.mode = 0
		r.dram = value&0x40 == 0
		if value&0x20 == 0 {
			r.mode = 1
			if r.dram {
				r.mode = 2
			}
		}
	}
}

func (m *Machine) installR800(roms ROMSet) {
	if !roms.R800Compatibility {
		return
	}
	m.r800.enabled = true
	m.r800.parked.Reset()
	m.r800.parked.R800 = true
	m.PCM = m.Sound.EnableTurboRBoard()
	m.Sound.EnableOPLL()
	m.MIDI = newTurboRMIDI()
	if roms.CBIOS != nil {
		m.installCBIOSTurboR(roms.CBIOS)
		return
	}
	m.Traps.RegisterFetch(r800Fetch, func(m *Machine, call TrapCall) TrapDisposition {
		switch call.Address {
		case 0x0462:
			// GT's startup encodes primary/secondary RAM selection in SP,
			// consumed by its BASIC initialization at 7B61. Keep our existing
			// RAM in 3-2 for pages 2/3 instead of GT's physical slot 3-0.
			m.CPU.L = 0xa0
			m.CPU.PC = 0x0464
			return TrapContinue
		case 0x3f43:
			// GT's fourth shadow source is Kanji at 3-1/page1, occupied by
			// the teacher's Disk ROM here. Execute the native LDIR with our
			// actual Kanji slot, then release only this temporary slot view.
			m.r800.kanjiCopy = m.Memory.Mapping()
			m.SelectSlot(0x86, 0x4000)
			m.CPU.H, m.CPU.L = 0x40, 0
			m.CPU.PC = 0x3f46
			return TrapContinue
		case 0x3f4e:
			m.Memory.RestoreSlotSelection(m.r800.kanjiCopy)
			m.PPI.Write(PPIPortA, m.Memory.SlotRead())
			m.CPU.A = 1
			m.CPU.PC = 0x3f50
			return TrapContinue
		}
		return TrapUnhandled
	})
	m.Memory.ArmROMTrap(ROMBIOS, 0x0462, r800Fetch)
	for _, a := range []uint16{0x3f43, 0x3f4e} {
		m.Memory.ArmROMTrap(ROMSub, a, r800Fetch)
	}
}

func (m *Machine) installCBIOSTurboR(abi *CBIOS) {
	m.Traps.RegisterFetch(r800Fetch, func(m *Machine, call TrapCall) TrapDisposition {
		if call.Address == abi.GetCPU {
			m.CPU.A = m.r800.mode
			return TrapReturn
		}
		return m.changeCBIOSCPU()
	})
	m.Memory.ArmROMTrap(ROMBIOS, abi.ChangeCPU, r800Fetch)
	m.Memory.ArmROMTrap(ROMBIOS, abi.GetCPU, r800Fetch)
}

func (m *Machine) changeCBIOSCPU() TrapDisposition {
	mode := m.CPU.A & 3
	if mode == 3 || mode == 2 && m.Memory.MapperSegments() <= 4 {
		return TrapReturn
	}
	// Advance both contexts to the caller's continuation. A subsequent
	// direct S1990 write can resume the parked CPU without reentering CHGCPU.
	// Read the return address before S1990 can change the memory mapping.
	m.popPC()
	if (mode == 0) != (m.r800.mode == 0) {
		src, dst := &m.CPU, &m.r800.parked
		dst.A, dst.F, dst.B, dst.C = src.A, src.F, src.B, src.C
		dst.D, dst.E, dst.H, dst.L = src.D, src.E, src.H, src.L
		dst.A1, dst.F1, dst.B1, dst.C1 = src.A1, src.F1, src.B1, src.C1
		dst.D1, dst.E1, dst.H1, dst.L1 = src.D1, src.E1, src.H1, src.L1
		dst.IX, dst.IY, dst.SP, dst.PC = src.IX, src.IY, src.SP, src.PC
		dst.I, dst.IM = src.I, src.IM
		dst.IFF1, dst.IFF2, dst.PendingEI = src.IFF1, src.IFF2, src.PendingEI
		dst.Halted = false
	}
	m.Out(0xe4, 6)
	m.Out(0xe5, [...]byte{0x60, 0x40, 0x00}[mode])
	return TrapContinue
}

// applyCPUSelection commits a possibly deferred S1990 handoff. OTIR performs
// one transfer per Step, so the source PC/BC/HL are fully advanced before it
// parks. The resumed processor keeps its own registers and execution state.
func (m *Machine) applyCPUSelection() {
	fast := m.r800.mode != 0
	if fast != (m.clockShift == 1) {
		m.switchCPU(fast)
	}
}

func (m *Machine) switchCPU(fast bool) {
	now := m.MasterTicks()
	m.CPU, m.r800.parked = m.r800.parked, m.CPU
	m.clockTicks, m.clockCycle = now, m.CPU.Cycles
	m.clockShift = 4
	if fast {
		m.clockShift = 1
	}
	m.CPU.R800 = fast
	// /INT is a shared device level. IFF, IM, vector and pending NMI
	// belong to the individual CPU and stay with its saved state.
	if m.schedule.running {
		m.refreshCPUSlice()
	} else {
		m.updateInterruptLine()
	}
}

// CPUExecutionMode reports the CHGCPU convention: 0 Z80, 1 R800 ROM, 2 R800 DRAM.
// Both R800 modes retain the installed slots and x8 instruction clock.
func (m *Machine) CPUExecutionMode() byte { return m.r800.mode }
