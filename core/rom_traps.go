package msx

import "go.one-one.info/emulation/z80"

// ROMPage names physical 16K pages, never CPU windows or slot coordinates.
// Banked firmware has one identity per backing page. These identities and
// trap tables belong to one Memory, even when machines share immutable bytes.
type ROMPage uint8

const (
	ROMBIOS ROMPage = iota + 1
	ROMBASIC
	ROMSub
	ROMCPM
	ROMDisk
	ROMKNJDRV0
	ROMKNJDRV1
	ROMNextor0
	ROMNextor1
	ROMNextor2
	ROMNextor3
	ROMNextor4
	ROMNextor5
	ROMNextor6
	ROMNextor7
	ROMPainter0
	ROMPainter1
	ROMPainter2
	ROMPainter3
	ROMNetwork0
	ROMNetwork1
	ROMFMMIDI
	ROMVSX
	ROMConsole
	ROMNetworkService
	ROMPages
)

func (m *Memory) physicalROM(data []byte, page int, id ROMPage) pageDesc {
	desc := romPage(data, page)
	if desc.kind == pageROM {
		desc.rom = id
		m.romPresent[id] = true
	}
	return desc
}

// ArmROMTrap changes instruction fetches only. Read, inter-slot reads, block
// copies and exported ROM bytes still see the exact original firmware.
func (m *Memory) ArmROMTrap(page ROMPage, offset uint16, code uint16) bool {
	if page == 0 || page >= ROMPages || !m.romPresent[page] || offset >= PageSize ||
		code == 0 || code == z80.TrapTTRAP || code == z80.TrapROMTRAP {
		return false
	}
	if m.romTraps[page] == nil {
		m.romTraps[page] = new([PageSize]uint16)
	}
	m.romTraps[page][offset] = code
	if m.dram != nil && m.dram.pages[page] != nil {
		m.invalidateDRAMTraps()
	}
	m.updateMap()
	return true
}

func (m *Memory) ROMTrap(page ROMPage, offset uint16) (uint16, bool) {
	if page == 0 || page >= ROMPages || !m.romPresent[page] || offset >= PageSize {
		return 0, false
	}
	if m.romTraps[page] == nil {
		return 0, true
	}
	return m.romTraps[page][offset], true
}

func (m *Memory) ClearROMTrap(page ROMPage, offset uint16) bool {
	if _, ok := m.ROMTrap(page, offset); !ok {
		return false
	}
	if m.romTraps[page] != nil {
		m.romTraps[page][offset] = 0
	}
	if m.dram != nil {
		if shadow := m.dram.pages[page]; shadow != nil && shadow.traps != nil {
			shadow.traps[offset] = 0
		}
	}
	return true
}

// ContinueROMInstruction declines a fetch hook and executes the original
// instruction once. The hook remains installed for subsequent callers.
func (m *Machine) ContinueROMInstruction(page ROMPage, code uint16) TrapDisposition {
	memory, pc := m.Memory, m.CPU.PC
	if page == 0 || page >= ROMPages || code == 0 || memory.romFetchCode(pc) != code {
		return TrapUnhandled
	}
	table := memory.windows[pc>>14].traps
	if table != memory.romTraps[page] {
		if memory.dram == nil {
			return TrapUnhandled
		}
		shadow := memory.dram.pages[page]
		if shadow == nil || table != shadow.traps {
			return TrapUnhandled
		}
	}
	offset := pc & (PageSize - 1)
	table[offset] = 0
	defer func() { table[offset] = code }()
	if trap := m.stepCPU(); trap.Active() {
		return TrapUnhandled
	}
	return TrapContinue
}

func (m *Memory) Fetch(address uint16) (byte, uint16) {
	opcode := m.Read(address)
	w := &m.windows[address>>14]
	if w.traps == nil || w.traps[address&(PageSize-1)] == 0 {
		return opcode, 0
	}
	return opcode, m.romFetchCode(address)
}

// romFetchCode checks the selected companion without repeating a bus read.
func (m *Memory) romFetchCode(address uint16) uint16 {
	w := &m.windows[address>>14]
	if w.traps == nil {
		return 0
	}
	code := w.traps[address&(PageSize-1)]
	if code != 0 && ((w.expandedLast && address == 0xffff) ||
		(w.network && networkSRAMAddress(address)) ||
		(w.sunrise && m.sunrise.overlaysROM(address))) {
		return 0
	}
	return code
}
