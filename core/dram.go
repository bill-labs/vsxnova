package msx

// A shadow keeps its system ROM identity while the mapper segment supplies
// its bytes. Ordinary mapper windows never inherit the system fetch hooks.
type dramPage struct {
	segment byte
	source  []byte
	traps   *[PageSize]uint16
}

type dramMemory struct {
	active, pending bool
	pages           [ROMPages]*dramPage
}

func (m *Memory) installDRAM(roms ROMSet) {
	m.dram = &dramMemory{}
	for i, image := range []struct {
		id   ROMPage
		data []byte
	}{{ROMBIOS, roms.BIOS}, {ROMBASIC, roms.BASIC}, {ROMSub, roms.XBIOS}, {ROMKNJDRV0, roms.KNJDRV}} {
		if len(image.data) >= PageSize {
			shadow := &dramPage{
				segment: byte(len(m.ram) - 4 + i), source: image.data[:PageSize],
			}
			m.dram.pages[image.id] = shadow
			if roms.CBIOS != nil {
				copy(m.ramPage(shadow.segment), shadow.source)
			}
		}
	}
	// Original firmware populates its shadows with ordinary CPU writes at
	// boot. Selecting DRAM never copies or restores their contents.
}

func (m *Memory) hiddenDRAMSegment(segment byte) bool {
	return m.dram != nil && m.dram.active && int(segment) >= len(m.ram)-4
}

func (m *Memory) setDRAMMode(active bool) {
	if m.dram == nil || m.dram.active == active {
		return
	}
	m.dram.active, m.dram.pending = active, active
	m.updateMap()
}

func (m *Memory) invalidateDRAMTraps() {
	if m.dram != nil && m.dram.active && !m.dram.pending {
		m.dram.pending = true
		m.updateMap()
	}
}

// validateDRAMTraps runs in the dispatcher, never Fetch. The first dispatched
// fetch hook after ROM->DRAM checks every armed shadow hook's byte, exactly.
// ROM hooks remain unconditional. Only the per-shadow tables are filtered.
func (m *Memory) validateDRAMTraps() bool {
	if m.dram == nil || !m.dram.pending {
		return false
	}
	for id, shadow := range m.dram.pages {
		if shadow == nil {
			continue
		}
		original := m.romTraps[id]
		if original == nil {
			shadow.traps = nil
			continue
		}
		if shadow.traps == nil {
			shadow.traps = new([PageSize]uint16)
		}
		*shadow.traps = *original
		backing := m.ramPage(shadow.segment)
		for offset, code := range original {
			if code != 0 && backing[offset] != shadow.source[offset] {
				shadow.traps[offset] = 0
			}
		}
	}
	m.dram.pending = false
	m.updateMap()
	return true
}
