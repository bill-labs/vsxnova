package msx

import (
	"image"

	"go.one-one.info/framebuffer"
)

const (
	renderWidth       = 640
	renderHeight      = 480
	renderFieldWidth  = 512
	renderFieldHeight = renderHeight / 2
	renderTextWidth   = 480
)

const (
	lineDouble byte = 1 << iota
	lineInterlace
	lineBorder
	lineUpdateBorder
	lineText
	lineMixed
)

type displayLine struct {
	buffer            int
	border, borderOdd uint32
	flags             byte
	left              int
}

type vdpDisplay struct {
	composeScratch    [renderWidth * 4]byte
	composedBorders   [renderHeight]composedBorder
	lines             [renderHeight]displayLine
	fields            []uint32
	mixed             []byte
	duplicate         [renderHeight]spanMask
	presentParity     int
	pictures          [2]vdpFieldPicture
	pictureSerial     uint64
	presentedPictures [2]uint64
	surface           *framebuffer.Surface
	suspended         bool
}

type renderState struct {
	startLine, lines, screenLine, machineLine int
	charLine                                  int
	patternShift, colourAddend, colourOffset  uint32
	patternMask, colourMask                   uint32
	nameOffset, nameMask, blinkOffset         uint32
	foreground, background, backgroundOdd     uint32
	blinkForeground, blinkBackground          uint32
	pattern, name, colour                     uint32
	source, lead, ring                        uint32
	pageBit                                   uint32
	oddField                                  bool
	from, to                                  int
}

func newVDPDisplay() (*vdpDisplay, error) {
	surface, err := framebuffer.NewSurface(renderWidth, renderHeight, framebuffer.RGBA8888, image.Pt(4, 3))
	if err != nil {
		return nil, err
	}
	d := &vdpDisplay{
		fields:  make([]uint32, renderFieldWidth*renderHeight),
		mixed:   make([]byte, renderWidth*renderHeight*4),
		surface: surface,
	}
	top := (renderHeight - displayLinesLong*2) / 2
	for i := range d.lines {
		line := &d.lines[i]
		line.border, line.borderOdd = 0x00ffffff, 0x00ffffff
		line.buffer = (i/2 + (i&1)*renderFieldHeight) * renderFieldWidth
		if i < top || i >= top+displayLinesLong*2 {
			line.flags = lineBorder
		}
	}
	return d, nil
}

// AttachDisplay gives the VDP its optional pixel producer. Keeping allocation here
// lets headless machines use the port, timing and command engine without a framebuffer.
func (v *VDP) AttachDisplay() (*framebuffer.Surface, error) {
	if v.display == nil {
		d, err := newVDPDisplay()
		if err != nil {
			return nil, err
		}
		v.display = d
		for i := range d.lines {
			d.lines[i].left = v.lineLeft()
		}
		v.Repaint()
	}
	return v.display.surface, nil
}

func (v *VDP) Surface() *framebuffer.Surface {
	if v.display == nil {
		return nil
	}
	return v.display.surface
}

func (v *VDP) displayEnabled() bool {
	return v.display != nil && !v.display.suspended
}

// SetDisplayEnabled controls pixel production on an attached surface. Rebuild
// the standing picture on resume without replaying the guest's beam or IRQs.
func (v *VDP) SetDisplayEnabled(enabled bool) {
	d := v.display
	if d == nil || enabled == v.displayEnabled() {
		return
	}
	d.suspended = !enabled
	if !enabled {
		return
	}
	for i := range d.lines {
		d.lines[i].flags &^= lineMixed
	}
	// Sprite evaluation during this snapshot shares VRAM and the display,
	// while keeping its status flags and scratch planes private.
	snapshot := *v
	for range 2 {
		snapshot.sampleSprites(0, renderFieldHeight)
		snapshot.renderPixels(0, renderFieldHeight)
		snapshot.Status[2] ^= 2
		snapshot.l0Fixed = false
	}
	d.presentParity = v.Field() ^ 1
	v.Repaint()
}

func (v *VDP) rasterLine(field int, line int32) int32 {
	// The capture stays aligned with the beam when R#9 changes the display
	// height. The first active line may already be fixed for this field.
	return line - v.firstDisplayLineFor(field, false) + (renderFieldHeight-displayLinesShort)/2
}

