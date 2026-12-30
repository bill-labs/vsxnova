package msx

const (
	gfxLMMC = 1 + iota
	gfxLMMV
	gfxLMCM
	gfxLMMM
	gfxCMMC
	gfxCMMK
	gfxCMMM
	gfxBMXL
	gfxBMLX
	gfxBMLL
	gfxLine
	gfxSearch
	gfxPoint
	gfxPSet
	gfxAdvance
)

type gfxCommand struct {
	due                        uint64
	fillStart, fillClock       uint64
	op, arg, logic, advance    byte
	pixels                     gfxPixels
	sx, sy, dx, dy, nx, ny     int
	major, minor               int
	xStep, yStep               int
	source, destination, count int
	at                         int
	partial                    byte
	partialReady               bool
	mask, fg, bg               uint16
}

func (c *gfxCommand) stream() bool {
	return c.op == gfxLMMC || c.op == gfxLMCM || c.op == gfxCMMC || c.op == gfxPoint
}

func (c *gfxCommand) deadline() uint64 {
	if c.op == 0 || c.stream() {
		return gfxNever
	}
	return c.due
}

func gfxCount(value, maximum int) int {
	if value == 0 {
		return maximum
	}
	return value
}

func (v *V9990) startCommand(tick uint64, value byte) {
	op := value >> 4
	if op == 0 {
		if v.command.op == 0 && v.mode() == gfxModeP1 {
			// An idle STOP on PowerGraph decrements the P1 row counter.
			ny := (v.word(42, 0xfff) - 1) & 0xfff
			v.reg[42], v.reg[43] = byte(ny), v.reg[43]&0xf0|byte(ny>>8)
		}
		v.command = gfxCommand{}
		return
	}
	pixels := v.pixels()
	zeroNX := 2048
	if op == gfxLMCM && pixels.mode == gfxModeP1 {
		// On PowerGraph, LMCM with NX=0 transfers 4096 dots per row in P1.
		zeroNX = 4096
	}
	c := gfxCommand{
		op: op, arg: v.reg[44], logic: v.reg[45], advance: value & 15,
		pixels: pixels,
		sx:     v.word(32, 0x7ff), sy: v.word(34, 0xfff),
		dx: v.word(36, 0x7ff), dy: v.word(38, 0xfff),
		nx: gfxCount(v.word(40, 0x7ff), zeroNX), ny: gfxCount(v.word(42, 0xfff), 4096),
		major: v.word(40, 0xfff), minor: v.word(42, 0xfff),
		source: v.linear(32), destination: v.linear(36),
		count: gfxCount(v.linear(40), gfxVRAMSize),
		xStep: 1, yStep: 1,
		mask: uint16(v.word(46, 0xffff)), fg: uint16(v.word(48, 0xffff)), bg: uint16(v.word(50, 0xffff)),
	}
	if c.arg&4 != 0 {
		c.xStep = -1
	}
	if c.arg&8 != 0 {
		c.yStep = -1
	}
	if c.op == gfxSearch && c.pixels.mode != gfxModeP1 {
		v.borderFound = false
	}
	c.due = tick + v.linePeriod/(64*gfxBeamUnit)
	if c.op == gfxLMMV {
		// Budget up to one 16-bit word per VDP clock without modeling
		// contention for VRAM slots. The clock runs at 3/8 or 1/4 of master.
		c.fillStart = tick
		c.fillClock = 3
		if v.system&1 != 0 {
			c.fillClock = 2
		}
		words := uint64((c.nx*c.ny*c.pixels.bits + 15) / 16)
		c.due = tick + (words*8+c.fillClock-1)/c.fillClock
	}
	v.command = c
}

func (v *V9990) advanceFill(tick uint64) {
	c := &v.command
	if c.op != gfxLMMV || tick <= c.fillStart {
		return
	}
	if v.rendering && v.mode() != gfxModeStandby {
		// Each row sees the VRAM writes that preceded it, even when the
		// scheduler advances across several scanlines in one call.
		_, height := v.fieldSize()
		for v.raster.row < height {
			start := v.activeLineStart(v.top + v.raster.row)
			if start > tick {
				break
			}
			if start > c.fillStart {
				v.drawFillThrough(start - 1)
			}
			v.drawRasterThrough(v.raster.row + 1)
		}
	}
	v.drawFillThrough(tick)
	if c.at == c.nx*c.ny {
		v.finishCommand()
	}
}

func (v *V9990) drawFillThrough(tick uint64) {
	c := &v.command
	end := c.nx * c.ny
	if tick < c.due {
		words := (tick - c.fillStart) * c.fillClock / 8
		end = int(words) * (16 / c.pixels.bits)
	}
	for c.at < end {
		v.drawTransfer(c, c.fg)
	}
}

func (v *V9990) finishCommand() {
	v.command.op = 0
	v.pending |= gfxCommandIRQ
}

func (c *gfxCommand) offset(at int) (int, int) {
	return at % c.nx * c.xStep, at / c.nx * c.yStep
}

