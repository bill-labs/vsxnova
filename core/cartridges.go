package msx

// ExpandedSlot describes the physical bus, not a second cartridge registry.
func (m *Memory) ExpandedSlot(primary byte) bool { return primary < 4 && m.expanded[primary] }

// ROMHeader inspects an existing physical ROM window without changing mapper,
// slots or allocating RAM. Writable RAM/MegaRAM are registered through SLTATR
// by their installer, never discovered by scanning arbitrary memory contents.
func (m *Memory) ROMHeader(id byte, page int) ([16]byte, bool) {
	var header [16]byte
	if page < 0 || page >= WindowCount || id&0x70 != 0 {
		return header, false
	}
	primary := id & 3
	var desc pageDesc
	if m.expanded[primary] {
		if id&0x80 == 0 {
			return header, false
		}
		desc = m.expansion[primary][(id>>2)&3][page]
	} else {
		if id != primary {
			return header, false
		}
		desc = m.basic[primary][page]
	}
	data := desc.data
	switch desc.kind {
	case pageGR8Net:
		bank := m.gr8.banks[(page-1)*2]
		if bank < gr8FlashFirst || bank >= gr8WizFirst {
			return header, false
		}
		data = m.gr8.rom.data[int(bank-gr8FlashFirst)*gr8PageSize:]
	case pageCartridge, pageDenYoNet:
		if desc.kind == pageDenYoNet && page >= 2 {
			return header, false
		}
		for i := range header {
			header[i] = m.readCartridge(desc.kind, desc.board, uint16(page*PageSize+i))
		}
		return header, true
	case pageROM, pageNetwork:
	case pageSunrise:
		data = m.sunrise.romPage()
	case pageNextor:
		start := int(m.nextorBank) * PageSize
		if start+16 > len(m.nextor) {
			return header, false
		}
		data = m.nextor[start:]
	default:
		return header, false
	}
	if len(data) < 16 {
		return header, false
	}
	copy(header[:], data[:16])
	return header, true
}

// BIOSGeneration returns the system generation byte of the physical MAIN ROM.
func (m *Memory) BIOSGeneration() byte {
	if data := m.basic[0][0].data; len(data) > 0x2d {
		return data[0x2d]
	}
	return 0
}

// CartridgeAddon is a board supported in the auxiliary positions of the slot expander.
type CartridgeAddon string

const CartridgeAddonMegaRAM CartridgeAddon = "megaram"

func (addon CartridgeAddon) Valid() bool {
	return addon == "" || addon == CartridgeAddonMegaRAM || SoundCartridgeSupported(SoundCartridgeProfile(addon))
}

func (m *Memory) setupCartridgeSlot(roms ROMSet, plan SlotPlan) {
	if m.sunrise != nil && len(m.sunrise.firmware) != 0 {
		m.basic[1][1] = pageDesc{kind: pageSunrise}
		return
	}
	m.expanded[MegaRAMSlot] = roms.ExpandCartridgeSlot
	primary := &m.basic[MegaRAMSlot]
	if roms.ExpandCartridgeSlot {
		primary = &m.expansion[MegaRAMSlot][0]
	}
	if roms.Cartridge != nil {
		m.cartridge = installCartridge(primary, roms.Cartridge)
	} else if !roms.EmptyCartridgeSlot {
		m.installMegaRAM(primary)
	}
	if !roms.ExpandCartridgeSlot {
		return
	}
	for position, device := range plan.Slot1 {
		m.installSlotDevice(roms, &m.expansion[MegaRAMSlot][position+1], device)
	}
}

func installCartridge(target *slot, image *CartridgeImage) *cartridgeBoard {
	var board *cartridgeBoard
	if len(image.rom) != 0 || image.soundProfile != "" {
		board = newCartridgeBoard(image)
		for page := range WindowCount {
			if page == 1 || page == 2 && image.mapper != CartridgeFMPAC ||
				image.mapper.ascii16() || image.mapper == CartridgeKonamiSCCMirrored {
				target[page] = pageDesc{kind: pageCartridge, board: board}
			}
		}
	}
	for page, data := range image.pages {
		if len(data) == PageSize {
			// User ROMs have no system-ROM identity or privileged hooks.
			target[page] = pageDesc{kind: pageROM, data: data}
		}
	}
	return board
}

func (m *Memory) installMegaRAM(target *slot) {
	if m.hasMegaRAM {
		panic("msx: only one MegaRAM can use I/O port 8Eh")
	}
	m.hasMegaRAM = true
	target[1], target[2] = pageDesc{kind: pageMegaRAM}, pageDesc{kind: pageMegaRAM}
}
