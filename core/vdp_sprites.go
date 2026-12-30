package msx

import (
	"bytes"

	sn "go.one-one.info/sn-go"
)

const (
	spriteStride = 320 // 256 visible dots with 32-dot padding on each side.
	spriteRows   = displayLinesLong
)

const (
	spriteUsed byte = 1 << iota
	spriteVisible
	spriteScanned
)

type spriteRow struct {
	count, flags byte
}

// The VDP owns sprite evaluation even without an optional RGBA producer.
// Keep the existing sprite-major range algorithm and reusable per-row planes.
type vdpSprites struct {
	lines     [spriteRows]spriteRow
	pixels    [spriteStride * spriteRows]byte
	collision [spriteStride * spriteRows]byte
	selection spriteSelection
}

type spriteSelectionKey struct {
	line, size, stride int
	marker, scroll     byte
}

type spriteSelection struct {
	key        spriteSelectionKey
	attributes [32 * 4]byte
	active     uint32
	seen       byte
}

func spriteTop(rawY, scroll byte, size int) int {
	y := int(rawY + 1 - scroll)
	// Keep the pattern row offset when the sprite wraps into the top of the display.
	if y+size > 256 {
		y -= 256
	}
	return y
}

// With full VRAM wiring, all 32 Y coordinates are in one physical block.
// In planar modes the attributes are split into banks, but Y is always even.
// Compare the bytes themselves because direct VRAM writes also reach this path.
func (v *VDP) selectSprites(attribute uint32, line, size int, marker byte) (uint32, byte) {
	stride := int(v.addrLow[4])
	key := spriteSelectionKey{line, size, stride, marker, v.Registers[23]}
	base, length := int(v.vramAddress(attribute)), 32*stride
	attributes := v.VRAM[base : base+length]
	cache := &v.sprites.selection
	if cache.key == key && bytes.Equal(cache.attributes[:length], attributes) {
		return cache.active, cache.seen
	}
	var active uint32
	seen := byte(31)
	for sprite, offset := byte(0), 0; offset < length; sprite, offset = sprite+1, offset+stride {
		rawY := attributes[offset]
		if rawY == marker {
			seen = sprite
			break
		}
		y := spriteTop(rawY, key.scroll, size)
		if y <= line && line < y+size {
			active |= uint32(1) << sprite
		}
	}
	cache.key, cache.active, cache.seen = key, active, seen
	copy(cache.attributes[:length], attributes)
	return active, seen
}

func (v *VDP) spritesEnabled() bool {
	return v.Registers[1]&0x40 != 0 && v.Registers[8]&2 == 0 &&
		v.Mode >= ModeMulti && v.Mode <= ModeGraphic7
}

func (v *VDP) sampleSprites(from, count int32) {
	if count <= 0 {
		return
	}
	upper := v.displayTop()
	start := max(from-upper, 0)
	end := min(from+count-upper, v.imageLines())
	if start >= end {
		return
	}
	clear(v.sprites.lines[start:end])
	if !v.spritesEnabled() {
		return
	}
	switch {
	case v.Mode >= ModeMulti && v.Mode <= ModeGraphic2:
		v.evaluateSprites(int(start), int(end-1), false)
	case v.Mode >= ModeGraphic3 && v.Mode <= ModeGraphic7:
		v.evaluateSprites(int(start), int(end-1), true)
	}
}

type spriteSpan struct {
	pixelFrom, pixelTo         int
	collisionFrom, collisionTo int
	scan                       bool
}

func (v *VDP) sampleSpriteSpan(row int32, from, to int) {
	y := int(row - v.displayTop())
	if y < 0 || y >= int(v.imageLines()) || from >= to {
		return
	}
	line := &v.sprites.lines[y]
	if from == 0 {
		*line = spriteRow{}
	}
	if !v.spritesEnabled() {
		line.flags &^= spriteVisible
		return
	}
	left := v.lineLeft()
	lo, hi := min(max((from-left)>>1, 0), 256), min(max((to-left+1)>>1, 0), 256)
	if lo >= hi {
		return
	}
	scan := line.flags&spriteScanned == 0
	*line = spriteRow{flags: spriteScanned}
	span := spriteSpan{pixelFrom: lo, pixelTo: hi,
		collisionFrom: min(max((from-left+1)>>1, 0), 256),
		collisionTo:   hi, scan: scan}
	v.evaluateSpriteSpan(y, y, v.Mode >= ModeGraphic3, span)
}

func (v *VDP) spriteCollision(line, x int) {
	if v.Status[0]&0x20 != 0 {
		return
	}
	v.Status[0] |= 0x20
	x += 12
	line += 7
	v.Status[3], v.Status[4] = byte(x), byte(x>>8)
	v.Status[5], v.Status[6] = byte(line), byte(line>>8)
}

func (v *VDP) evaluateSprites(start, end int, extended bool) {
	v.evaluateSpriteSpan(start, end, extended, spriteSpan{-32, 288, 0, 256, true})
}

