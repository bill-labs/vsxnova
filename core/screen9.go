package msx

import (
	"bytes"
	"encoding/binary"

	"go.one-one.info/emulation/z80"
)

const (
	screen9Rows         = 24
	screen9Bitmap       = 0x10000
	screen9BytesPerLine = 128
)

var screen9Registers = [...]byte{0, 1, 2, 7, 8, 9, 13, 23, 25, 26, 27}

// The BIOS keeps its text name and pattern tables below 64 KiB. Its native
// console, including the line editor and cursor, still accesses those tables.
// The displayed GRAPHIC 5 bitmap lives in the upper two pages of VRAM.
type screen9Console struct {
	registers [len(screen9Registers)]byte
	palette   [16]uint32
	pattern   uint32
	width     int
	font      [2048]byte
	cells     [screen9Rows][80]byte
	redraw    bool
}

func (m *Machine) SupportsScreen9() bool { return m.screen9Available }
func (m *Machine) Screen9Active() bool   { return m.screen9 != nil && m.VDP.Mode == ModeGraphic5 }
func (m *Machine) Screen9Korean() bool   { return m.Screen9Active() && m.screen9.width == 64 }

// Screen9TextLayout describes the BIOS name table backing the bitmap console.
// The first text cell may be centred within a wider hardware row.
func (m *Machine) Screen9TextLayout() (base, stride, width int, ok bool) {
	if !m.Screen9Active() {
		return 0, 0, 0, false
	}
	width = m.screen9.width
	stride = 80
	if width <= 40 {
		stride = 40
	}
	base = int(m.Read(0xf922)) | int(m.Read(0xf923))<<8
	base += (stride - width + 1) / 2
	ok = base+(screen9Rows-1)*stride+width <= screen9Bitmap
	return
}

// StartScreen9 takes over the display after the firmware initialized SCREEN 0.
func (m *Machine) StartScreen9() bool {
	if !m.SupportsScreen9() || m.Read(0xfcaf) != 0 ||
		(m.VDP.Mode != ModeText1 && m.VDP.Mode != ModeText2) {
		return false
	}
	v := m.VDP
	c := &screen9Console{palette: v.Palette, pattern: uint32(v.Registers[4]&0x3f) << 11, redraw: true}
	for i, r := range screen9Registers {
		c.registers[i] = v.Registers[r]
	}
	m.screen9 = c
	m.configureScreen9(int(m.Read(0xf3b0)))
	m.refreshScreen9(m.MasterTicks())
	return true
}

// StopScreen9 returns the display registers to the BIOS's text setup. A guest
// that already programmed a different mode keeps its new register values.
func (m *Machine) StopScreen9() {
	m.stopScreen9(m.MasterTicks())
}

func (m *Machine) stopScreen9(tick uint64) {
	c := m.screen9
	if c == nil {
		return
	}
	v := m.VDP
	v.renderCheck(tick)
	v.command.run(v, tick)
	m.screen9 = nil
	copy(v.Palette[1:4], c.palette[1:4])
	if v.Mode == ModeGraphic5 && m.Read(0xfcaf) == 0 {
		for i, r := range screen9Registers {
			v.setRegister(tick, r, c.registers[i])
		}
	}
	m.refreshVDPSlice(tick)
}

func (m *Machine) configureScreen9(width int) {
	c, v, tick := m.screen9, m.VDP, m.MasterTicks()
	c.width, c.redraw = min(max(width, 1), 80), true
	v.command.run(v, tick)
	v.setRegister(tick, 0, v.Registers[0]&^0x0e|0x08)
	v.setRegister(tick, 1, v.Registers[1]&^0x18)
	v.setRegister(tick, 8, v.Registers[8]|0x0a)
	r9, r2 := v.Registers[9]&^0x8c, byte(0x5f)
	if width == 64 {
		r9, r2 = r9|0x0c, 0x7f
	}
	v.setRegister(tick, 9, r9)
	v.setRegister(tick, 2, r2)
	for _, r := range [...]byte{13, 23, 25, 26, 27} {
		v.setRegister(tick, r, 0)
	}
	v.setRegister(tick, 7, 0x0a)
	m.refreshVDPSlice(tick)
}

