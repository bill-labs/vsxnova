package msx

import (
	"bytes"
	"encoding/binary"
	"go.one-one.info/vsxnova/internal/localize"
)

// CartridgeImage holds immutable ROM data or a ROM-less board configuration.
// Per-machine bank latches live in Memory. The core opens no files.
type CartridgeImage struct {
	pages        [WindowCount][]byte
	size         int
	basic        bool
	mapper       CartridgeMapper
	soundProfile SoundCartridgeProfile
	rom          []byte
}

func (c *CartridgeImage) Size() int               { return c.size }
func (c *CartridgeImage) NeedsBASIC() bool        { return c.basic }
func (c *CartridgeImage) Mapper() CartridgeMapper { return c.mapper }

// NewPlainCartridge accepts the initial 8/16/32 KiB layouts (APP-MSX-050).
// It owns a copy of the supplied bytes; callers may reuse their input buffer.
func NewPlainCartridge(data []byte) (*CartridgeImage, error) {
	if len(data) != 8192 && len(data) != PageSize && len(data) != 2*PageSize {
		return nil, localize.Errorf("msx: unsupported plain cartridge size %d; expected 8192, 16384 or 32768 bytes; banked images require a different board", len(data))
	}
	c := &CartridgeImage{size: len(data), mapper: CartridgePlain}
	word := func(offset int) uint16 { return binary.LittleEndian.Uint16(data[offset:]) }
	header := -1
	for offset := 0; offset < len(data); offset += PageSize {
		if bytes.Equal(data[offset:offset+2], []byte{'A', 'B'}) {
			header = offset
			break
		}
	}
	if header < 0 {
		return nil, localize.Errorf("msx: plain cartridge has no AB header at a page boundary")
	}
	init, text := word(header+2), word(header+8)
	page := 1
	if len(data) < 2*PageSize && init >= 0x8000 && init < 0xc000 {
		page = 2
	}
	if init == uint16(page*PageSize+header+4) {
		// Code begins immediately after the INIT pointer in a four-byte header.
		text = 0
	}
	c.basic = text != 0
	if len(data) < 2*PageSize && c.basic {
		page = 2
	}
	start, end := uint16(page*PageSize), (page+1)*PageSize
	if len(data) == 2*PageSize {
		end = 0xc000
	}
	if init != 0 && (int(init) < int(start) || int(init) >= end) {
		return nil, localize.Errorf("msx: cartridge INIT %04X is outside its plain ROM aperture", init)
	}
	if text != 0 && (text < 0x8000 || text >= 0xc000) {
		return nil, localize.Errorf("msx: cartridge BASIC TEXT %04X is outside page 2", text)
	}
	image := bytes.Clone(data)
	if len(image) == 8192 {
		// A13 is not decoded by this 8 KiB board inside the selected page.
		image = append(image, image...)
	}
	for offset := 0; offset < len(image); offset += PageSize {
		c.pages[page+offset/PageSize] = image[offset : offset+PageSize]
	}
	return c, nil
}
