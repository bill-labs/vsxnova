package msx

import (
	"bytes"

	sn "go.one-one.info/sn-go"
)

// Each set bit marks a pixel to copy to the other field.
type spanMask [renderWidth / 64]uint64

func (m *spanMask) setRange(from, to int, duplicate bool) {
	first, last := from/64, (to-1)/64
	leading := ^uint64(0) << (from % 64)
	trailing := ^uint64(0) >> (63 - (to-1)%64)
	fill := uint64(0)
	if duplicate {
		fill = ^uint64(0)
	}
	if first == last {
		mask := leading & trailing
		m[first] = m[first]&^mask | fill&mask
		return
	}
	m[first] = m[first]&^leading | fill&leading
	for word := first + 1; word < last; word++ {
		m[word] = fill
	}
	m[last] = m[last]&^trailing | fill&trailing
}

func (m *spanMask) nextBit(from int, set bool) int {
	invert := uint64(0)
	if !set {
		invert = ^uint64(0)
	}
	for from < renderWidth {
		word := from / 64
		mask := (m[word] ^ invert) & (^uint64(0) << (from % 64))
		if mask != 0 {
			return word*64 + sn.TrailingZeros64(mask)
		}
		from = (word + 1) * 64
	}
	return renderWidth
}

// Native decoder bounds include a partially consumed doubled dot. Only the
// requested output columns are committed, so earlier columns remain immutable.
func (v *VDP) pixelSpan(r *renderState, width int, doubled bool) (int, int) {
	left := v.display.lines[r.screenLine].left
	shift, rounding := 0, 0
	if doubled {
		shift, rounding = 1, 1
	}
	lo := min(max((r.from-left)>>shift, 0), width)
	hi := min(max((r.to-left+rounding)>>shift, 0), width)
	return lo, hi
}

func (v *VDP) renderSpan(row int32, from, to int) {
	v.sampleSpriteSpan(row, from, to)
	d := v.display
	if !v.displayEnabled() || row < 0 || row >= renderFieldHeight || from >= to {
		return
	}
	field := v.Field()
	d.pictures[field].valid = false
	source := int(row)*2 + field
	line := &d.lines[source]
	stride := renderWidth * 4
	pixels := d.mixed[source*stride : (source+1)*stride]
	if from == 0 || line.flags&lineMixed == 0 {
		copy(pixels, d.surface.Pixels()[source*d.surface.Stride():source*d.surface.Stride()+stride])
		clear(d.duplicate[source][:])
	}
	v.renderPixelRange(row, 1, from, to)
	v.buildRGBASpan(line, pixels, from, to)
	d.duplicate[source].setRange(from, to, line.flags&lineInterlace == 0)
	line.flags |= lineMixed
}

func (v *VDP) composeMixed(source, target, rows int) bool {
	d := v.display
	stride := renderWidth * 4
	pixels := d.mixed[source*stride : (source+1)*stride]
	changed := false
	for row := target; row < target+rows; row++ {
		dst := d.surface.Pixels()[row*d.surface.Stride() : row*d.surface.Stride()+stride]
		if row&1 == source&1 {
			if !bytes.Equal(dst, pixels) {
				copy(dst, pixels)
				changed = true
			}
		} else {
			mask := &d.duplicate[source]
			for start := mask.nextBit(0, true); start < renderWidth; {
				end := mask.nextBit(start+1, false)
				if !bytes.Equal(dst[start*4:end*4], pixels[start*4:end*4]) {
					copy(dst[start*4:end*4], pixels[start*4:end*4])
					changed = true
				}
				start = mask.nextBit(end, true)
			}
		}
		d.composedBorders[row].valid = false
	}
	return changed
}
