package msx

import (
	"go.one-one.info/vsxnova/internal/localize"
	"slices"
)

const (
	gr8PageSize   = 0x2000
	gr8FlashSize  = 64 * gr8PageSize
	gr8RegsStart  = 0x1fc0
	gr8FlashFirst = 0x80
	gr8WizFirst   = 0xc0
	gr8ConfigPage = 0xff
)

// GR8NetROM is the read-only flash used by the mode-0 network cartridge.
type GR8NetROM struct {
	data []byte
}

func GR8NetROMSizeSupported(size uint64) bool {
	return size == gr8FlashSize || size == gr8FlashSize+2*gr8PageSize
}

// NewGR8NetROM accepts a flash dump or the vendor's update.bin. The update
// package carries the configuration page separately from the flash program.
func NewGR8NetROM(data []byte) (*GR8NetROM, error) {
	if !GR8NetROMSizeSupported(uint64(len(data))) || string(data[:2]) != "AB" ||
		string(data[0x1fb8:0x1fbe]) != "GR8NET" {
		return nil, localize.Errorf("msx: expected GR8NET flash or update.bin")
	}
	flash := append([]byte(nil), data[:gr8FlashSize]...)
	if len(data) > gr8FlashSize {
		// The vendor flasher replaces logical page BF with update page 40h.
		copy(flash[gr8FlashSize-gr8PageSize:], data[gr8FlashSize:gr8FlashSize+gr8PageSize])
	}
	return &GR8NetROM{data: flash}, nil
}

// WithMAC returns a separate image with the address stored at offset 1
// within configuration page BFh, as written by the GR8NET firmware updater.
func (rom *GR8NetROM) WithMAC(mac [6]byte) *GR8NetROM {
	data := slices.Clone(rom.data)
	copy(data[gr8FlashSize-gr8PageSize+1:], mac[:])
	return &GR8NetROM{data: data}
}

// GR8NET Programmer's Guide, sections 11.1 through 11.6.1. The mode-0 reset
// map starts at the flash entry point after the FPGA boot page hands off.
type gr8Net struct {
	rom                        *GR8NetROM
	wiz                        w5100
	timer                      gr8NetTimer
	clock                      func() uint64
	timerChanged               func()
	ram                        []byte
	config                     [gr8PageSize]byte
	regs                       [64]byte
	banks                      [4]byte
	mapper, selection, idIndex byte
	prefetch                   byte
	start, end                 uint32
}

func newGR8Net(rom *GR8NetROM, frames EthernetFramePort, sockets W5100SocketPort) *gr8Net {
	g := &gr8Net{rom: rom, ram: make([]byte, 128*gr8PageSize), mapper: 0x10,
		banks: [4]byte{0x80, 0x81, 0x82, 0x83}}
	g.wiz.port, g.wiz.offload = frames, sockets
	g.wiz.reset()
	return g
}

func (g *gr8Net) setMapper(value byte) {
	if value&0x0f == 0 {
		g.mapper = value
	}
}

func (g *gr8Net) memoryPage(address uint16) (bank, offset int) {
	return int(address-0x4000) / gr8PageSize, int(address) & (gr8PageSize - 1)
}

func (g *gr8Net) read(address uint16) byte {
	bank, offset := g.memoryPage(address)
	if offset >= gr8RegsStart && g.mapper&(0x10<<bank) != 0 {
		return g.readRegister(byte(offset))
	}
	return g.readPage(g.banks[bank], offset)
}

func (g *gr8Net) write(address uint16, value byte) {
	bank, offset := g.memoryPage(address)
	if offset >= gr8RegsStart && g.mapper&(0x10<<bank) != 0 {
		g.writeRegister(byte(offset), value)
		return
	}
	g.writePage(g.banks[bank], offset, value)
}

func (g *gr8Net) readPage(page byte, offset int) byte {
	switch {
	case page < gr8FlashFirst:
		return g.ram[int(page)*gr8PageSize+offset]
	case page < gr8WizFirst:
		return g.rom.data[int(page-gr8FlashFirst)*gr8PageSize+offset]
	case page < gr8WizFirst+4:
		return g.wiz.read(uint16(int(page-gr8WizFirst)*gr8PageSize + offset))
	case page == gr8ConfigPage:
		return g.config[offset]
	default:
		return 0xff
	}
}

func (g *gr8Net) writePage(page byte, offset int, value byte) {
	switch {
	case page < gr8FlashFirst:
		g.ram[int(page)*gr8PageSize+offset] = value
	case page >= gr8WizFirst && page < gr8WizFirst+4:
		g.wiz.write(uint16(int(page-gr8WizFirst)*gr8PageSize+offset), value)
	case page == gr8ConfigPage:
		g.config[offset] = value
	}
}

