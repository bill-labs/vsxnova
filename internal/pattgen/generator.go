// SPDX-License-Identifier: GPL-2.0-or-later

// Package pattgen renders vidloop's TV test cards on an integer-scaled 768×576 grid.
// The drawing rules are ported from driver/pattgen.c in vidloop 0.12.1
// (1d4279d3af6a0b4280b6e9efba7bdc3eb3140ff0).
package pattgen

import (
	"image"

	"go.one-one.info/vsxnova/internal/pattgen/tit0249"
	sn "go.one-one.info/sn-go"
)

const (
	Width   = 768
	Height  = 576
	PM5544  = 2
	TIT0249 = 4
	Count   = len(patterns)
)

type TextMode uint8

const (
	Static TextMode = iota
	Year
	Clock
	ClockSeconds
)

const (
	end = iota
	rectangleLayer
	ellipseLayer
	rectangle
	repeatedRectangle
	grid
	chessfield
	colorBars
	grayscaleBars
	sineWaves
	chromaScale
	character
	glyph
)

var operandCounts = [...]int{0, 5, 7, 9, 12, 13, 14, 8, 6, 8, 7, 8, 8}
var canvas = image.Rect(0, 0, Width, Height)

type glyphs struct {
	width, height, count int
	coverage             []byte
}

type pattern struct {
	name       string
	sequences  [][]int
	font       []byte
	doubleFont bool
	text       TextMode
	dimFinal   []int
	glyphs     *glyphs
}

func Mode(index int) TextMode               { return patterns[index].text }
func Blinks(index int) bool                 { return len(patterns[index].dimFinal) != 0 }
func Name(index int) string                 { return patterns[index].name }
func DynamicArea(index int) image.Rectangle { return patterns[index].dynamicArea() }

// A work pixel packs RGB in bits 0–23, ellipse edge weight in bits 24–27
// and the layer in bits 28–31.
type Generator struct {
	pixels  []uint32
	clip    image.Rectangle
	pattern *pattern
	digits  [6]byte
	scale   int
	bounds  image.Rectangle
}

func New() *Generator {
	g := new(Generator)
	g.SetScale(1)
	return g
}

func (g *Generator) SetScale(scale int) bool {
	if scale < 1 || scale > sn.MaxInt32/(Width*Height*4)/scale {
		return false
	}
	if g.scale != scale {
		g.scale = scale
		g.bounds = g.scaleRect(canvas)
		g.pixels = make([]uint32, g.bounds.Dx()*g.bounds.Dy())
	}
	return true
}

func (g *Generator) Scale() int { return g.scale }
func (g *Generator) ReleaseCanvas() {
	g.pixels, g.scale, g.bounds = nil, 0, image.Rectangle{}
}

func (g *Generator) scaleRect(r image.Rectangle) image.Rectangle {
	return image.Rectangle{Min: r.Min.Mul(g.scale), Max: r.Max.Mul(g.scale)}
}

// Draw updates dst in RGBA byte order and returns the area it wrote.
// For a partial update dst must already contain the same table.
func (g *Generator) Draw(dst []byte, stride, index int, digits string, bright, partial bool) image.Rectangle {
	if index < 0 || index >= Count {
		return image.Rectangle{}
	}
	area := canvas
	if partial {
		area = DynamicArea(index)
	}
	return g.DrawArea(dst, stride, index, digits, bright, area)
}

// DrawArea redraws a rectangle in base card coordinates. The returned damage
// is in canvas pixels.
func (g *Generator) DrawArea(dst []byte, stride, index int, digits string, bright bool, area image.Rectangle) image.Rectangle {
	clip := g.RenderArea(index, digits, bright, area)
	width := g.bounds.Dx()
	for y := clip.Min.Y; y < clip.Max.Y; y++ {
		src := g.pixels[y*width+clip.Min.X : y*width+clip.Max.X]
		row := dst[y*stride+clip.Min.X*4 : y*stride+clip.Max.X*4]
		for x, p := range src {
			row[x*4], row[x*4+1], row[x*4+2], row[x*4+3] = byte(p), byte(p>>8), byte(p>>16), 0xff
		}
	}
	return clip
}

func (g *Generator) Render(index int, digits string, bright bool) image.Rectangle {
	return g.RenderArea(index, digits, bright, canvas)
}

// RenderArea writes the canvas without converting its packed work pixels.
func (g *Generator) RenderArea(index int, digits string, bright bool, area image.Rectangle) image.Rectangle {
	clip := g.scaleRect(area.Intersect(canvas))
	if clip.Empty() || index < 0 || index >= Count {
		return image.Rectangle{}
	}
	width := g.bounds.Dx()
	if index == TIT0249 {
		frame := image.NewRGBA(g.bounds)
		tit0249.Draw(frame, clip, tit0249.DefaultFieldHeight)
		for y := clip.Min.Y; y < clip.Max.Y; y++ {
			for x := clip.Min.X; x < clip.Max.X; x++ {
				value := uint32(frame.Pix[frame.PixOffset(x, y)])
				g.pixels[y*width+x] = value * 0x010101
			}
		}
		return clip
	}
	p := &patterns[index]
	g.clip, g.pattern = clip, p
	g.digits = [6]byte{'0', '0', '0', '0', '0', '0'}
	copy(g.digits[:], digits)
	for y := clip.Min.Y; y < clip.Max.Y; y++ {
		clear(g.pixels[y*width+clip.Min.X : y*width+clip.Max.X])
	}
	for i, seq := range p.sequences {
		if !bright && i == len(p.sequences)-1 && len(p.dimFinal) != 0 {
			seq = p.dimFinal
		}
		g.drawSequence(seq, clip != g.bounds)
	}
	return clip
}

