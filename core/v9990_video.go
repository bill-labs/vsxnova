package msx

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"

	"go.one-one.info/framebuffer"
)

const maxGFXWidth = 1024

type gfxSurface struct {
	frame             framebuffer.FrameView
	refreshOtherField bool
}

type gfxRaster struct {
	pixels []byte
	row    int
}

func (v *V9990) AttachDisplay() {
	v.SetDisplayEnabled(true)
}

// SetDisplayEnabled controls host pixels independently of the chip's output
// and IRQ timing. On resume both interlaced rows come from current video RAM.
func (v *V9990) SetDisplayEnabled(enabled bool) {
	if v.rendering == enabled {
		return
	}
	v.rendering = enabled
	v.raster.row = 0
	v.surface.refreshOtherField = false
	if enabled {
		v.present()
		v.raster.row = 0
		if v.doubleHeight() {
			v.odd = !v.odd
			v.present()
			v.odd = !v.odd
			v.raster.row = 0
		}
		v.dirty = false
	}
}

func (v *V9990) Frame() framebuffer.FrameView {
	return v.surface.frame
}

func (v *V9990) Acknowledge(generation uint64) {
	if frame := &v.surface.frame; generation == frame.Generation {
		frame.Damage = image.Rectangle{}
	}
}

func (v *V9990) doubleHeight() bool {
	// The pattern modes only support the original vertical resolution.
	return v.interlaced && v.reg[7]&(gfxHighScan|gfxDoubleLines) == gfxDoubleLines && v.mode() == gfxModeBitmap
}

func (v *V9990) highScan() bool {
	return v.reg[6]&0xf0 == 0xa0 && v.reg[7]&gfxHighScan != 0 && v.system&1 == 0
}

func (v *V9990) fieldSize() (int, int) {
	switch v.mode() {
	case gfxModeP1:
		return gfxP1Width, gfxPatternHeight
	case gfxModeP2:
		return gfxP2Width, gfxPatternHeight
	}
	switch v.reg[6] >> 4 & 3 {
	case 1:
		if v.system&1 != 0 {
			return 384, 240
		}
		return 512, 212
	case 2:
		if v.highScan() {
			if v.reg[7]&gfx480Lines != 0 {
				return 640, 480
			}
			return 640, 400
		}
		if v.system&1 != 0 {
			return 768, 240
		}
		return maxGFXWidth, 212
	}
	return 256, 212
}

type gfxPixels struct {
	width, height, bits int
	mode                gfxMode
}

func (v *V9990) pixels() gfxPixels {
	mode := v.mode()
	switch mode {
	case gfxModeP1:
		return gfxPixels{width: gfxP1Width, height: 2048, bits: 4, mode: mode}
	case gfxModeP2:
		return gfxPixels{width: gfxP2Width, height: 2048, bits: 4, mode: mode}
	}
	bits := 2 << (v.reg[6] & 3)
	width := 256 << (v.reg[6] >> 2 & 3)
	return gfxPixels{width: width, height: gfxVRAMSize * 8 / (width * bits), bits: bits, mode: mode}
}

func (p gfxPixels) pixelMask() uint16 { return uint16((1 << p.bits) - 1) }

func (p gfxPixels) address(x, y int) (addr int, shift uint) {
	position := ((y&(p.height-1))*p.width + (x & (p.width - 1))) * p.bits
	if p.bits < 8 {
		shift = uint(8 - p.bits - (position & 7))
	}
	addr = position >> 3
	if p.mode == gfxModeP1 {
		addr |= (x & 0x200) << 9
	}
	return p.mode.physical(addr), shift
}

func (v *V9990) pixel(p gfxPixels, x, y int) uint16 {
	address, shift := p.address(x, y)
	if p.bits == 16 {
		return uint16(v.vram[address]) | uint16(v.vram[address+1])<<8
	}
	return uint16(v.vram[address]) >> shift & p.pixelMask()
}

func rgb555(red, green, blue uint32) uint32 {
	red, green, blue = red&31, green&31, blue&31
	return (red<<3|red>>2)<<16 | (green<<3|green>>2)<<8 | blue<<3 | blue>>2
}

func (v *V9990) paletteRGB(index int) uint32 {
	index = (index & 63) * 4
	return rgb555(uint32(v.palette[index]), uint32(v.palette[index+1]), uint32(v.palette[index+2]))
}

func (v *V9990) bitmapRGB(pixel uint16, bits int) uint32 {
	p := uint32(pixel)
	switch bits {
	case 16:
		return rgb555(p>>5, p>>10, p)
	case 8:
		if v.reg[13]>>6 == 1 {
			return rgb555(((p>>2)&7)*31/7, ((p>>5)&7)*31/7, (p&3)*31/3)
		}
		return v.paletteRGB(int(pixel))
	case 4:
		return v.paletteRGB(int(pixel) | int(v.reg[13]&0x0c)<<2)
	default:
		return v.paletteRGB(int(pixel) | int(v.reg[13]&0x0f)<<2)
	}
}

