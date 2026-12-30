// Package tit0249 renders the monochrome TIT-0249 reconstruction at any
// 4:3 resolution.
// `tit0249_v7` is an VSXNova Project reconstruction. The Go renderer uses the
// measured chart geometry and vectorized label contours in `model.json`.
// The original raster and SVG files stay at their respective sources.

// - Maksim Proskurnya (Axofiber) restored the raster chart from a historical
//  photographic print. A WEBP supplied during reconstruction was the raster
//  input used for measurements and for extracting the label contours.
//  [Restoration and photograph](https://axofiber.info/inside/teleformats.htm) · [Restored PNG](https://axofiber.info/download/tv.resolution.chart.0249.png)
// - Tucvbif drew the 2009 SVG reconstruction of TIT-0249 bis used for comparison.
//   Wikimedia Commons offers the SVG under CC BY-SA 3.0 Unported or GFDL.
//  [Original SVG and author](https://commons.wikimedia.org/wiki/File:Tv.resolution.chart.0249.svg) · [CC BY-SA 3.0](https://creativecommons.org/licenses/by-sa/3.0/)

package tit0249

import (
	_ "embed"
	"encoding/json"
	"image"

	sn "go.one-one.info/sn-go"
)

const (
	cardWidth          = 1408
	cardHeight         = 1056
	DefaultFieldHeight = 1528.0 / 1536
)

type point [2]float64

type geometry struct {
	Axes    [][4]float64
	Rings   [][4]float64
	Gray    []uint8
	Targets [][6]float64
	Labels  [][]point
}

//go:embed model.json
var modelJSON []byte

var model = func() geometry {
	var m geometry
	if err := json.Unmarshal(modelJSON, &m); err != nil {
		panic(err)
	}
	return m
}()

type painter interface {
	rect(x, y, endX, endY float64, shade uint8)
	disk(x, y, outer, inner float64, shade uint8)
	polygon(vertices []point, shade uint8)
	outlines(contours [][]point)
}

// Draw paints area of a 4:3 RGBA image at its native pixel size. Field is
// the fraction of the canvas height between the calibration marks.
func Draw(dst *image.RGBA, area image.Rectangle, field float64) {
	r := raster{dst: dst, clip: area.Intersect(dst.Bounds()), scale: float64(dst.Bounds().Dx()) / cardWidth}
	if !r.clip.Empty() {
		draw(r, field)
	}
}

func draw(r painter, field float64) {
	structure(r)
	for i, a := range model.Axes {
		wedge(r, a, i >= 5, cardHeight*field)
	}
	bars(r, cardHeight*field)
	// The white wedge and grating panels can overlap the label outlines.
	r.outlines(model.Labels)
}

func structure(r painter) {
	r.rect(0, 0, cardWidth, cardHeight, 105)
	r.rect(352, 176, 1056, cardHeight, 255)
	r.rect(176, 352, 1232, 704, 255)
	for x := 0.0; x <= cardWidth; x += 176 {
		switch x {
		case 528, 880:
			line(r, x, 0, x, 352, 9.3026)
			line(r, x, 704, x, cardHeight, 9.3026)
		case 704:
			line(r, x, 0, x, 196, 9.3026)
			line(r, x, 860, x, cardHeight, 9.3026)
		default:
			line(r, x, 0, x, cardHeight, 9.3026)
		}
	}
	for y := 0.0; y <= cardHeight; y += 176 {
		switch y {
		case 352, 704:
			line(r, 0, y, 528, y, 9.3026)
			line(r, 880, y, cardWidth, y, 9.3026)
		case 528:
			line(r, 0, y, 371, y, 9.3026)
			line(r, 1037, y, cardWidth, y, 9.3026)
		default:
			line(r, 0, y, cardWidth, y, 9.3026)
		}
	}
	for _, v := range [][4]float64{{0, 0, 1408, 9}, {0, 1047, 1408, 9}, {0, 0, 9, 1056}, {1399, 0, 9, 1056},
		{620, 602, 5, 36}, {783, 602, 5, 36}, {625, 607, 158, 26}, {427, 804, 57, 26}, {954, 802, 28, 28},
		{579, 919, 251, 26}, {475, 959, 460, 26}} {
		r.rect(v[0], v[1], v[0]+v[2], v[1]+v[3], 0)
	}
	line(r, 352, 176, 528, 352, 4.5)
	line(r, 1056, 176, 880, 352, 4.5)
	for i, ring := range model.Rings {
		if i < 4 {
			r.disk(ring[0], ring[1], ring[3], 0, 0)
			r.disk(ring[0], ring[1], ring[2], 0, 255)
		} else {
			r.disk(ring[0], ring[1], ring[3], ring[2], 0)
		}
	}
	for i, shade := range model.Gray {
		offset := 34.3 * float64(i)
		for _, y := range []float64{253.5, 750} {
			r.rect(567+offset, y, 567+offset+34.3, y+54, shade)
		}
		for _, x := range []float64{428.5, 925.5} {
			r.rect(x, 391+offset, x+53.5, 391+offset+34.3, shade)
		}
	}
	for _, a := range [][4]float64{{264, 0, 0, 1}, {1144, 0, 0, 1}, {264, 1056, 0, -1}, {1144, 1056, 0, -1},
		{0, 264, 1, 0}, {0, 792, 1, 0}, {1408, 264, -1, 0}, {1408, 792, -1, 0}} {
		q := func(t, z float64) point { return point{a[0] + t*a[2] - z*a[3], a[1] + t*a[3] + z*a[2]} }
		p, end := q(0, -14), q(24, 14)
		r.rect(p[0], p[1], end[0], end[1], 0)
		r.polygon([]point{q(2.75, 0), q(20, -10), q(20, 10)}, 255)
	}
	for _, m := range model.Targets {
		for i, radius := range []float64{m[5], m[4], m[3], m[2], 1.7} {
			r.disk(m[0], m[1], radius, 0, uint8(i%2)*255)
		}
	}
}