func (v *VDP) displayTop() int32 {
	field := v.Field()
	return v.rasterLine(field, v.firstDisplayLine(field))
}

func (v *VDP) renderCheck(tick uint64) {
	if tick < v.fieldStart {
		return
	}
	line, cycle := v.lineAndCycle(tick)
	line = v.rasterLine(v.Field(), line)
	current := v.lastRenderedLine + 1
	if line > current {
		if v.rasterX != 0 {
			v.renderSpan(current, v.rasterX, renderWidth)
			current++
		}
		if current < line {
			v.renderScreen(current, line-current)
		}
		v.lastRenderedLine, v.rasterX = line-1, 0
	}
	x := int((cycle - v.currentHorizontalAdjust(tick) - 130) / 2)
	x = min(max(x, 0), renderWidth)
	if line == v.lastRenderedLine+1 && x > v.rasterX {
		v.renderSpan(line, v.rasterX, x)
		v.rasterX = x
	}
}

func (v *VDP) vramByte(address uint32) byte { return v.VRAM[v.vramAddress(address)] }

func (v *VDP) backdrop() (uint32, uint32) {
	var even uint32
	switch v.Mode {
	case ModeGraphic5:
		even = v.Palette[(v.Registers[7]>>2)&3]
	case ModeGraphic7:
		if v.Registers[25]&0x08 != 0 {
			even = v.Palette[v.Registers[7]&15]
		} else {
			even = DirectRGB(v.Registers[7])
		}
	default:
		even = v.Palette[v.Registers[7]&15]
	}
	if v.Mode == ModeGraphic5 {
		return even, v.Palette[v.Registers[7]&3]
	}
	return even, even
}

func (v *VDP) modeDoubled() bool {
	switch v.Mode {
	case ModeText2:
		return false
	case ModeGraphic5, ModeGraphic6:
		return v.Registers[25]&0x08 != 0
	default:
		return true
	}
}

func (v *VDP) scroll(r *renderState) {
	lo := uint32(v.Registers[27] & 7)
	lead := lo
	if v.Registers[25]&2 != 0 {
		lead = 8
	}
	// SP2 uses both pages only when R2 enables the page bit.
	if v.Registers[25]&1 != 0 && v.Registers[2]&0x20 != 0 {
		switch v.Mode {
		case ModeGraphic4, ModeGraphic5:
			r.pageBit = 0x8000
		case ModeGraphic6, ModeGraphic7:
			r.pageBit = 0x10000
		}
	}
	r.ring = 256
	mask := byte(0x1f)
	if r.pageBit != 0 {
		r.ring, mask = 512, 0x3f
	}
	hi := uint32(v.Registers[26]&mask) << 3
	if v.Mode == ModeText1 || v.Mode == ModeText2 {
		hi = 0
	}
	r.source = (hi + lead - lo) % r.ring
	r.lead = lead
}

func setDouble(line *displayLine, doubled bool) {
	if doubled {
		line.flags |= lineDouble
	} else {
		line.flags &^= lineDouble
	}
}

func (v *VDP) renderScreen(from, count int32) {
	// Status and sprite evaluation follow the beam even on a picture hit.
	v.sampleSprites(from, count)
	d := v.display
	first, end := max(from, 0), min(from+count, renderFieldHeight)
	if !v.displayEnabled() || first >= end {
		return
	}
	field := v.Field()
	picture := &d.pictures[field]
	full := first == 0 && end == renderFieldHeight
	var state vdpPictureState
	if full {
		state = v.pictureState()
		if picture.matches(state, v.VRAM[:]) {
			return
		}
	}
	picture.valid = false
	for row := first; row < end; row++ {
		d.lines[int(row)*2+field].flags &^= lineMixed
	}
	v.renderPixels(from, count)
	if full {
		d.storePicture(field, state, v.VRAM[:])
	}
}

// Picture production is optional; hardware sprite sampling above is not.
func (v *VDP) renderPixels(from, count int32) {
	v.renderPixelRange(from, count, 0, renderWidth)
}

