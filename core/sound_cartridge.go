package msx

import "go.one-one.info/vsxnova/internal/localize"

// SoundCartridgeProfile describes the installed RAM chips. It is not a ROM
// mapper and has no battery-backed snapshot or firmware file.
type SoundCartridgeProfile string

const (
	SoundCartridgeSnatcher   SoundCartridgeProfile = "snatcher"
	SoundCartridgeSDSnatcher SoundCartridgeProfile = "sd-snatcher"
	SoundCartridgeExpanded   SoundCartridgeProfile = "expanded"
)

func SoundCartridgeSupported(profile SoundCartridgeProfile) bool {
	switch profile {
	case SoundCartridgeSnatcher, SoundCartridgeSDSnatcher, SoundCartridgeExpanded:
		return true
	}
	return false
}

// NewSoundCartridge returns a reusable immutable configuration. Each machine
// constructs independent volatile RAM, bank latches and SCC+ sound state.
func NewSoundCartridge(profile SoundCartridgeProfile) (*CartridgeImage, error) {
	if !SoundCartridgeSupported(profile) {
		return nil, localize.Errorf("msx: sound cartridge requires snatcher, sd-snatcher or expanded")
	}
	return &CartridgeImage{soundProfile: profile}, nil
}

func (b *cartridgeBoard) soundRAMOffset(address uint16) (int, bool) {
	if address < 0x4000 || address >= 0xc000 {
		return 0, false
	}
	bank := int(b.banks[int(address>>13)-2] & 15)
	switch b.image.soundProfile {
	case SoundCartridgeSnatcher:
		if bank >= 8 {
			return 0, false
		}
	case SoundCartridgeSDSnatcher:
		if bank < 8 {
			return 0, false
		}
	}
	return bank*8192 + int(address&8191), true
}

// Mode and aperture gates follow the real hardware reference in docs/scc-plus.md.
func (b *cartridgeBoard) soundRAMWritable(window int) bool {
	if b.soundMode&0x10 != 0 {
		return true
	}
	switch window {
	case 0, 1:
		return b.soundMode&(1<<window) != 0
	case 2:
		return b.soundMode&0x24 == 0x24
	}
	return false
}

func (b *cartridgeBoard) soundPort(address uint16) bool {
	// RAM mode suppresses sound writes, not reads. The mode-register
	// addresses always read their underlying RAM cells.
	if address == 0xbffe || address == 0xbfff {
		return false
	}
	if b.soundMode&0x20 != 0 {
		return address >= 0xb800 && address < 0xc000 && b.banks[3]&0x80 != 0
	}
	return address >= 0x9800 && address < 0xa000 && b.banks[2]&0x3f == 0x3f
}

func (b *cartridgeBoard) readSoundCartridge(address uint16) byte {
	if b.soundPort(address) {
		return b.scc.Read(byte(address), b.time())
	}
	if offset, ok := b.soundRAMOffset(address); ok {
		return b.volatile[offset]
	}
	return 255
}

func (b *cartridgeBoard) writeSoundCartridge(address uint16, value byte) {
	// The mode register remains reachable while all RAM windows are writable.
	if address == 0xbffe || address == 0xbfff {
		b.scc.SetEnhanced(value&0x20 != 0, b.time())
		b.soundMode = value & 0x37
		return
	}
	if address < 0x4000 || address >= 0xc000 {
		return
	}
	window := int(address>>13) - 2
	if b.soundRAMWritable(window) {
		if offset, ok := b.soundRAMOffset(address); ok {
			b.volatile[offset] = value
		}
		return
	}
	if b.soundPort(address) {
		b.scc.Write(byte(address), value, b.time())
		return
	}
	switch address & 0xf800 {
	case 0x5000, 0x7000, 0x9000, 0xb000:
		b.banks[window] = value
	}
}
