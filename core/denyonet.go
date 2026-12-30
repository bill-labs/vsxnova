package msx

import (
	"go.one-one.info/vsxnova/internal/localize"
	"slices"
)

const denyoFlashSize = 0x80000

// DenYoNetROM is an immutable flash image. The original firmware releases are
// short binaries assembled at 4000h. Complete flash dumps start at 0000h.
type DenYoNetROM struct {
	data []byte
}

func DenYoNetROMSizeSupported(size uint64) bool {
	return size >= 16 && size <= PageSize || size == denyoFlashSize
}

func NewDenYoNetROM(data []byte) (*DenYoNetROM, error) {
	if len(data) >= 16 && len(data) <= PageSize && string(data[:2]) == "AB" {
		flash := make([]byte, PageSize+len(data))
		copy(flash[:PageSize], emptyPage[:])
		copy(flash[PageSize:], data)
		return &DenYoNetROM{data: flash}, nil
	}
	if len(data) == denyoFlashSize {
		return &DenYoNetROM{data: append([]byte(nil), data...)}, nil
	}
	return nil, localize.Errorf("msx: DenYoNet requires a short cartridge ROM or a 512 KiB flash image")
}

// WithMAC returns a separate image with the firmware's factory MAC field
// (4010h in the boot bank) set for this virtual cartridge.
func (rom *DenYoNetROM) WithMAC(mac [6]byte) (*DenYoNetROM, error) {
	const offset = PageSize + 0x10
	if len(rom.data) < offset+len(mac) || string(rom.data[PageSize:PageSize+2]) != "AB" {
		return nil, localize.Errorf("msx: DenYoNet ROM has no boot MAC field")
	}
	data := slices.Clone(rom.data)
	copy(data[offset:], mac[:])
	return &DenYoNetROM{data: data}, nil
}

type denyoNet struct {
	rom     *DenYoNetROM
	wiz     w5100
	mapping byte
}

func newDenYoNet(rom *DenYoNetROM, frames EthernetFramePort, sockets W5100SocketPort) *denyoNet {
	d := &denyoNet{rom: rom}
	d.wiz.port = frames
	d.wiz.offload = sockets
	d.wiz.reset()
	return d
}

func (d *denyoNet) wizAddress(address uint16) uint16 {
	bit := byte(0x10) << ((address >> 14) - 2)
	offset := address & (PageSize - 1)
	if d.mapping&bit != 0 {
		offset |= PageSize
	}
	return offset
}

func (d *denyoNet) read(address uint16) byte {
	if address >= 0x8000 {
		return d.wiz.read(d.wizAddress(address))
	}
	offset := int(d.mapping&15)*0x8000 + int(address)
	if offset >= len(d.rom.data) {
		return 0xff
	}
	return d.rom.data[offset]
}

func (d *denyoNet) write(address uint16, value byte) {
	if address >= 0x8000 {
		d.wiz.write(d.wizAddress(address), value)
	}
}

func (d *denyoNet) leds() byte {
	// DenYoNet's LED port uses active-low signals. The virtual link is full
	// duplex at 100 Mb/s.
	if d.wiz.port != nil && d.wiz.port.LinkUp() {
		return 0xc7
	}
	return 0xff
}