func (v *VDP) renderPixelRange(from, count int32, x0, x1 int) {
	d := v.display
	firstRow, endRow := max(from, 0), min(from+count, renderFieldHeight)
	if d == nil || firstRow >= endRow {
		return
	}
	imageLines := v.imageLines()
	upper := v.displayTop()
	activeStart := min(max(upper, firstRow), endRow)
	activeEnd := min(max(upper+imageLines, firstRow), endRow)
	field := v.Field()
	bg, bgOdd := v.backdrop()
	doubled := v.modeDoubled()
	if v.Registers[1]&0x40 == 0 {
		activeStart, activeEnd = endRow, endRow
	}
	for row := firstRow; row < activeStart; row++ {
		markBorder(&d.lines[int(row)*2+field], bg, bgOdd, doubled)
	}
	for row := activeEnd; row < endRow; row++ {
		markBorder(&d.lines[int(row)*2+field], bg, bgOdd, doubled)
	}
	lines := activeEnd - activeStart
	if lines == 0 {
		return
	}
	for row := activeStart; row < activeEnd; row++ {
		line := &d.lines[int(row)*2+field]
		line.left = v.lineLeft()
		if line.border != bg || line.borderOdd != bgOdd {
			line.border, line.borderOdd = bg, bgOdd
			line.flags |= lineUpdateBorder
		}
		line.flags &^= lineBorder | lineText | lineInterlace
	}

	start := activeStart - upper
	r := renderState{
		startLine: int(start), lines: int(lines), screenLine: int(activeStart)*2 + field,
		machineLine: int(uint8(v.Registers[23] + byte(start))),
		nameMask:    0xffff, foreground: v.Palette[(v.Registers[7]>>4)&15],
		background: bg, backgroundOdd: bgOdd, oddField: field != 0,
		from: x0, to: x1,
	}
	v.scroll(&r)
	yjk := v.Registers[25]&0x08 != 0
	switch v.Mode {
	case ModeText1, ModeText2:
		v.renderText(&r, v.Mode == ModeText2)
	case ModeMulti, ModeGraphic1, ModeGraphic2, ModeGraphic3:
		v.renderPatterns(&r)
	case ModeGraphic4:
		if yjk {
			v.renderFlat(&r)
		} else {
			v.renderBitmap(&r, false, ModeGraphic4)
		}
	case ModeGraphic5:
		if yjk {
			v.renderFlat(&r)
		} else {
			v.renderBitmap(&r, false, ModeGraphic5)
		}
	case ModeGraphic6:
		if yjk {
			v.renderBitmap(&r, true, ModeBogus)
		} else {
			v.renderBitmap(&r, true, ModeGraphic6)
		}
	case ModeGraphic7:
		if yjk {
			v.renderBitmap(&r, true, ModeBogus)
		} else {
			v.renderBitmap(&r, true, ModeGraphic7)
		}
	default:
		v.renderFlat(&r)
	}
}

func markBorder(line *displayLine, bg, odd uint32, doubled bool) {
	if line.border != bg || line.borderOdd != odd || line.flags&lineBorder == 0 || (line.flags&lineDouble != 0) != doubled {
		line.border, line.borderOdd = bg, odd
		line.flags |= lineBorder | lineUpdateBorder
		setDouble(line, doubled)
	}
}

func (v *VDP) linePixels(r *renderState) []uint32 {
	base := v.display.lines[r.screenLine].buffer
	return v.display.fields[base : base+renderFieldWidth]
}