func (v *V9990) drawChromaRow(row []byte, pixels gfxPixels, x, y int) {
	control := v.reg[13]
	useYUV := control&0x40 != 0
	usePalette := control&0x20 != 0
	paletteBase := int(control&0x0c) << 2
	start := (y & (pixels.height - 1)) * pixels.width
	x &= pixels.width - 1
	for at := 0; at < len(row); {
		group := start + (x &^ 3)
		raw := v.vram[group : group+4]
		// K (V) and J (U) are signed six-bit values shared by four pixels.
		k := int(raw[1]&7)<<3 | int(raw[0]&7)
		j := int(raw[3]&7)<<3 | int(raw[2]&7)
		k, j = (k^32)-32, (j^32)-32
		first := x & 3
		count := min(4-first, (len(row)-at)/4)
		for _, pixel := range raw[first : first+count] {
			var rgb uint32
			if usePalette && pixel&8 != 0 {
				rgb = v.paletteRGB(paletteBase | int(pixel>>4))
			} else {
				red, green, blue := yjkComponents(int(pixel>>3), j, k)
				if useYUV {
					// Yamaha routes the YJK decoder's green and blue outputs in reverse.
					green, blue = blue, green
				}
				rgb = rgb555(uint32(red), uint32(green), uint32(blue))
			}
			storeVDPRGBA(row[at:], rgb)
			at += 4
		}
		x = (x + count) & (pixels.width - 1)
	}
}

func (v *V9990) fieldStride() (first, step int) {
	if v.doubleHeight() {
		if v.odd {
			return 1, 2
		}
		return 0, 2
	}
	return 0, 1
}

// Capture the current row and all earlier rows before a visual mutation.
func (v *V9990) syncRaster(tick uint64) {
	if v.rendering {
		elapsed := int64(v.beamElapsed(tick)) - v.horizontalAdjust
		row := int(elapsed/int64(v.linePeriod)) - v.top
		v.drawRasterThrough(row + 1)
	}
}

func (v *V9990) drawRasterThrough(end int) {
	f := &v.raster
	if end <= f.row {
		return
	}
	width, height := v.fieldSize()
	end = min(end, height)
	if end <= f.row {
		return
	}
	if f.row == 0 {
		size := width * height * 4
		if cap(f.pixels) < size {
			f.pixels = make([]byte, size)
		}
		f.pixels = f.pixels[:size]
	}
	if v.patternMode() {
		v.drawPatternRows(width, f.row, end)
	} else if v.output {
		v.drawBitmapRows(width, height, f.row, end)
	} else {
		fillGFXPixels(f.pixels[f.row*width*4:end*width*4], v.paletteRGB(int(v.reg[15])))
	}
	if v.adjustX != 0 && v.output {
		v.offsetRasterRows(width, f.row, end)
	}
	f.row = end
}

func (v *V9990) offsetRasterRows(width, start, end int) {
	dots := 1
	switch width {
	case 384, 512:
		dots = 2
	case 640, 768, 1024:
		dots = 4
	}
	stride := width * 4
	shift := v.adjustX * dots * 4
	first, last := max(shift, 0), stride+min(shift, 0)
	source := max(-shift, 0)
	backdrop := v.paletteRGB(int(v.reg[15]))
	for y := start; y < end; y++ {
		row := v.raster.pixels[y*stride : (y+1)*stride]
		copy(row[first:last], row[source:])
		fillGFXPixels(row[:first], backdrop)
		fillGFXPixels(row[last:], backdrop)
	}
}

func (v *V9990) present() {
	width, rows := v.fieldSize()
	first, step := v.fieldStride()
	height := rows * step
	stride := width * 4
	frame := &v.surface.frame
	var damage image.Rectangle
	if frame.Width != width || frame.Height != height {
		// FrameView borrows the storage until the next publication. Keep the
		// capacity of the largest mode used, including across mode changes.
		size := stride * height
		if cap(frame.Pixels) < size {
			frame.Pixels = make([]byte, size)
		}
		frame.Pixels = frame.Pixels[:size]
		frame.Width, frame.Height, frame.Stride = width, height, stride
		frame.Format = framebuffer.RGBA8888
		frame.DisplayAspect = image.Pt(4, 3)
		frame.Letterbox = color.RGBA{A: 0xff}
		frame.SourceID++
		damage = frame.Bounds()
		if step == 2 {
			fillGFXPixels(frame.Pixels, v.paletteRGB(int(v.reg[15])))
		}
	}
	v.drawRasterThrough(rows)
	var backdrop [maxGFXWidth * 4]byte
	if v.adjustY != 0 {
		fillGFXPixels(backdrop[:stride], v.paletteRGB(int(v.reg[15])))
	}
	for y := range rows {
		row := first + y*step
		dst := frame.Pixels[row*stride : (row+1)*stride]
		source := y - v.adjustY
		src := backdrop[:stride]
		if source >= 0 && source < rows {
			src = v.raster.pixels[source*stride : (source+1)*stride]
		}
		damage = updateGFXRow(dst, src, row, damage)
	}
	if !damage.Empty() {
		frame.Generation++
		frame.Damage = frame.Damage.Union(damage).Intersect(frame.Bounds())
	}
}

