package msx

const (
	gfxP1Width          = 256
	gfxP2Width          = 512
	gfxPatternHeight    = 212
	gfxP1BankSize       = gfxVRAMSize / 2
	gfxPatternNames     = 0x7c000
	gfxP1NameA          = gfxPatternNames
	gfxP1NameB          = 0x7e000
	gfxP1Sprites        = 0x3fe00
	gfxP2Sprites        = 0x7be00
	gfxSpriteBehindTile = 0x40
)

// The shared backing store interleaves VRAM0 and VRAM1. In P1 the CPU
// addresses whole chips in order. In P2 only the upper table area is divided
// into consecutive chip windows. Pattern and sprite pixels are interleaved.
func gfxP1Address(address int) int {
	return (address&(gfxP1BankSize-1))*2 | (address>>18)&1
}

func gfxP2Address(address int) int {
	address &= gfxVRAMMask
	if address < 0x78000 {
		return address
	}
	return 0x78000 | (address&0x3fff)<<1 | (address>>14)&1
}

type gfxPatternScroll struct {
	y, start, mask int
}

func (s *gfxPatternScroll) restart(low byte) { s.y = s.start&^0xff | int(low) }

func (s *gfxPatternScroll) step() { s.y = s.start&^s.mask | (s.y+1)&s.mask }

func (v *V9990) patternByte(address int) byte { return v.vram[v.physical(address)] }

func (v *V9990) drawPatternRows(width, start, end int) {
	if start == 0 {
		roll := 0x1ff
		if v.reg[18]&0xc0 == 0x40 {
			roll = 0xff
		}
		a, b := v.word(17, 0x1ff), v.word(21, 0x1ff)
		v.patternScroll[0] = gfxPatternScroll{y: a, start: a, mask: roll}
		v.patternScroll[1] = gfxPatternScroll{y: b, start: b, mask: 0x1ff}
	}
	var palette [64]uint32
	for i := range palette {
		palette[i] = v.paletteRGB(i)
	}
	backdrop := v.reg[15] & 63
	for y := start; y < end; y++ {
		row := v.raster.pixels[y*width*4 : (y+1)*width*4]
		if v.output {
			var sprites [gfxP2Width]byte
			if v.reg[8]&0x40 == 0 {
				v.drawPatternSprites(y, sprites[:width])
			}
			if v.mode() == gfxModeP1 {
				v.drawP1Row(row, sprites[:width], &palette, backdrop, y)
			} else {
				v.drawP2Row(row, sprites[:width], &palette, backdrop)
			}
		} else {
			for x := 0; x < len(row); x += 4 {
				storeVDPRGBA(row[x:], palette[backdrop])
			}
		}
		v.patternScroll[0].step()
		v.patternScroll[1].step()
	}
}

func (v *V9990) drawP1Row(row, sprites []byte, palette *[64]uint32, backdrop byte, y int) {
	a := patternTileRow(gfxP1NameA, 0, gfxP1Width/2, v.patternScroll[0].y)
	b := patternTileRow(gfxP1NameB, gfxP1BankSize, gfxP1Width/2, v.patternScroll[1].y)
	xA := int(v.reg[20]&63)*8 + int(v.reg[19]&7)
	xB := int(v.reg[24]&63)*8 + int(v.reg[23]&7)
	colorA := (v.reg[13] & 3) << 4
	colorB := (v.reg[13] & 12) << 2
	priorityX := (((int(v.reg[27]&3) - 1) & 3) + 1) * 64
	priorityY := (((int(v.reg[27]>>2&3) - 1) & 3) + 1) * 64
	for x, sprite := range sprites {
		pa, pb := a.pixel(v, (x+xA)&511), b.pixel(v, (x+xB)&511)
		front, rear := pa, pb
		frontOffset, rearOffset := colorA, colorB
		if x >= priorityX || y >= priorityY {
			front, rear = rear, front
			frontOffset, rearOffset = rearOffset, frontOffset
		}
		color := backdrop
		switch {
		case sprite != 0 && (sprite&gfxSpriteBehindTile == 0 || front == 0):
			color = sprite & 63
		case front != 0:
			color = frontOffset | front
		case rear != 0:
			color = rearOffset | rear
		}
		storeVDPRGBA(row[x*4:], palette[color])
	}
}

func (v *V9990) drawP2Row(row, sprites []byte, palette *[64]uint32, backdrop byte) {
	// The 16 KiB name table is 128 tiles wide and 64 tiles high.
	a := patternTileRow(gfxPatternNames, 0, gfxP2Width/2, v.patternScroll[0].y)
	xA := int(v.reg[20]&127)*8 + int(v.reg[19]&7)
	offsets := [2]byte{(v.reg[13] & 3) << 4, (v.reg[13] & 12) << 2}
	for x, sprite := range sprites {
		sourceX := (x + xA) & 1023
		tile := a.pixel(v, sourceX)
		color := backdrop
		switch {
		case sprite != 0 && (sprite&gfxSpriteBehindTile == 0 || tile == 0):
			color = sprite & 63
		case tile != 0:
			// The palette offset follows the VRAM chip supplying the pair of dots.
			color = offsets[sourceX>>1&1] | tile
		}
		storeVDPRGBA(row[x*4:], palette[color])
	}
}

type gfxPatternTileRow struct {
	names, pixels, pitch int
}

func patternTileRow(names, bank, pitch, y int) gfxPatternTileRow {
	return gfxPatternTileRow{names + (y/8)*pitch, bank + (y&7)*pitch, pitch}
}

func (r gfxPatternTileRow) pixel(v *V9990, x int) byte {
	name := r.names + x/8*2
	// Four bytes per tile per raster row. P2 has twice as many patterns as P1.
	tile := int(v.patternByte(name)) | int(v.patternByte(name+1))<<8
	column := (tile * 4) & (r.pitch*256 - 1)
	address := r.pixels + (column&^(r.pitch-1))*8 + (column & (r.pitch - 1)) + (x&7)/2
	return gfxPatternNibble(v.patternByte(address), x)
}

func gfxPatternNibble(value byte, x int) byte { return value >> (4 * (1 - (x & 1))) & 15 }

func (v *V9990) drawPatternSprites(y int, pixels []byte) {
	pitch := len(pixels) / 2
	base := int(v.reg[25]&15) << 15
	attributes := gfxP2Sprites
	if v.mode() == gfxModeP1 {
		base = int(v.reg[25]&14) << 14
		attributes = gfxP1Sprites
	}
	remaining := 16
	for i := 0; i < 125 && remaining > 0; i++ {
		attr := attributes + i*4
		row := (y - int(v.patternByte(attr)) - 1) & 255
		if row >= 16 {
			continue
		}
		remaining--
		// PR0 hides the sprite after it has claimed a slot on this line.
		control := v.patternByte(attr + 3)
		if control&0x10 != 0 {
			continue
		}
		index := int(v.patternByte(attr+1)) * 8
		x := int(v.patternByte(attr+2)) | int(control&3)<<8
		color := (control & 0xc0) >> 2
		if control&0x20 != 0 {
			color |= gfxSpriteBehindTile
		}
		pattern := base + (index&^(pitch-1))*16 + row*pitch + (index & (pitch - 1))
		for col := 0; col < 16; col++ {
			px := (x + col) & 1023
			if px < len(pixels) && pixels[px] == 0 {
				if nibble := gfxPatternNibble(v.patternByte(pattern+col/2), col); nibble != 0 {
					pixels[px] = color | nibble
				}
			}
		}
	}
}
