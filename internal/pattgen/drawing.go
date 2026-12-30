// SPDX-License-Identifier: GPL-2.0-or-later

package pattgen

import "image"

const colorMask = 0xffffff

func rgb(r, g, b int) uint32 { return uint32(byte(r)) | uint32(byte(g))<<8 | uint32(byte(b))<<16 }

func blend(color, previous, weight, previousWeight, rounding, divisor uint32) uint32 {
	r := ((color&255)*weight + (previous&255)*previousWeight + rounding) / divisor
	g := ((color>>8&255)*weight + (previous>>8&255)*previousWeight + rounding) / divisor
	b := ((color>>16&255)*weight + (previous>>16&255)*previousWeight + rounding) / divisor
	return r | g<<8 | b<<16
}

func (g *Generator) column(x, start, end int, layer, color, newLayer uint32) {
	if x < g.clip.Min.X || x >= g.clip.Max.X {
		return
	}
	for y := max(start, g.clip.Min.Y); y < min(end, g.clip.Max.Y); y++ {
		offset := y*g.bounds.Dx() + x
		p := g.pixels[offset]
		if layer != 0 && p>>28 != layer {
			continue
		}
		c := color
		if w := p >> 24 & 15; w != 0 {
			c = blend(color, p, 15-w, w, 0, 16)
		}
		g.pixels[offset] = c | newLayer<<28
	}
}

func (g *Generator) fill(box image.Rectangle, layer, color, newLayer uint32) {
	box = g.scaleRect(box).Intersect(g.clip)
	for x := box.Min.X; x < box.Max.X; x++ {
		g.column(x, box.Min.Y, box.Max.Y, layer, color, newLayer)
	}
}

func (g *Generator) markRectangle(box image.Rectangle, layer uint32) {
	box = g.scaleRect(box).Intersect(g.clip)
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			offset := y*g.bounds.Dx() + x
			g.pixels[offset] = g.pixels[offset]&0x0fffffff | layer<<28
		}
	}
}

func (g *Generator) colorBars(box image.Rectangle, layer uint32, low, high int, black bool) {
	box = g.scaleRect(box.Intersect(canvas))
	step := 7
	if black {
		step = 8
	}
	levels := [2]int{low, high}
	phase, color := 0, 7
	for x := box.Min.X; x < box.Max.X; x++ {
		c := rgb(levels[color>>1&1], levels[color>>2&1], levels[color&1])
		g.column(x, box.Min.Y, box.Max.Y, layer, c, 0)
		phase += step
		if phase >= box.Dx() {
			phase -= box.Dx()
			color--
		}
	}
}

func (g *Generator) grayscaleBars(box image.Rectangle, layer uint32, count int) {
	box = g.scaleRect(box.Intersect(canvas))
	if count < 2 {
		return
	}
	step := (255 << 8) / (count - 1)
	value, phase := 0, 0
	for x := box.Min.X; x < box.Max.X; x++ {
		level := value >> 8
		g.column(x, box.Min.Y, box.Max.Y, layer, rgb(level, level, level), 0)
		phase += count
		if phase >= box.Dx() {
			phase -= box.Dx()
			value += step
		}
	}
}

func (g *Generator) sineWaves(box image.Rectangle, layer uint32, frequency, low, amplitude int) {
	box = g.scaleRect(box.Intersect(canvas))
	// 13.5 MHz over 720 samples, stretched to the 768-pixel card.
	sampling := fixed(135*g.bounds.Dx()) / 720
	for x := box.Min.X; x < box.Max.X; x++ {
		angle := divide(twoPi*uint64(frequency)*uint64(x-box.Min.X), sampling)
		level := sine(angle, amplitude, amplitude+low)
		g.column(x, box.Min.Y, box.Max.Y, layer, rgb(level, level, level), 0)
	}
}

func (g *Generator) chromaScale(box image.Rectangle, layer uint32, mask int, newLayer uint32) {
	box = g.scaleRect(box.Intersect(canvas))
	for x := box.Min.X; x < box.Max.X; x++ {
		a := (x - box.Min.X) << 16 / box.Dx()
		b := (3276800 - 41*a) / 59
		levels := [2]int{a >> 8, b >> 8}
		color := rgb(levels[mask&1], levels[mask>>1&1], levels[mask>>2&1])
		g.column(x, box.Min.Y, box.Max.Y, layer, color, newLayer)
	}
}

func (g *Generator) chessfield(box image.Rectangle, layer, color1, color2 uint32, dx, dy int, newLayer uint32) {
	if dx <= 0 || dy <= 0 {
		return
	}
	colors := [2]uint32{color2, color1}
	for y, row := box.Min.Y, 0; y < box.Max.Y; y, row = y+dy, row+1 {
		for x, col := box.Min.X, 0; x < box.Max.X; x, col = x+dx, col+1 {
			g.fill(image.Rect(x, y, min(x+dx, box.Max.X), min(y+dy, box.Max.Y)), layer, colors[(row+col)&1], newLayer)
		}
	}
}