func (m *Machine) refreshScreen9(tick uint64) {
	c, v := m.screen9, m.VDP
	if v.Mode != ModeGraphic5 || m.Read(0xfcaf) != 0 {
		m.stopScreen9(tick)
		return
	}
	if v.Registers[2] != 0x5f && v.Registers[2] != 0x7f {
		m.stopScreen9(tick)
		return
	}
	for i, addr := range [...]uint16{0xf3ea, 0xf3eb, 0xf3e9} {
		colour := c.palette[m.Read(addr)&15]
		if v.Palette[i+1] != colour {
			v.renderCheck(tick)
			v.Palette[i+1] = colour
		}
	}
	// Text firmware may reprogram the border through its SCREEN 0 ABI.
	v.setRegister(tick, 7, 0x0a)
	name, stride, _, ok := m.Screen9TextLayout()
	if !ok || int(c.pattern)+len(c.font) > screen9Bitmap {
		return
	}
	font := v.VRAM[c.pattern:][:len(c.font)]
	if !bytes.Equal(c.font[:], font) {
		copy(c.font[:], font)
		c.redraw = true
	}

	pages, pitch := 1, 6
	if c.width == 64 {
		pages, pitch = 2, 8
	}
	for row := range screen9Rows {
		chars := v.VRAM[name+row*stride:][:c.width]
		cached := c.cells[row][:c.width]
		if c.redraw || !bytes.Equal(chars, cached) {
			v.renderCheck(tick)
			copy(cached, chars)
			m.drawScreen9Row(row, cached, pages, pitch)
		}
	}
	c.redraw = false
}

func (m *Machine) drawScreen9Row(row int, chars []byte, pages, pitch int) {
	v, c := m.VDP, m.screen9
	var raster [2][8][screen9BytesPerLine]byte
	for page := range pages {
		for y := range 8 {
			for i := range raster[page][y] {
				raster[page][y][i] = 0x55 // four background pixels, palette index 1
			}
		}
	}
	x := (512 - len(chars)*pitch) / 2
	cursor, covered := -1, byte(0)
	if pages == 2 && row+1 == int(m.Read(0xf3dc)) && m.Read(0xfca9) == 1 {
		column := int(m.Read(0xf3dd)) - 1
		if column >= 0 && column < len(chars) && chars[column] == 0xff {
			cursor, covered = column, m.Read(0xfbcc)
		}
	}
	underCursor := func(column int) byte {
		if column == cursor {
			return covered
		}
		return chars[column]
	}
	for col := 0; col < len(chars); col++ {
		char := chars[col]
		if pages == 2 && col+1 < len(chars) && validJohab(underCursor(col), underCursor(col+1)) {
			glyph := m.screen9Hangul.glyph(underCursor(col), underCursor(col+1))
			for page := range 2 {
				for y := range 8 {
					bits := uint16(c.font['?'*8+y]) << 4
					if glyph != nil {
						bits = binary.BigEndian.Uint16(glyph[(2*y+page)*2:])
					}
					if (cursor == col || cursor == col+1) && (m.Read(0xfcaa) == 0 || y >= 6) {
						bits ^= 0xff00 >> (8 * (cursor - col))
					}
					drawScreen9Pixels(raster[page][y][:], x, 16, bits)
				}
			}
			x += 16
			col++
			continue
		}
		for page := range pages {
			for y := range 8 {
				drawScreen9Pixels(raster[page][y][:], x, pitch, uint16(c.font[int(char)*8+y])<<8)
			}
		}
		x += pitch
	}
	for page := range pages {
		for y := range 8 {
			base := screen9Bitmap + page*0x8000 + (row*8+y)*screen9BytesPerLine
			copy(v.VRAM[base:], raster[page][y][:])
		}
	}
}

func drawScreen9Pixels(line []byte, x, width int, bits uint16) {
	for bit := range width {
		if bits&(0x8000>>bit) != 0 {
			at := x + bit
			line[at/4] |= 2 << (6 - 2*(at%4)) // background index 1 -> foreground index 3
		}
	}
}

func (m *Machine) setScreen9Width(width byte) {
	if width == byte(m.screen9.width) {
		return
	}
	m.Write(0xf3ae, width)             // LINL40
	m.Write(0xf3b0, width)             // LINLEN
	m.Write(0xf3b2, width-width%14-14) // CLMLST
	m.Write(0xf3dc, 1)
	m.Write(0xf3dd, 1)
	m.Write(0xf661, 0)   // TTYPOS
	m.Write(0xfbcc, ' ') // character hidden by the BIOS cursor
	for row := range screen9Rows {
		m.Write(0xfbb2+uint16(row), byte(screen9Rows-row))
	}
	name := int(m.Read(0xf922)) | int(m.Read(0xf923))<<8
	if name+80*screen9Rows <= screen9Bitmap {
		m.VDP.renderCheck(m.MasterTicks())
		for i := range 80 * screen9Rows {
			m.VDP.VRAM[name+i] = ' '
		}
	}
	m.configureScreen9(int(width))
	m.refreshScreen9(m.MasterTicks())
}