func (v *VDP) lineText(r *renderState, extended bool) {
	line := &v.display.lines[r.screenLine]
	pixels := v.linePixels(r)
	hs, lead, width := int(r.source), int(r.lead), 40
	if extended {
		setDouble(line, false)
		hs, lead, width = hs*2, lead*2, 80
	} else {
		setDouble(line, true)
	}
	line.flags |= lineText
	line.flags &^= lineInterlace
	out, end := v.pixelSpan(r, width*6, !extended)
	for out < lead && out < end {
		pixels[out], out = r.background, out+1
	}
	source := hs + max(out-lead, 0)
	charIndex, skip := (source/6)%width, source%6
	n := end - out
	for n > 0 {
		name := uint32(v.vramByte(r.name + ((r.nameOffset + uint32(charIndex)) & r.nameMask)))
		shape := v.vramByte(r.pattern + (name << 3) + uint32(r.charLine))
		fg, bg := r.foreground, r.background
		if extended && v.flags&blinkOn != 0 {
			attr := v.vramByte(r.colour + ((r.blinkOffset + uint32(charIndex>>3)) & r.colourMask))
			if attr&(0x80>>uint(charIndex&7)) != 0 {
				fg, bg = r.blinkForeground, r.blinkBackground
			}
		}
		colours := [2]uint32{bg, fg}
		if skip == 0 && n >= 6 {
			// A complete glyph row has six dots. Resolve them together instead
			// of testing clipping, skipping and foreground on every dot.
			dst := pixels[out : out+6]
			dst[0] = colours[shape>>7]
			dst[1] = colours[(shape>>6)&1]
			dst[2] = colours[(shape>>5)&1]
			dst[3] = colours[(shape>>4)&1]
			dst[4] = colours[(shape>>3)&1]
			dst[5] = colours[(shape>>2)&1]
			out, n = out+6, n-6
		} else {
			count := min(6-skip, n)
			for bit := skip; bit < skip+count; bit++ {
				pixels[out] = colours[(shape>>uint(7-bit))&1]
				out++
			}
			n -= count
			skip = 0
		}
		charIndex++
		if charIndex == width {
			charIndex = 0
		}
	}
}

func (v *VDP) advanceLine(r *renderState) {
	r.startLine++
	r.screenLine += 2
	r.machineLine = (r.machineLine + 1) & 0xff
	r.lines--
}

func (v *VDP) spritesForLine(r *renderState) []byte {
	line := &v.sprites.lines[r.startLine]
	if line.flags&spriteVisible == 0 {
		return nil
	}
	base := r.startLine * spriteStride
	return v.sprites.pixels[base : base+spriteStride]
}

func (v *VDP) renderText(r *renderState, extended bool) {
	r.pattern = uint32(v.Registers[4]&0x3f) << 11
	r.name = uint32(v.Registers[2]&0x7f) << 10
	columns, blinkStep := uint32(40), uint32(0)
	if extended {
		columns, blinkStep = 80, 10
		r.name = uint32(v.Registers[2]&0x7c) << 10
		r.colour = uint32(v.Registers[3]&0xf8)<<6 | uint32(v.Registers[10]&7)<<14
		r.nameMask = uint32(v.Registers[2]&3)<<10 | 0x3ff
		r.colourMask = uint32(v.Registers[3]&7)<<6 | 0x3f
		r.blinkForeground, r.blinkBackground = v.Palette[v.Registers[12]>>4], v.Palette[v.Registers[12]&15]
	}
	r.nameOffset = uint32(r.machineLine>>3) * columns
	r.blinkOffset = uint32(r.machineLine>>3) * blinkStep
	r.charLine = r.machineLine & 7
	for r.lines > 0 {
		if r.charLine == 8 {
			r.charLine = 0
			r.nameOffset += columns
			r.blinkOffset += blinkStep
		}
		v.lineText(r, extended)
		v.advanceLine(r)
		r.charLine++
		if r.machineLine == 0 {
			r.nameOffset, r.blinkOffset, r.charLine = 0, 0, 0
		}
	}
}

func colour(v *VDP, index byte, transparent byte, bg uint32) uint32 {
	if index != 0 || transparent != 0 {
		return v.Palette[index&15]
	}
	return bg
}