func line(r painter, x, y, endX, endY, width float64) {
	dx, dy := endX-x, endY-y
	length := sn.FloatHypot(dx, dy)
	u, v := -dy/length*width/2, dx/length*width/2
	if dx == 0 || dy == 0 {
		r.rect(x-u, y-v, endX+u, endY+v, 0)
		return
	}
	r.polygon([]point{{x - u, y - v}, {endX - u, endY - v}, {endX + u, endY + v}, {x + u, y + v}}, 0)
}

func wedge(r painter, axis [4]float64, mirrored bool, fieldHeight float64) {
	x, y := axis[0], axis[1]
	dx, dy := axis[2]-x, axis[3]-y
	length := sn.FloatHypot(dx, dy)
	dx, dy = dx/length, dy/length
	u, v := -dy, dx
	if mirrored {
		u, v = -u, -v
	}
	q := func(t, z float64) point { return point{x + t*dx + z*u, y + t*dy + z*v} }
	rect := func(t, z, endT, endZ float64, shade uint8) {
		p, end := q(t, z), q(endT, endZ)
		r.rect(p[0], p[1], end[0], end[1], shade)
	}
	rect(-3, 19, 171, 60, 255)
	rect(0, -33, length, 33, 255)
	slope := (fieldHeight/600 - fieldHeight/300) / 166
	d0 := fieldHeight/300 - slope
	d1 := d0 + slope*length
	for stripe := -4; stripe <= 4; stripe++ {
		a, b := 2*float64(stripe)-.5, 2*float64(stripe)+.5
		r.polygon([]point{q(0, a*d0), q(length, a*d1), q(length, b*d1), q(0, b*d0)}, 0)
	}
	for n := 300; n <= 600; n += 50 {
		f := float64(n)
		t := 1 + 166*(1.0/300-1/f)/(1.0/300-1.0/600)
		z := 8.5*fieldHeight/f + 5
		thick := .8
		if n%100 == 0 {
			thick = 2
		}
		rect(t-thick/2, z, t+thick/2, 57.5, 0)
	}
}

func bars(r painter, fieldHeight float64) {
	for side, x := range []float64{264, 1144} {
		for i, y := range []float64{407, 488, 583, 664} {
			n := [2][4]float64{{200, 300, 350, 400}, {450, 500, 550, 600}}[side][i]
			d := fieldHeight / n
			r.rect(x-49, y-2, x+49, y+28, 255)
			for _, offset := range []float64{-44, -2 * d, 0, 2 * d, 44} {
				r.rect(x+offset-d/2, y, x+offset+d/2, y+26, 0)
			}
		}
	}
	for i, n := range []float64{450, 500, 550, 600} {
		x, y, span := 535+88*float64(i), 714.0, 84.0
		d := fieldHeight / n
		r.rect(x, y-1, x+span, y+27, 255)
		count := int((span + d) / (2 * d))
		left := x + (span-float64(2*count-1)*d)/2
		for j := range count {
			x := left + 2*float64(j)*d
			r.rect(x, y, x+d, y+26, 0)
		}
	}
}