func (m *Machine) installScreen9(roms ROMSet) {
	m.screen9Available = len(roms.XBIOS) >= PageSize
	m.screen9Hangul = newScreen9Hangul(roms.HangulDriver, roms.HangulFont)
	if !m.screen9Available || len(roms.BASIC) < PageSize {
		return
	}
	// The published SUB-ROM SCREEN vector leads to different offsets on
	// Yamaha, Panasonic MSX2+ and GT. Verify the instructions being replaced.
	sub := roms.XBIOS
	if !bytes.Equal(sub[0x159:0x15b], []byte{0xfb, 0xc3}) {
		return
	}
	entry := binary.LittleEndian.Uint16(sub[0x15b:])
	var check, resume uint16
	switch entry {
	case 0x1ee5: // Yamaha MSX2, JP NC (illegal function)
		check, resume = 0x1eec, 0x1f12
	case 0x1e8b: // Panasonic MSX2+, JP Z (reserved mode 9)
		check, resume = 0x1e97, 0x1efd
	case 0x1e89: // GT
		check, resume = 0x1e95, 0x1efb
	default:
		return
	}
	opcode := sub[check]
	if (opcode != 0xca && opcode != 0xd2) || !bytes.Equal(sub[check-2:check], []byte{0xfe, 9}) ||
		!bytes.Equal(sub[resume:resume+3], []byte{0x3a, 0xb0, 0xf3}) ||
		!bytes.Equal(roms.BASIC[0x11cc:0x11d0], []byte{0xcd, 0x84, 0xff, 0xa7}) {
		return
	}
	reject := binary.LittleEndian.Uint16(sub[check+1:])
	var pending bool
	const screenFetch, resumeFetch, widthFetch = 0x185, 0x186, 0x187
	m.Traps.RegisterFetch(screenFetch, func(m *Machine, call TrapCall) TrapDisposition {
		m.CPU.Cycles += 10 // JP cc
		m.CPU.PC = call.Address + 3
		if m.CPU.A == 9 {
			m.StopScreen9()
			m.Write(0xf3ae, 80) // initialize conventional SCREEN 0 first
			m.CPU.A = 0
			m.CPU.F |= z80.FlagC // Panasonic branches to the SCREEN 0..8 setup
			pending = true
			return TrapContinue
		}
		if opcode == 0xd2 && m.CPU.F&z80.FlagC == 0 || opcode == 0xca && m.CPU.F&z80.FlagZ != 0 {
			m.CPU.PC = reject
		} else {
			m.StopScreen9()
		}
		return TrapContinue
	})
	m.Traps.RegisterFetch(resumeFetch, func(m *Machine, call TrapCall) TrapDisposition {
		if pending {
			pending = false
			m.StartScreen9()
		}
		m.CPU.A = m.Read(0xf3b0)
		m.CPU.Cycles += 13 // LD A,(LINLEN)
		m.CPU.PC = call.Address + 3
		return TrapContinue
	})
	m.Traps.RegisterFetch(widthFetch, func(m *Machine, call TrapCall) TrapDisposition {
		if m.Screen9Active() && m.CPU.A >= 1 && m.CPU.A <= 80 {
			m.setScreen9Width(m.CPU.A)
			m.CPU.Cycles += 10
			return TrapReturn
		}
		// AND A before the native WIDTH handler checks for a zero argument.
		m.CPU.F = screen9AndFlags(m.CPU.A)
		m.CPU.Cycles += 4
		m.CPU.PC = call.Address + 1
		return TrapContinue
	})
	m.Memory.ArmROMTrap(ROMSub, check, screenFetch)
	m.Memory.ArmROMTrap(ROMSub, resume, resumeFetch)
	m.Memory.ArmROMTrap(ROMBASIC, 0x51cf&(PageSize-1), widthFetch)
}

func screen9AndFlags(a byte) byte {
	f := a&0xa8 | 0x10 // S, undocumented 5/3, H
	if a == 0 {
		f |= z80.FlagZ
	}
	a ^= a >> 4
	a ^= a >> 2
	a ^= a >> 1
	if a&1 == 0 {
		f |= 4
	}
	return f
}