func (v *VDP) lineGBlock(r *renderState) {
	line := &v.display.lines[r.screenLine]
	setDouble(line, true)
	line.flags &^= lineText | lineInterlace
	pixels := v.linePixels(r)
	sprites := v.spritesForLine(r)
	out, end := v.pixelSpan(r, 256, true)
	for out < int(r.lead) && out < end {
		pixels[out], out = r.background, out+1
	}
	source := (r.source + uint32(max(out-int(r.lead), 0))) & 255
	charIndex, skip, spritePixel := int(source>>3), int(source&7), 32+out
	transparent := v.Registers[8] & 0x20
	for out < end {
		idx := uint32(v.vramByte(r.name + uint32(charIndex)))
		c := v.vramByte(r.colour + (((idx<<r.patternShift)>>3 + uint32(r.colourAddend<<3)) & r.colourMask) + r.colourOffset)
		fg, bg := colour(v, c>>4, transparent, r.background), colour(v, c&15, transparent, r.background)
		shape := v.vramByte(r.pattern + (((idx + r.colourAddend) & r.patternMask) << 3) + uint32(r.charLine))
		for bit := 0; bit < 8 && out < end; bit++ {
			if skip > 0 {
				skip--
				continue
			}
			sprite := byte(0)
			if sprites != nil {
				sprite = sprites[spritePixel]
				spritePixel++
			}
			if sprite != 0 && sprite != 0x80 {
				pixels[out] = colour(v, sprite&15, transparent, r.background)
			} else if shape&(0x80>>uint(bit)) != 0 {
				pixels[out] = fg
			} else {
				pixels[out] = bg
			}
			out++
		}
		charIndex++
		if charIndex == 32 {
			charIndex = 0
		}
	}
}

func (v *VDP) renderPatterns(r *renderState) {
	base := uint32(v.Registers[2]&0x7f) << 10
	r.pattern = uint32(v.Registers[4]&0x3f) << 11
	r.colour = uint32(v.Registers[3]&0xf8)<<6 | uint32(v.Registers[10]&7)<<14
	r.patternMask, r.colourMask = 0xffff, 0xffff
	banked := v.Mode == ModeGraphic2 || v.Mode == ModeGraphic3
	if banked {
		r.pattern = uint32(v.Registers[4]&0x3c) << 11
		r.colour = uint32(v.Registers[3]&0x80)<<6 | uint32(v.Registers[10]&7)<<14
		r.patternShift = 6
		r.colourMask = uint32(v.Registers[3]&0x7f)<<6 | 0x3f
		r.patternMask = uint32(v.Registers[4]&3)<<8 | 0xff
	}
	r.name = base + uint32(r.machineLine>>3)*32
	r.charLine = r.machineLine & 7
	for r.lines > 0 {
		if r.charLine == 8 {
			r.charLine = 0
			r.name += 32
		}
		if banked {
			r.colourAddend = uint32(r.machineLine>>6) << 8
			r.colourOffset = uint32(r.charLine)
		}
		if v.Mode == ModeMulti {
			v.lineMulticolor(r)
		} else {
			v.lineGBlock(r)
		}
		v.advanceLine(r)
		r.charLine++
		if r.machineLine == 0 {
			r.name, r.charLine = base, 0
		}
	}
}

func (v *VDP) lineMulticolor(r *renderState) {
	line := &v.display.lines[r.screenLine]
	setDouble(line, true)
	line.flags &^= lineText | lineInterlace
	pixels := v.linePixels(r)
	sprites := v.spritesForLine(r)
	out, end := v.pixelSpan(r, 256, true)
	for out < int(r.lead) && out < end {
		pixels[out], out = r.background, out+1
	}
	source := (r.source + uint32(max(out-int(r.lead), 0))) & 255
	charIndex, skip, spritePixel := int(source>>3), int(source&7), 32+out
	offset := uint32((r.machineLine>>3)&3) * 2
	if r.charLine >= 4 {
		offset++
	}
	transparent := v.Registers[8] & 0x20
	for out < end {
		name := uint32(v.vramByte(r.name + uint32(charIndex)))
		c := v.vramByte(r.pattern + (name << 3) + offset)
		pair := [2]uint32{colour(v, c>>4, transparent, r.background), colour(v, c&15, transparent, r.background)}
		for half := 0; half < 2; half++ {
			for dot := 0; dot < 4 && out < end; dot++ {
				if skip > 0 {
					skip--
					continue
				}
				sprite := byte(0)
				if sprites != nil {
					sprite = sprites[spritePixel]
					spritePixel++
				}
				if sprite != 0 && sprite != 0x80 {
					pixels[out] = colour(v, sprite&15, transparent, r.background)
				} else {
					pixels[out] = pair[half]
				}
				out++
			}
		}
		charIndex++
		if charIndex == 32 {
			charIndex = 0
		}
	}
}