func (c *gfxCommand) xAt(base, offset int) int {
	if c.pixels.mode == gfxModeP1 {
		// SX9 and DX9 select the chip for the whole command.
		return base&0x200 | (base+offset)&(c.pixels.width-1)
	}
	return base + offset
}

func gfxLogic(code byte, source, dest uint16) uint16 {
	switch code & 15 {
	case 12:
		return source
	case 10:
		return dest
	case 6:
		return source ^ dest
	case 8:
		return source & dest
	case 14:
		return source | dest
	}
	var result uint16
	for i, term := range [4]uint16{^source &^ dest, dest &^ source, source &^ dest, source & dest} {
		if code&(1<<i) != 0 {
			result |= term
		}
	}
	return result
}

func gfxMerge(code byte, mask, source, dest uint16) uint16 {
	if code&16 != 0 && source == 0 {
		return dest
	}
	return dest&^mask | gfxLogic(code, source, dest)&mask
}

func (v *V9990) putPixel(c *gfxCommand, x, y int, value uint16) {
	address, shift := c.pixels.address(x, y)
	if c.pixels.bits == 16 {
		original := uint16(v.vram[address]) | uint16(v.vram[address+1])<<8
		pixel := gfxMerge(c.logic, c.mask, value, original)
		v.storeVRAM(address, byte(pixel))
		v.storeVRAM(address+1, byte(pixel>>8))
		return
	}
	original := uint16(v.vram[address])
	field := c.pixels.pixelMask()
	mask := (c.mask >> (8*(address&1) + int(shift))) & field
	pixel := gfxMerge(c.logic, mask, value&field, original>>shift&field)
	v.storeVRAM(address, byte(original&^(field<<shift)|pixel<<shift))
}

func (v *V9990) drawTransfer(c *gfxCommand, source uint16) {
	x, y := c.offset(c.at)
	v.putPixel(c, c.xAt(c.dx, x), c.dy+y, source)
	c.at++
}

func (v *V9990) characterBit(c *gfxCommand, bit bool) {
	color := c.bg
	if bit {
		color = c.fg
	}
	v.drawTransfer(c, color)
}

// Linear command addresses alternate between VRAM0 and VRAM1 in every mode,
// matching the byte order of the backing store.
func (v *V9990) fromLinear(c *gfxCommand) uint16 {
	bits, pos := c.pixels.bits, c.at*c.pixels.bits
	address := (c.source + pos/8) & gfxVRAMMask
	value := uint16(v.vram[address])
	if bits == 16 {
		return value | uint16(v.vram[(address+1)&gfxVRAMMask])<<8
	}
	return value >> (8 - bits - pos%8) & c.pixels.pixelMask()
}

func (v *V9990) toLinear(c *gfxCommand, value uint16) {
	bits, pos := c.pixels.bits, c.at*c.pixels.bits
	address := (c.destination + pos/8) & gfxVRAMMask
	mask := (c.mask >> ((address & 1) * 8))
	if bits == 16 {
		old := uint16(v.vram[address]) | uint16(v.vram[(address+1)&gfxVRAMMask])<<8
		out := gfxMerge(c.logic, c.mask, value, old)
		v.storeVRAM(address, byte(out))
		v.storeVRAM((address+1)&gfxVRAMMask, byte(out>>8))
		return
	}
	shift := 8 - bits - pos%8
	pixelMask := c.pixels.pixelMask()
	old := uint16(v.vram[address])
	out := gfxMerge(c.logic, mask>>shift&pixelMask, value, old>>shift&pixelMask)
	v.storeVRAM(address, byte(old&^(pixelMask<<shift)|out<<shift))
}

func (v *V9990) executeCommand() {
	c := &v.command
	switch c.op {
	case gfxLMMM:
		for c.at < c.nx*c.ny {
			x, y := c.offset(c.at)
			v.drawTransfer(c, v.pixel(c.pixels, c.xAt(c.sx, x), c.sy+y))
		}
	case gfxCMMM:
		for c.at < c.nx*c.ny {
			value := v.vram[(c.source+c.at/8)&gfxVRAMMask]
			v.characterBit(c, value&(0x80>>(c.at&7)) != 0)
		}
	case gfxBMXL:
		for c.at < c.nx*c.ny {
			v.drawTransfer(c, v.fromLinear(c))
		}
	case gfxBMLX:
		for c.at < c.nx*c.ny {
			x, y := c.offset(c.at)
			v.toLinear(c, v.pixel(c.pixels, c.xAt(c.sx, x), c.sy+y))
			c.at++
		}
	case gfxBMLL:
		for i := 0; i < c.count; i++ {
			from := (c.source + i*c.xStep) & gfxVRAMMask
			to := (c.destination + i*c.xStep) & gfxVRAMMask
			value := gfxMerge(c.logic, c.mask>>((to&1)*8), uint16(v.vram[from]), uint16(v.vram[to]))
			v.storeVRAM(to, byte(value))
		}
	case gfxLine:
		v.drawLine(c)
	case gfxSearch:
		v.search(c)
	case gfxPSet:
		v.putPixel(c, c.dx, c.dy, c.fg)
		v.advancePoint(c)
	case gfxAdvance:
		v.advancePoint(c)
	}
	v.finishCommand()
}

