package msx

import "bytes"

// Only complete border rows have a reusable metadata-only description. Active
// rows are always compared, including the other half of a progressive pair.
type composedBorder struct {
	even, odd uint32
	shift     uint8
	valid     bool
}

func storeVDPRGBA(dst []byte, rgb uint32) {
	_ = dst[3]
	dst[0], dst[1], dst[2], dst[3] = byte(rgb>>16), byte(rgb>>8), byte(rgb), 0xff
}

func fillVDPBorder(row []byte, from, to int, key composedBorder) {
	if from >= to {
		return
	}
	dst := row[from*4 : to*4]
	colours := [2]uint32{key.even, key.odd}
	// Border patterns repeat within four output columns at either density.
	// Seed one period at its absolute phase, then expand only this span.
	seed := min(to-from, 4) * 4
	for i := 0; i < seed/4; i++ {
		storeVDPRGBA(dst[i*4:], colours[((from+i)>>key.shift)&1])
	}
	for n := seed; n < len(dst); {
		n += copy(dst[n:], dst[:n])
	}
}

func (v *VDP) composeLine(source, target, rows int) bool {
	d := v.display
	line := &d.lines[source]
	if line.flags&lineMixed != 0 {
		return v.composeMixed(source, target, rows)
	}
	shift := uint8(0)
	if line.flags&lineDouble != 0 {
		shift = 1
	}
	key := composedBorder{even: line.border, odd: line.borderOdd, shift: shift, valid: true}
	border := line.flags&lineBorder != 0
	if border {
		ready := true
		for row := 0; row < rows; row++ {
			ready = ready && d.composedBorders[target+row] == key
		}
		if ready {
			line.flags &^= lineUpdateBorder
			return false
		}
	}
	scratch := d.composeScratch[:]
	v.buildRGBASpan(line, scratch, 0, renderWidth)
	if !border {
		key.valid = false
	}
	changed := false
	pixels, stride := d.surface.Pixels(), d.surface.Stride()
	for row := 0; row < rows; row++ {
		dst := pixels[(target+row)*stride : (target+row)*stride+renderWidth*4]
		// The second row can be stale after interlace even when the first
		// already matches. Compare and repair each destination independently.
		if !bytes.Equal(dst, scratch) {
			copy(dst, scratch)
			changed = true
		}
		d.composedBorders[target+row] = key
	}
	line.flags &^= lineUpdateBorder
	return changed
}

// Resolve only the requested standing-picture columns from the current mode.
func (v *VDP) buildRGBASpan(line *displayLine, dst []byte, from, to int) {
	shift := uint8(0)
	if line.flags&lineDouble != 0 {
		shift = 1
	}
	key := composedBorder{even: line.border, odd: line.borderOdd, shift: shift, valid: true}
	if line.flags&lineBorder != 0 {
		fillVDPBorder(dst, from, to, key)
		return
	}
	width := renderFieldWidth
	if line.flags&lineText != 0 {
		width = renderTextWidth
	}
	left := line.left
	width = min(width, renderWidth-left)
	fillVDPBorder(dst, from, min(to, left), key)
	fillVDPBorder(dst, max(from, left+width), to, key)
	x, end := max(from, left), min(to, left+width)
	pixels := v.display.fields[line.buffer:]
	if shift == 0 {
		if x >= end {
			return
		}
		source := pixels[x-left : end-left]
		out := dst[x*4 : end*4]
		for _, rgb := range source {
			storeVDPRGBA(out, rgb)
			out = out[4:]
		}
		return
	}
	if x < end && (x-left)&1 != 0 {
		storeVDPRGBA(dst[x*4:], pixels[(x-left)>>1])
		x++
	}
	pairs := (end - x) / 2
	if pairs > 0 {
		first := (x - left) / 2
		out := dst[x*4 : (x+pairs*2)*4]
		for _, rgb := range pixels[first : first+pairs] {
			_ = out[7]
			r, g, b := byte(rgb>>16), byte(rgb>>8), byte(rgb)
			out[0], out[1], out[2], out[3] = r, g, b, 0xff
			out[4], out[5], out[6], out[7] = r, g, b, 0xff
			out = out[8:]
		}
		x += pairs * 2
	}
	if x < end {
		storeVDPRGBA(dst[x*4:], pixels[(x-left)>>1])
	}
}