func (v *VDP) renderBitmap(r *renderState, line256 bool, mode byte) {
	r2 := v.Registers[2]
	var base, shift uint32
	var odd bool
	if line256 {
		base, shift = uint32(r2&0x20)<<11, 8
		odd = base != 0
	} else {
		base, shift = uint32(r2&0x60)<<10, 7
		odd = r2&0x20 != 0
	}
	mask := uint32(r2&0x1f)<<3 | 7
	base &^= r.pageBit
	if odd {
		eo := v.Registers[9]&4 != 0 && v.Registers[1]&4 == 0 && !r.oddField
		if v.flags&blinkOn != 0 || eo {
			base -= 1 << (shift + 8)
		}
	}
	for r.lines > 0 {
		line := &v.display.lines[r.screenLine]
		if v.Registers[9]&8 != 0 {
			line.flags |= lineInterlace
		} else {
			line.flags &^= lineInterlace
		}
		r.name = (base + (uint32(r.machineLine)&mask)<<shift) & 0x1ffff
		switch mode {
		case ModeGraphic4:
			v.linePacked(r, false)
		case ModeGraphic5:
			v.linePacked(r, true)
		case ModeGraphic6:
			v.lineG6(r)
		case ModeGraphic7:
			v.lineG7(r)
		default:
			v.lineYJK(r)
		}
		v.advanceLine(r)
	}
}

type bitmapPacking struct {
	width, perByte, bits int
	byteShift, dotShift  uint
	mask                 byte
}

var bitmapPackings = [...]bitmapPacking{{256, 2, 4, 1, 0, 15}, {512, 4, 2, 2, 1, 3}}

// G4/G5 share byte-group walking; sprite colour interpretation remains explicit.
func (v *VDP) linePacked(r *renderState, graphic5 bool) {
	index := 0
	if graphic5 {
		index = 1
	}
	p := &bitmapPackings[index]
	line := &v.display.lines[r.screenLine]
	setDouble(line, !graphic5)
	line.flags &^= lineText
	pixels, sprites := v.linePixels(r), v.spritesForLine(r)
	out, end := v.pixelSpan(r, p.width, !graphic5)
	lead := int(r.lead) << p.dotShift
	for x := out; x < min(lead, end); x++ {
		c := r.background
		if graphic5 && x&1 != 0 {
			c = r.backgroundOdd
		}
		pixels[x] = c
	}
	out = min(max(out, lead), end)
	rawSource := ((r.source << p.dotShift) + uint32(max(out-lead, 0))) & ((r.ring << p.dotShift) - 1)
	source := rawSource & uint32(p.width-1)
	page := uint32(0)
	if rawSource&uint32(p.width) != 0 {
		page = r.pageBit
	}
	transparent := v.Registers[8] & 0x20
	for out < end {
		b := v.vramByte(r.name + page + source>>p.byteShift)
		offset := int(source & uint32(p.perByte-1))
		n := min(p.perByte-offset, end-out)
		shift := uint((p.perByte - 1 - offset) * p.bits)
		for i := 0; i < n; i++ {
			c := byte(b>>shift) & p.mask
			bg := r.background
			if graphic5 && out&1 != 0 {
				bg = r.backgroundOdd
			}
			sprite := byte(0)
			if sprites != nil {
				sprite = sprites[32+(out>>p.dotShift)]
			}
			if sprite != 0 && sprite != 0x80 {
				if graphic5 {
					if out&1 == 0 {
						c = (sprite >> 2) & 3
					} else {
						c = sprite & 3
					}
					pixels[out] = v.Palette[c]
				} else {
					pixels[out] = colour(v, sprite&15, transparent, bg)
				}
			} else {
				pixels[out] = colour(v, c, transparent, bg)
			}
			out++
			shift -= uint(p.bits)
		}
		source += uint32(n)
		if source == uint32(256)<<p.dotShift {
			source = 0
			page ^= r.pageBit
		}
	}
}

