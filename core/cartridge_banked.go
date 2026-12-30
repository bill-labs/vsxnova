package msx

import (
	"bytes"
	"encoding/binary"

	msxaudio "go.one-one.info/vsxnova/audio"
	"go.one-one.info/vsxnova/internal/localize"
)

type CartridgeMapper string

const (
	CartridgePlain                CartridgeMapper = "plain"
	CartridgeASCII8               CartridgeMapper = "ascii8"
	CartridgeASCII16              CartridgeMapper = "ascii16"
	CartridgeKonami               CartridgeMapper = "konami"
	CartridgeKonamiSCC            CartridgeMapper = "konami-scc"
	CartridgeKonamiSCCMirrored    CartridgeMapper = "konami-scc-mirrored"
	CartridgeFMPAC                CartridgeMapper = "fmpac"
	CartridgeASCII16SRAM2         CartridgeMapper = "ascii16-sram2"
	CartridgeASCII8SRAM8          CartridgeMapper = "ascii8-sram8"
	CartridgeASCII8SRAM8Bit7      CartridgeMapper = "ascii8-sram8-bit7"
	CartridgeASCII8SRAM8Bit7Upper CartridgeMapper = "ascii8-sram8-bit7-upper"
	MaxCartridgeSize                              = 2 * 1024 * 1024
)

func CartridgeMapperSupported(mapper CartridgeMapper) bool {
	switch mapper {
	case CartridgePlain, CartridgeASCII8, CartridgeASCII16, CartridgeKonami, CartridgeKonamiSCC, CartridgeKonamiSCCMirrored, CartridgeFMPAC,
		CartridgeASCII16SRAM2, CartridgeASCII8SRAM8, CartridgeASCII8SRAM8Bit7, CartridgeASCII8SRAM8Bit7Upper:
		return true
	}
	return false
}

func CartridgeSizeSupported(mapper CartridgeMapper, size uint64) bool {
	if mapper == CartridgeFMPAC {
		return size == 4*PageSize
	}
	if (mapper == CartridgeASCII16SRAM2 || mapper == CartridgeASCII8SRAM8) && size > 256*1024 {
		return false
	}
	if mapper.bit7SRAM() && size > 1024*1024 {
		return false
	}
	if mapper.konamiSCC() && size > 512*1024 {
		return false
	}
	if mapper == CartridgePlain {
		return size == 8192 || size == 16384 || size == 32768
	}
	return CartridgeMapperSupported(mapper) && size >= 32768 && size <= MaxCartridgeSize && size&(size-1) == 0
}

// NewCartridge implements only the selected ROM board; it never guesses one.
// ASCII profiles use zeroed latches. Both Konami profiles start at 0/1/2/3;
// Konami without SCC keeps bank 0 fixed.
// These software reset states do not model unspecified electrical power-up.
func NewCartridge(data []byte, mapper CartridgeMapper) (*CartridgeImage, error) {
	if mapper == CartridgePlain {
		return NewPlainCartridge(data)
	}
	if !CartridgeSizeSupported(mapper, uint64(len(data))) {
		if mapper == CartridgeFMPAC {
			return nil, localize.Errorf("msx: FM-PAC requires a 64 KiB ROM")
		}
		if mapper.bit7SRAM() {
			return nil, localize.Errorf("msx: %s requires a power-of-two ROM from 32 through 1024 KiB", mapper)
		}
		if mapper.SRAMSize() != 0 {
			return nil, localize.Errorf("msx: %s requires a power-of-two ROM from 32 through 256 KiB", mapper)
		}
		if mapper.konamiSCC() {
			return nil, localize.Errorf("msx: %s requires a power-of-two ROM from 32 through 512 KiB", mapper)
		}
		return nil, localize.Errorf("msx: unsupported %q cartridge size %d; banked ROMs require a power of two from 32 KiB through 2 MiB", mapper, len(data))
	}
	if !bytes.Equal(data[:2], []byte("AB")) {
		return nil, localize.Errorf("msx: banked cartridge requires an AB header at file offset zero")
	}
	init := binary.LittleEndian.Uint16(data[2:4])
	if mapper == CartridgeFMPAC && init >= 0x8000 {
		return nil, localize.Errorf("msx: FM-PAC INIT %04X is outside 4000-7FFF", init)
	}
	if init != 0 && (init < 0x4000 || init >= 0xc000) {
		return nil, localize.Errorf("msx: banked cartridge INIT %04X is outside 4000-BFFF", init)
	}
	// The header sits in page 1, where the BIOS never reads TEXT: many
	// banked images keep code or a name in its bytes (APP-MSX-052).
	return &CartridgeImage{size: len(data), mapper: mapper, rom: bytes.Clone(data)}, nil
}

// A board owns latches, never ROM data. Each Memory gets its own board.
type cartridgeBoard struct {
	image     *CartridgeImage
	banks     [4]byte
	scc       *msxaudio.SCC
	clock     func() uint64
	sram      []byte
	volatile  []byte
	soundMode byte
	fmPAC     *fmPAC
}