func (g *gr8Net) in(port byte) byte {
	if g.selection&0xc0 != 0 || g.regs[0xe4-0xc0] == 0 {
		return 0xff
	}
	if port == 0x5e {
		return g.selection
	}
	switch g.selection & 0x0f {
	case 0:
		id := [...]byte{'G', 'R', '8', 'N', 0xe7, 0x07, 11, 24}
		value := id[g.idIndex]
		g.idIndex = (g.idIndex + 1) % byte(len(id))
		return value
	case 1:
		return g.regs[0xe4-0xc0]
	case 2:
		return g.mapper
	case 3:
		return 0
	case 4:
		return 12 // Regular FPGA engine v0.12.
	case 5:
		return g.prefetchRead()
	default:
		return 0xff
	}
}

func (g *gr8Net) out(port, value byte) {
	if port == 0x5e {
		g.selection, g.idIndex = value, 0
		return
	}
	if g.selection&0xc0 != 0 || g.regs[0xe4-0xc0] == 0 {
		return
	}
	switch g.selection & 0x0f {
	case 1:
		g.regs[0xe4-0xc0] = value
	case 2:
		g.setMapper(value)
	case 5:
		g.prefetchWrite(value)
	}
}

func (g *gr8Net) readRegister(reg byte) byte {
	switch reg {
	case 0xdd:
		return g.selection
	case 0xde:
		return g.mapper
	case 0xdf:
		return 0
	case 0xe0, 0xe1, 0xe2, 0xe3:
		return g.banks[reg-0xe0]
	case gr8TimerControl, gr8TimerLow, gr8TimerLow + 1, gr8TimerHigh:
		return g.timer.read(reg, g.timerTick())
	case 0xf7:
		if g.start == g.end {
			return g.prefetch | 1
		}
		return g.prefetch
	case 0xf8, 0xf9:
		return byte(g.start >> (8 * (reg - 0xf8)))
	case 0xfa, 0xfb:
		return byte(g.end >> (8 * (reg - 0xfa)))
	case 0xfc:
		return byte(g.end>>16)<<4 | byte(g.start>>16)
	case 0xfd, 0xfe:
		return g.prefetchRead()
	default:
		return g.regs[reg-0xc0]
	}
}

func (g *gr8Net) writeRegister(reg, value byte) {
	switch reg {
	case 0xdc:
		if value&0x80 != 0 {
			g.regs[reg-0xc0] = 0
		} else if g.regs[reg-0xc0] == 0 {
			g.regs[reg-0xc0] = value
		}
	case 0xde:
		g.setMapper(value)
	case 0xdd, 0xdf:
	case 0xe0, 0xe1, 0xe2, 0xe3:
		g.banks[reg-0xe0] = value
	case gr8TimerControl:
		g.timer.writeControl(value, g.timerTick())
		if g.timerChanged != nil {
			g.timerChanged()
		}
	case gr8TimerLow, gr8TimerLow + 1, gr8TimerHigh:
		g.timer.writeCount(reg, value, g.timerTick())
	case 0xf7:
		g.prefetch = value & 0xee
	case 0xf8, 0xf9:
		shift := 8 * (reg - 0xf8)
		g.start = g.start&^(0xff<<shift) | uint32(value)<<shift
	case 0xfa, 0xfb:
		shift := 8 * (reg - 0xfa)
		g.end = g.end&^(0xff<<shift) | uint32(value)<<shift
	case 0xfc:
		g.start = g.start&0xffff | uint32(value&15)<<16
		g.end = g.end&0xffff | uint32(value>>4)<<16
	case 0xfd, 0xfe:
		g.prefetchWrite(value)
	default:
		g.regs[reg-0xc0] = value
	}
}

func (g *gr8Net) timerTick() uint64 {
	if g.clock != nil {
		return g.clock()
	}
	return 0
}

func (g *gr8Net) prefetchPage() (byte, int) {
	offset := int(g.start) & (gr8PageSize - 1)
	switch (g.prefetch >> 1) & 3 {
	case 0:
		return byte(g.start >> 13), offset
	case 1:
		return gr8FlashFirst + (byte(g.start>>13) & 63), offset
	case 2:
		return gr8WizFirst + (byte(g.start>>13) & 3), offset
	default:
		return 0xfd, offset
	}
}

func (g *gr8Net) prefetchRead() byte {
	page, offset := g.prefetchPage()
	value := g.readPage(page, offset)
	g.advancePrefetch(value)
	return value
}

func (g *gr8Net) prefetchWrite(value byte) {
	page, offset := g.prefetchPage()
	g.writePage(page, offset, value)
	g.advancePrefetch(value)
}

func (g *gr8Net) advancePrefetch(value byte) {
	next := (g.start + 1) & 0xfffff
	if g.prefetch&8 != 0 {
		next = g.start&^g.end | next&g.end
	}
	g.start = next
	state := g.prefetch >> 5
	switch value {
	case '\r':
		if state == 2 || state == 4 {
			state = 3
		} else {
			state = 1
		}
	case '\n':
		switch state {
		case 1:
			state = 2
		case 3:
			state = 4
		default:
			state = 0
		}
	default:
		state = 0
	}
	g.prefetch = g.prefetch&0x1f | state<<5
}