func (v *VDP) lineG6(r *renderState) {
	line := &v.display.lines[r.screenLine]
	setDouble(line, false)
	line.flags &^= lineText
	pixels, sprites := v.linePixels(r), v.spritesForLine(r)
	out, end := v.pixelSpan(r, 512, false)
	lead := int(r.lead) * 2
	for out < lead && out < end {
		pixels[out], out = r.background, out+1
	}
	source := (r.source + uint32(max(out-lead, 0)>>1)) & (r.ring - 1)
	offset := max(out-lead, 0) & 1
	transparent := v.Registers[8] & 0x20
	for out < end {
		page := uint32(0)
		if source&256 != 0 {
			page = r.pageBit
		}
		b := v.vramByte(r.name + page + (source & 255))
		n := min(2-offset, end-out)
		for i := 0; i < n; i++ {
			c := b & 15
			if offset+i == 0 {
				c = b >> 4
			}
			if sprites != nil {
				sprite := sprites[32+(out>>1)]
				if sprite != 0 && sprite != 0x80 {
					c = sprite & 15
				}
			}
			pixels[out] = colour(v, c, transparent, r.background)
			out++
		}
		offset = 0
		source = (source + 1) & (r.ring - 1)
	}
}

func (v *VDP) lineG7(r *renderState) {
	line := &v.display.lines[r.screenLine]
	setDouble(line, true)
	line.flags &^= lineText
	pixels := v.linePixels(r)
	sprites := v.spritesForLine(r)
	out, end := v.pixelSpan(r, 256, true)
	for out < int(r.lead) && out < end {
		pixels[out], out = r.background, out+1
	}
	spritePixel := 32 + out
	source := (r.source + uint32(max(out-int(r.lead), 0))) & (r.ring - 1)
	for out < end {
		page, x := uint32(0), source&0xff
		if source&0x100 != 0 {
			page = r.pageBit
		}
		sprite := byte(0)
		if sprites != nil {
			sprite = sprites[spritePixel]
			spritePixel++
		}
		if sprite != 0 {
			pixels[out] = graphic7SpriteColour(sprite)
		} else {
			pixels[out] = DirectRGB(v.vramByte(r.name + page + x))
		}
		out++
		source++
		if source == r.ring {
			source = 0
		}
	}
}

var level5 = [32]byte{0, 8, 16, 24, 32, 41, 49, 57, 65, 74, 82, 90, 98, 106, 115, 123, 131, 139, 148, 156, 164, 172, 180, 189, 197, 205, 213, 222, 230, 238, 246, 255}

var graphic7SpritePalette = [16][3]byte{
	{0, 0, 0}, {2, 0, 0}, {0, 3, 0}, {2, 3, 0},
	{0, 0, 3}, {2, 0, 3}, {0, 3, 3}, {2, 3, 3},
	{2, 7, 4}, {7, 0, 0}, {0, 7, 0}, {7, 7, 0},
	{0, 0, 7}, {7, 0, 7}, {0, 7, 7}, {7, 7, 7},
}

func graphic7SpriteColour(colour byte) uint32 {
	c := graphic7SpritePalette[colour&15]
	return RGB3(c[1], c[2], c[0])
}

func yjkComponents(y, j, k int) (red, green, blue int) {
	b := 5*y - 2*j - k + 2
	if b < 0 {
		b = -((-b) >> 2)
	} else {
		b >>= 2
	}
	return min(31, max(0, y+j)), min(31, max(0, y+k)), min(31, max(0, b))
}

func yjkRGB(y, j, k int) uint32 {
	r, g, b := yjkComponents(y, j, k)
	return uint32(level5[r])<<16 | uint32(level5[g])<<8 | uint32(level5[b])
}