func newCartridgeBoard(image *CartridgeImage) *cartridgeBoard {
	b := &cartridgeBoard{image: image}
	if image.soundProfile != "" {
		b.banks = [4]byte{0, 1, 2, 3}
		b.volatile = make([]byte, 128*1024)
		b.scc = msxaudio.NewSCCPlus()
		return b
	}
	if image.mapper == CartridgeKonami || image.mapper.konamiSCC() {
		b.banks = [4]byte{0, 1, 2, 3}
	}
	if image.mapper.konamiSCC() {
		b.scc = msxaudio.NewSCC()
	}
	if size := image.SRAMSize(); size != 0 {
		b.sram = bytes.Repeat([]byte{255}, size)
	}
	if image.mapper == CartridgeFMPAC {
		b.fmPAC = &fmPAC{}
	}
	return b
}

func (b *cartridgeBoard) read(address uint16) byte {
	if b.fmPAC != nil {
		return b.fmPAC.read(address, b.image.rom, b.sram)
	}
	if b.image.soundProfile != "" {
		return b.readSoundCartridge(address)
	}
	if b.sccSelected(address) {
		return b.scc.Read(byte(address), b.time())
	}
	if b.image.mapper == CartridgeKonamiSCCMirrored && (address < 0x4000 || address >= 0xc000) {
		// Only ROM is mirrored. The SCC port window uses the original address.
		address ^= 0x8000
	}
	unit, window := 8192, int(address>>13)-2
	if b.image.mapper.ascii16() {
		unit, window = PageSize, int(address>>14&1)^1
	} else if address < 0x4000 || address >= 0xc000 {
		return 255
	}
	if b.sramSelected(window) {
		return b.sram[int(address)&(len(b.sram)-1)]
	}
	bank := int(b.banks[window]) & (len(b.image.rom)/unit - 1)
	return b.image.rom[bank*unit+(int(address)&(unit-1))]
}

func (b *cartridgeBoard) write(address uint16, value byte) {
	if b.fmPAC != nil {
		b.fmPAC.write(address, value, b.sram)
		return
	}
	if b.image.soundProfile != "" {
		b.writeSoundCartridge(address, value)
		return
	}
	// Royal Blood's bit-7 board also exposes the lower write window used
	// by its resident SRAM block driver.
	writable := address >= 0x8000 && address < 0xc000 ||
		b.image.mapper == CartridgeASCII8SRAM8Bit7 && address >= 0x4000 && address < 0x6000
	if writable {
		window := int(address>>13) - 2
		if b.image.mapper.ascii16() {
			window = 1
		}
		if b.sramSelected(window) {
			b.sram[int(address)&(len(b.sram)-1)] = value
			return
		}
	}
	if b.sccSelected(address) {
		b.scc.Write(byte(address), value, b.time())
		return
	}
	index := -1
	switch b.image.mapper {
	case CartridgeASCII8, CartridgeASCII8SRAM8, CartridgeASCII8SRAM8Bit7, CartridgeASCII8SRAM8Bit7Upper:
		if address >= 0x6000 && address < 0x8000 {
			index = int(address-0x6000) >> 11
		}
	case CartridgeASCII16, CartridgeASCII16SRAM2:
		if address&0xf800 == 0x6000 || address&0xf800 == 0x7000 {
			index = int(address >> 12 & 1)
		}
	case CartridgeKonami:
		if address >= 0x6000 && address < 0xc000 {
			index = int(address-0x4000) >> 13
		}
	case CartridgeKonamiSCC, CartridgeKonamiSCCMirrored:
		switch address & 0xf800 {
		case 0x5000, 0x7000, 0x9000, 0xb000:
			index = int(address>>13) - 2
			value &= 0x3f
		}
	}
	if index >= 0 {
		b.banks[index] = value
	}
}

func (mapper CartridgeMapper) ascii16() bool {
	return mapper == CartridgeASCII16 || mapper == CartridgeASCII16SRAM2
}

func (mapper CartridgeMapper) konamiSCC() bool {
	return mapper == CartridgeKonamiSCC || mapper == CartridgeKonamiSCCMirrored
}

func (mapper CartridgeMapper) bit7SRAM() bool {
	return mapper == CartridgeASCII8SRAM8Bit7 || mapper == CartridgeASCII8SRAM8Bit7Upper
}

func (b *cartridgeBoard) sramSelected(window int) bool {
	switch b.image.mapper {
	case CartridgeASCII16SRAM2:
		return b.banks[window] == 0x10
	case CartridgeASCII8SRAM8:
		return b.banks[window]&0x20 != 0
	case CartridgeASCII8SRAM8Bit7, CartridgeASCII8SRAM8Bit7Upper:
		return b.banks[window]&0x80 != 0
	}
	return false
}

func (b *cartridgeBoard) time() uint64 {
	if b.clock != nil {
		return b.clock()
	}
	return 0
}

func (b *cartridgeBoard) sccSelected(address uint16) bool {
	return b.scc != nil && b.banks[2]&0x3f == 0x3f && address >= 0x9800 && address < 0xa000
}