func (v *VDP) evaluateSpriteSpan(start, end int, extended bool, span spriteSpan) {
	paint := v.displayEnabled()
	size := 8
	marker, maximum := byte(208), byte(4)
	if extended {
		marker, maximum = 216, 8
	}
	patternBase := uint32(v.Registers[6]&0x3f) << 11
	attributeLow := v.Registers[5]
	if extended {
		attributeLow &^= 3
	}
	attribute := uint32(v.Registers[11]&3)<<15 | uint32(attributeLow)<<7
	sixteen := v.Registers[1]&2 != 0
	if sixteen {
		size <<= 1
	}
	magnified := v.Registers[1]&1 != 0
	if magnified {
		size <<= 1
	}
	var colourTable, colourMask uint32
	if extended {
		colourMask = uint32(v.Registers[5]&3)<<3 | 7
		colourTable = attribute &^ 512
	}
	transparent := v.Registers[8] & 0x20
	candidates := ^uint32(0)
	nseen := byte(31)
	// Reduced VRAM wiring does not give the selector a contiguous block.
	if start == end && v.addrLow[0] == 0 {
		candidates, nseen = v.selectSprites(attribute, start, size, marker)
	}

	for candidates != 0 {
		sprite := byte(sn.TrailingZeros32(candidates))
		candidates &= candidates - 1
		entry := attribute + uint32(sprite)*4
		rawY := v.vramByte(entry)
		if rawY == marker {
			nseen = sprite
			break
		}
		y := spriteTop(rawY, v.Registers[23], size)
		last := y + size - 1
		if y > end || last < start {
			continue
		}
		firstLine, lastLine := y, last
		if firstLine < start {
			firstLine = start
		}
		if lastLine > end {
			lastLine = end
		}
		patternNumber := v.vramByte(entry + 2)
		if sixteen {
			patternNumber &^= 3
		}
		pattern := patternBase + uint32(patternNumber)<<3
		x := int(v.vramByte(entry + 1))
		if extended || v.vramByte(entry+3)&0x80 == 0 {
			x += 32
		}
		var colourAddress uint32
		var spriteColour, rawColour byte
		if extended {
			colourAddress = colourTable + (uint32(sprite)&colourMask)<<4
		} else {
			rawColour = v.vramByte(entry+3) & 15
			spriteColour = rawColour
			if spriteColour == 0 {
				spriteColour = 0x80
			}
		}

		for machineLine := firstLine; machineLine <= lastLine; machineLine++ {
			offset := uint32(machineLine - y)
			if magnified {
				offset >>= 1
			}
			colourAttribute := byte(0)
			if extended {
				colourAttribute = v.vramByte(colourAddress + offset)
			}
			line := &v.sprites.lines[machineLine]
			base := machineLine * spriteStride
			plane := v.sprites.pixels[base : base+spriteStride]
			collisions := v.sprites.collision[base : base+spriteStride]
			if line.flags&spriteUsed == 0 {
				// Only this range can be read by the current decoder/evaluator.
				// Whole-field sampling requests the complete padded row.
				lo, hi := 32+span.pixelFrom, 32+span.pixelTo
				if paint {
					clear(plane[lo:hi])
				}
				clear(collisions[lo:hi])
				line.flags |= spriteUsed
				line.count = 0
			}
			line.count++
			if line.count > maximum {
				if span.scan && v.Status[0]&0x40 == 0 {
					v.Status[0] = v.Status[0]&0xa0 | 0x40 | sprite
				}
				continue
			}
			position := x
			if extended && colourAttribute&0x80 != 0 {
				position -= 32
			}
			first, last := max(position, 32+span.pixelFrom), min(position+size, 32+span.pixelTo)
			if first >= last {
				continue
			}
			if extended {
				rawColour = colourAttribute & 15
				spriteColour = rawColour
				if spriteColour == 0 {
					spriteColour = 0x80
				}
			}
			eligible := (rawColour != 0 || transparent != 0) && (!extended || colourAttribute&0x60 == 0)
			if !paint && !eligible {
				continue
			}
			var bits uint32
			if sixteen {
				bits = uint32(v.vramByte(pattern+offset))<<8 | uint32(v.vramByte(pattern+offset+16))
			} else {
				bits = uint32(v.vramByte(pattern + offset))
			}
			if magnified {
				bits = expandSpriteBits(bits)
			}
			mask := uint32(1) << uint(size-1-(first-position))
			for position = first; position < last; position++ {
				if bits&mask != 0 {
					if paint {
						if plane[position] == 0 {
							plane[position] = spriteColour
							line.flags |= spriteVisible
						} else if extended && colourAttribute&0x40 != 0 {
							plane[position] |= spriteColour
						}
					}
					if eligible && position >= 32+span.collisionFrom && position < 32+span.collisionTo {
						if collisions[position] != 0 {
							v.spriteCollision(machineLine, position-32)
						}
						collisions[position] = 1
					}
				}
				mask >>= 1
			}
		}
	}
	if span.scan && v.Status[0]&0x40 == 0 {
		v.Status[0] = v.Status[0]&0xe0 | nseen
	}
}

// Spread the sixteen source bits into even positions, then duplicate each bit.
// This also handles eight-bit patterns without a size-dependent loop or table.
func expandSpriteBits(bits uint32) uint32 {
	bits &= 0xffff
	bits = (bits | bits<<8) & 0x00ff00ff
	bits = (bits | bits<<4) & 0x0f0f0f0f
	bits = (bits | bits<<2) & 0x33333333
	bits = (bits | bits<<1) & 0x55555555
	return bits | bits<<1
}