func (g *Generator) grid(box image.Rectangle, layer uint32, thickX, thickY, countX, countY int, color, newLayer uint32) {
	if countX <= 0 || countY <= 0 {
		return
	}
	dx, dy := box.Dx()/countX, box.Dy()/countY
	if dx <= 0 || dy <= 0 {
		return
	}
	for x := box.Min.X; x < box.Max.X-1; x += dx {
		g.fill(image.Rect(x, box.Min.Y, x+thickX, box.Max.Y), layer, color, newLayer)
	}
	for y := box.Min.Y; y < box.Max.Y-1; y += dy {
		g.fill(image.Rect(box.Min.X, y, box.Max.X, y+thickY), layer, color, newLayer)
	}
}

func (g *Generator) markEllipse(x, y, rx, ry int, layer, innerLayer uint32, inverse bool) {
	x, y, rx, ry = x*g.scale, y*g.scale, rx*g.scale, ry*g.scale
	if rx <= 0 || ry <= 0 || !inclusiveRect(x-rx, y-ry, x+rx, y+ry).In(g.bounds) {
		return
	}
	rrx, rry := fixed(rx*rx), fixed(ry*ry)
	var previous uint64
	for offset := 0; offset < ry; offset++ {
		previous = squareRoot(rrx-multiply(divide(fixed(offset*offset), rry), rrx), previous)
		half := int(previous >> fractionBits)
		alpha := uint32(roundFixed(multiply(fixed(15), previous&fractionMask)))
		if !inverse {
			alpha = 15 - alpha
		}
		left, right := x-half, x+half
		for _, row := range [2]int{y - offset, y + offset} {
			if row < g.clip.Min.Y || row >= g.clip.Max.Y {
				continue
			}
			line := g.pixels[row*g.bounds.Dx() : (row+1)*g.bounds.Dx()]
			for _, edge := range [2]int{left, right} {
				if edge >= g.clip.Min.X && edge < g.clip.Max.X {
					line[edge] = line[edge]&colorMask | alpha<<24 | innerLayer<<28
				}
			}
			for column := max(left+1, g.clip.Min.X); column < min(right, g.clip.Max.X); column++ {
				line[column] = line[column]&0x0fffffff | layer<<28
			}
		}
	}
}

func (g *Generator) digit(value int) int {
	index := -value - 1
	if index >= len(g.digits) || g.digits[index] < '0' || g.digits[index] > '9' {
		return -1
	}
	return int(g.digits[index] - '0')
}

func (g *Generator) character(x, y, code int, layer, color, newLayer uint32) {
	if code < 0 {
		code = g.digit(code)
		if code < 0 {
			return
		}
	}
	font := g.pattern.font
	index := code + 1
	if (index+1)*8 > len(font) {
		return
	}
	width := 1
	if g.pattern.doubleFont {
		width = 2
	}
	for row, bits := range font[index*8 : (index+1)*8] {
		for column := range 8 {
			if bits&(0x80>>column) != 0 {
				left, top := x+column*width, y+row*2
				g.fill(image.Rect(left, top, left+width, top+2), layer, color, newLayer)
			}
		}
	}
}

func (g *Generator) glyph(x, y, code int, layer, color, newLayer uint32) {
	if code < 0 {
		code = g.digit(code)
	}
	gl := g.pattern.glyphs
	if gl == nil || code < 0 || code >= gl.count {
		return
	}
	box := g.scaleRect(image.Rect(x, y, x+gl.width, y+gl.height)).Intersect(g.clip)
	first := code * gl.width * gl.height
	coverage := gl.coverage[first : first+gl.width*gl.height]
	x, y = x*g.scale, y*g.scale
	for row := box.Min.Y; row < box.Max.Y; row++ {
		for col := box.Min.X; col < box.Max.X; col++ {
			a := uint32(gl.sample(coverage, col-x, row-y, g.scale))
			offset := row*g.bounds.Dx() + col
			p := g.pixels[offset]
			if a == 0 || layer != 0 && p>>28 != layer {
				continue
			}
			g.pixels[offset] = blend(color, p, a, 255-a, 127, 255) | p&0x0f000000 | newLayer<<28
		}
	}
}

// Sample at scaled pixel centres. Outside the glyph the coverage is zero.
func (gl *glyphs) sample(coverage []byte, x, y, scale int) int {
	if scale == 1 {
		return int(coverage[y*gl.width+x])
	}
	step := 2 * scale
	u, v := 2*x+1-scale, 2*y+1-scale
	col, row := u/step, v/step
	if u < 0 {
		col = -1
	}
	if v < 0 {
		row = -1
	}
	fx, fy := u-col*step, v-row*step
	sample := func(x, y int) int {
		if x < 0 || y < 0 || x >= gl.width || y >= gl.height {
			return 0
		}
		return int(coverage[y*gl.width+x])
	}
	top := sample(col, row)*(step-fx) + sample(col+1, row)*fx
	bottom := sample(col, row+1)*(step-fx) + sample(col+1, row+1)*fx
	return (top*(step-fy) + bottom*fy + step*step/2) / (step * step)
}