func (v *VDP) lineYJK(r *renderState) {
	line := &v.display.lines[r.screenLine]
	setDouble(line, true)
	line.flags &^= lineText
	pixels := v.linePixels(r)
	sprites := v.spritesForLine(r)
	out, end := v.pixelSpan(r, 256, true)
	for out < int(r.lead) && out < end {
		pixels[out], out = r.background, out+1
	}
	spritePixel := 32 + out
	source := (r.source + uint32(max(out-int(r.lead), 0))) & (r.ring - 1)
	attr, transparent := v.Registers[25]&0x10 != 0, v.Registers[8]&0x20
	for out < end {
		page, x := uint32(0), source&0xff
		if source&0x100 != 0 {
			page = r.pageBit
		}
		group := x &^ 3
		var raw [4]byte
		for i := range raw {
			raw[i] = v.vramByte(r.name + page + group + uint32(i))
		}
		kk := int(raw[1]&7)<<3 | int(raw[0]&7)
		if kk > 31 {
			kk -= 64
		}
		jj := int(raw[3]&7)<<3 | int(raw[2]&7)
		if jj > 31 {
			jj -= 64
		}
		n := min(4-int(x&3), end-out)
		for i := 0; i < n; i++ {
			b := raw[(x&3)+uint32(i)]
			sprite := byte(0)
			if sprites != nil {
				sprite = sprites[spritePixel]
				spritePixel++
			}
			if sprite != 0 {
				pixels[out] = v.Palette[sprite&15]
			} else if attr && b&8 != 0 {
				pixels[out] = colour(v, (b>>4)&15, transparent, r.background)
			} else {
				pixels[out] = yjkRGB(int(b>>3), jj, kk)
			}
			out++
		}
		source += uint32(n)
		if source == r.ring {
			source = 0
		}
	}
}

func (v *VDP) renderFlat(r *renderState) {
	for r.lines > 0 {
		line := &v.display.lines[r.screenLine]
		setDouble(line, true)
		line.flags &^= lineInterlace
		count := 256
		if v.TextTimed {
			count = 240
			line.flags |= lineText
		} else {
			line.flags &^= lineText
		}
		pixels := v.linePixels(r)
		from, to := v.pixelSpan(r, count, true)
		for i := from; i < to; i++ {
			pixels[i] = v.Palette[15]
		}
		v.advanceLine(r)
	}
}

func (v *VDP) lineLeft() int {
	left := int((v.horizontalTable()[2] - 130) / 2)
	if v.Registers[25]&0x08 != 0 {
		left += 8
	}
	if left < 0 {
		return 0
	}
	if left > renderWidth {
		return renderWidth
	}
	return left
}

func (v *VDP) publish(parity int) (int, int) {
	d := v.display
	parity &= 1
	first, last := -1, -1
	for i := parity; i < renderHeight; i += 2 {
		line := &d.lines[i]
		top, rows := i, 1
		if line.flags&lineInterlace == 0 || line.flags&lineMixed != 0 {
			top = i &^ 1
			rows = 2
		}
		if v.composeLine(i, top, rows) {
			// Either field may own pixels on both rows of a pair.
			d.presentedPictures[parity^1] = 0
			if first < 0 || top < first {
				first = top
			}
			if end := top + rows - 1; end > last {
				last = end
			}
		}
	}
	d.presentParity = parity
	d.presentedPictures[parity] = 0
	if picture := &d.pictures[parity]; picture.valid {
		d.presentedPictures[parity] = picture.serial
	}
	return first, last
}

func (v *VDP) publishClosedField() {
	d := v.display
	if !v.displayEnabled() {
		return
	}
	field := v.Field() ^ 1
	if d.alreadyPresented(field) {
		d.presentParity = field
		d.presentedPictures[field] = d.pictures[field].serial
		return
	}
	first, last := v.publish(field)
	if first >= 0 {
		d.surface.Damage(image.Rect(0, first, renderWidth, last+1))
	}
}

// Repaint reconstructs the whole standing two-field picture on the attached surface.
func (v *VDP) Repaint() {
	if !v.displayEnabled() {
		return
	}
	clear(v.display.composedBorders[:])
	v.display.pictures[0].valid, v.display.pictures[1].valid = false, false
	clear(v.display.presentedPictures[:])
	parity := v.display.presentParity
	first0, last0 := v.publish(parity ^ 1)
	first1, last1 := v.publish(parity)
	first, last := first0, last0
	if first < 0 || first1 >= 0 && first1 < first {
		first = first1
	}
	if last1 > last {
		last = last1
	}
	if first >= 0 {
		v.display.surface.Damage(image.Rect(0, first, renderWidth, last+1))
	}
}