func (v *V9990) drawLine(c *gfxCommand) {
	major, minor := c.major, c.minor
	x, y, count := 0, c.dy, major/2
	for i := 0; i <= major; i++ {
		v.putPixel(c, c.xAt(c.dx, x), y, c.fg)
		count += minor
		stepMinor := count >= major && major != 0
		if stepMinor {
			count -= major
		}
		if c.arg&1 == 0 {
			x += c.xStep
			if stepMinor {
				y += c.yStep
			}
		} else {
			y += c.yStep
			if stepMinor {
				x += c.xStep
			}
		}
	}
}

func (v *V9990) search(c *gfxCommand) {
	base := c.sx &^ (c.pixels.width - 1)
	x := c.sx - base
	for ; x >= 0 && x < c.pixels.width; x += c.xStep {
		match := v.pixel(c.pixels, c.xAt(base, x), c.sy) == (c.fg & c.pixels.pixelMask())
		if match != (c.arg&2 != 0) {
			v.borderFound = true
			v.fcWrites = 0
			break
		}
	}
	bx := base + x
	if x < 0 {
		bx = 0x7ff
	}
	v.reg[53], v.reg[54] = byte(bx), byte(bx>>8)&7
	if c.pixels.mode == gfxModeP1 {
		v.reg[32], v.reg[33] = v.reg[53], v.reg[54]
	}
}

func (v *V9990) advancePoint(c *gfxCommand) {
	x, y := c.dx, c.dy
	if c.advance&1 != 0 {
		x = c.xAt(x, 1-int(c.advance&2))
	}
	if c.advance&4 != 0 {
		y += 1 - int(c.advance&8)/4
	}
	v.reg[36], v.reg[37] = byte(x), byte(x>>8)&7
	v.reg[38], v.reg[39] = byte(y), byte(y>>8)&15
}

func (v *V9990) writeCommandData(value byte) {
	c := &v.command
	switch c.op {
	case gfxLMMC:
		bits := c.pixels.bits
		if bits == 16 {
			if !c.partialReady {
				c.partial, c.partialReady = value, true
				return
			}
			v.drawTransfer(c, uint16(c.partial)|uint16(value)<<8)
			c.partialReady = false
		} else {
			for shift := 8 - bits; shift >= 0 && c.at < c.nx*c.ny; shift -= bits {
				v.drawTransfer(c, uint16(value)>>shift&c.pixels.pixelMask())
			}
		}
	case gfxCMMC:
		for bit := byte(0x80); bit != 0 && c.at < c.nx*c.ny; bit >>= 1 {
			v.characterBit(c, value&bit != 0)
		}
	default:
		return
	}
	if c.at == c.nx*c.ny {
		v.finishCommand()
	}
}

func (v *V9990) readCommandData() byte {
	c := &v.command
	point := c.op == gfxPoint
	if c.op != gfxLMCM && !point {
		return 0xff
	}
	bits := c.pixels.bits
	dots := c.nx * c.ny
	if point {
		dots = 1
	}
	bitmapPoint := point && c.pixels.mode == gfxModeBitmap
	if bits == 16 && c.partialReady {
		c.partialReady = false
		c.at++
		if bitmapPoint {
			v.pointHigh = c.partial
		}
		if c.at == dots {
			v.finishCommand()
		}
		return c.partial
	}
	var result byte
	if bitmapPoint && bits < 8 {
		// Powergraph retains the unused low bits from the last 16-bit POINT.
		result = v.pointHigh & (0xff >> bits)
	} else if c.at+1 == dots && c.op == gfxLMCM && c.pixels.mode == gfxModeP1 {
		// If this byte has only one transferred dot, its low nibble retains
		// the other dot from the same VRAM byte.
		x, y := c.offset(c.at)
		sourceX := c.xAt(c.sx, x)
		result = byte(v.pixel(c.pixels, sourceX^1, c.sy+y))
	}
	for shift := max(0, 8-bits); shift >= 0 && c.at < dots; shift -= bits {
		x, y := c.offset(c.at)
		pixel := v.pixel(c.pixels, c.xAt(c.sx, x), c.sy+y)
		result |= byte(pixel) << shift
		if bits == 16 {
			c.partial = byte(pixel >> 8)
			c.partialReady = true
			return result
		}
		c.at++
	}
	if c.at == dots {
		if point && c.pixels.mode == gfxModeP1 {
			// A completed P1 POINT advances SY in the DIY direction.
			y := c.sy + c.yStep
			v.reg[34], v.reg[35] = byte(y), byte(y>>8)&15
		}
		v.finishCommand()
	}
	return result
}