// Canvas returns the packed work pixels. The caller must treat them as read-only.
func (g *Generator) Canvas() []uint32 { return g.pixels }

// WriteXRGB copies a rectangle in base card coordinates into a full canvas
// of native-endian 0x00RRGGBB words. Use the base canvas bounds for a full copy.
func (g *Generator) WriteXRGB(dst []uint32, area image.Rectangle) {
	clip := g.scaleRect(area.Intersect(canvas))
	width := g.bounds.Dx()
	for y := clip.Min.Y; y < clip.Max.Y; y++ {
		for x := clip.Min.X; x < clip.Max.X; x++ {
			i := y*width + x
			pixel := g.pixels[i]
			dst[i] = pixel&0xff00 | (pixel&0xff)<<16 | pixel>>16&0xff
		}
	}
}

// WriteRGB24Row copies one canvas row as packed R, G, B bytes.
func (g *Generator) WriteRGB24Row(dst []byte, y int) {
	width := g.bounds.Dx()
	if y < 0 || y >= g.bounds.Dy() {
		return
	}
	for x, pixel := range g.pixels[y*width : (y+1)*width] {
		dst[3*x], dst[3*x+1], dst[3*x+2] = byte(pixel), byte(pixel>>8), byte(pixel>>16)
	}
}

func (p *pattern) dynamicArea() image.Rectangle {
	var area image.Rectangle
	if p.text != Static {
		for _, seq := range p.sequences {
			area = area.Union(p.sequenceArea(seq, true))
		}
	}
	if len(p.dimFinal) != 0 {
		area = area.Union(p.sequenceArea(p.sequences[len(p.sequences)-1], false))
		area = area.Union(p.sequenceArea(p.dimFinal, false))
	}
	return area
}

func (p *pattern) sequenceArea(seq []int, digitsOnly bool) image.Rectangle {
	var area image.Rectangle
	for len(seq) > 0 && seq[0] != end {
		op := seq[0]
		n := 1 + operandCounts[op]
		args := seq[1:n]
		if !digitsOnly || (op == character || op == glyph) && args[3] < 0 {
			area = area.Union(p.operationArea(op, args))
		}
		seq = seq[n:]
	}
	return area
}

func (p *pattern) operationArea(op int, a []int) image.Rectangle {
	switch op {
	case rectangleLayer:
		return inclusiveRect(a[0], a[1], a[2], a[3])
	case ellipseLayer:
		return inclusiveRect(a[0]-a[2], a[1]-a[3], a[0]+a[2], a[1]+a[3])
	case repeatedRectangle:
		n := max(0, a[7]-1)
		dx, dy := a[5]*n, a[6]*n
		return inclusiveRect(a[1]+min(0, dx), a[2]+min(0, dy), a[3]+max(0, dx), a[4]+max(0, dy))
	case character:
		width := 8
		if p.doubleFont {
			width = 16
		}
		return image.Rect(a[1], a[2], a[1]+width, a[2]+16)
	case glyph:
		gl := p.glyphs
		return image.Rect(a[1], a[2], a[1]+gl.width, a[2]+gl.height)
	default:
		return inclusiveRect(a[1], a[2], a[3], a[4])
	}
}

func inclusiveRect(x1, y1, x2, y2 int) image.Rectangle {
	return image.Rectangle{Min: image.Pt(x1, y1), Max: image.Pt(x2+1, y2+1)}
}

func (g *Generator) drawSequence(seq []int, partial bool) {
	for len(seq) > 0 && seq[0] != end {
		op := seq[0]
		n := 1 + operandCounts[op]
		a := seq[1:n]
		seq = seq[n:]
		if partial && !g.clip.Overlaps(g.scaleRect(g.pattern.operationArea(op, a))) {
			continue
		}
		switch op {
		case rectangleLayer:
			g.markRectangle(inclusiveRect(a[0], a[1], a[2], a[3]), uint32(a[4]))
		case ellipseLayer:
			g.markEllipse(a[0], a[1], a[2], a[3], uint32(a[4]), uint32(a[5]), a[6] != 0)
		default:
			g.drawOperation(op, a)
		}
	}
}

func (g *Generator) drawOperation(op int, a []int) {
	layer := uint32(a[0])
	box := inclusiveRect(a[1], a[2], a[3], a[4])
	switch op {
	case rectangle:
		g.fill(box, layer, rgb(a[5], a[6], a[7]), uint32(a[8]))
	case repeatedRectangle:
		color := rgb(a[8], a[9], a[10])
		for range a[7] {
			g.fill(box, layer, color, uint32(a[11]))
			box = box.Add(image.Pt(a[5], a[6]))
		}
	case grid:
		g.grid(box, layer, a[5], a[6], a[7], a[8], rgb(a[9], a[10], a[11]), uint32(a[12]))
	case chessfield:
		g.chessfield(box, layer, rgb(a[5], a[6], a[7]), rgb(a[8], a[9], a[10]), a[11], a[12], uint32(a[13]))
	case colorBars:
		g.colorBars(box, layer, a[5], a[6], a[7] != 0)
	case grayscaleBars:
		g.grayscaleBars(box, layer, a[5])
	case sineWaves:
		g.sineWaves(box, layer, a[5], a[6], a[7])
	case chromaScale:
		g.chromaScale(box, layer, a[5], uint32(a[6]))
	case character:
		g.character(a[1], a[2], a[3], layer, rgb(a[4], a[5], a[6]), uint32(a[7]))
	case glyph:
		g.glyph(a[1], a[2], a[3], layer, rgb(a[4], a[5], a[6]), uint32(a[7]))
	}
}