func updateGFXRow(dst, src []byte, row int, damage image.Rectangle) image.Rectangle {
	if bytes.Equal(dst, src) {
		return damage
	}
	width := len(src) / 4
	left, right := damage.Min.X, damage.Max.X
	if damage.Empty() {
		left, right = width, 0
	}
	// Once the rectangle includes a column, only pixels outside it can
	// widen the damage. Compare those ranges in bulk before locating an edge.
	if !bytes.Equal(dst[:left*4], src[:left*4]) {
		for x := 0; x < left; x++ {
			if binary.LittleEndian.Uint32(dst[x*4:]) != binary.LittleEndian.Uint32(src[x*4:]) {
				left = x
				break
			}
		}
	}
	if !bytes.Equal(dst[right*4:], src[right*4:]) {
		for x := width - 1; x >= right; x-- {
			if binary.LittleEndian.Uint32(dst[x*4:]) != binary.LittleEndian.Uint32(src[x*4:]) {
				right = x + 1
				break
			}
		}
	}
	copy(dst[left*4:right*4], src[left*4:right*4])
	return damage.Union(image.Rect(left, row, right, row+1))
}

func fillGFXPixels(rgba []byte, color uint32) {
	for at := 0; at < len(rgba); at += 4 {
		storeVDPRGBA(rgba[at:], color)
	}
}

func (v *V9990) drawBitmapRows(width, height, start, end int) {
	first, step := v.fieldStride()
	pixels := v.pixels()
	scrollX := int(v.reg[19]&7) | int(v.reg[20])<<3
	if pixels.bits == 16 && v.reg[6]&0x30 == 0x10 {
		scrollX &^= 1 // B2 and B3 scroll in pairs of 16-bit pixels.
	}
	scrollY := v.word(17, 0x1fff)
	roll := pixels.height
	switch v.reg[18] & 0xc0 {
	case 0x40:
		roll = min(256, roll)
	case 0x80:
		roll = min(512, roll)
	}
	baseY := scrollY &^ (roll - 1)
	chroma := pixels.bits == 8 && v.reg[13]&0x80 != 0
	for y := start; y < end; y++ {
		// Interlaced fields fetch alternating image rows relative to scroll Y.
		sourceY := baseY | (first+y*step+scrollY)&(roll-1)
		row := v.raster.pixels[y*width*4 : (y+1)*width*4]
		if chroma {
			v.drawChromaRow(row, pixels, scrollX, sourceY)
			continue
		}
		for x := 0; x < width; x++ {
			pixel := v.pixel(pixels, x+scrollX, sourceY)
			storeVDPRGBA(row[x*4:], v.bitmapRGB(pixel, pixels.bits))
		}
	}
	if v.reg[8]&0x40 == 0 {
		v.drawCursor(width, height, start, end, 1)
		v.drawCursor(width, height, start, end, 0)
	}
}

func (v *V9990) drawCursor(width, height, start, end, cursor int) {
	first, step := v.fieldStride()
	base := 0x7fe00 + cursor*8
	// Cursor attributes occupy the even VRAM byte of each word.
	control := v.vram[base+6]
	code := control >> 6
	invert := control&0x20 != 0
	if control&0x10 != 0 || code == 0 && !invert {
		return
	}
	x := int(v.vram[base+4]) | int(control&3)<<8
	y := (int(v.vram[base]) | int(v.vram[base+2]&1)<<8) + 1
	if v.interlaced {
		y++
	}
	// B2/B4 overscan exposes the 14 upper border lines before the
	// cursor coordinate origin. An interlaced double-height frame
	// contains two rows for each border line.
	if height == 240 {
		y += 14 * step
	}
	color := v.paletteRGB(int(v.reg[28]&0xf)<<2 | int(code))
	pattern := 0x7ff00 + cursor*128
	for row := 0; row < 32; row++ {
		py := (y + row) & 511
		fieldRow := py / step
		if fieldRow < start || fieldRow >= end || py%step != first {
			continue
		}
		for col := 0; col < 32; col++ {
			px := (x + col) & 1023
			if px >= width || v.vram[pattern+row*4+col/8]&(0x80>>(col&7)) == 0 {
				continue
			}
			dst := v.raster.pixels[(fieldRow*width+px)*4:]
			if invert {
				dst[0] ^= 0xff
				dst[1] ^= 0xff
				dst[2] ^= 0xff
			} else {
				storeVDPRGBA(dst, color)
			}
		}
	}
}
