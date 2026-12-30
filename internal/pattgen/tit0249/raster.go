package tit0249

import (
	"image"
	"slices"

	sn "go.one-one.info/sn-go"
)

// Straight edges use area coverage. Curves and outlined letters integrate
// horizontal spans at subpixel row centres.
const rowSamples = 8

type raster struct {
	dst   *image.RGBA
	clip  image.Rectangle
	scale float64
}

func floor(v float64) int {
	i := int(v)
	if float64(i) > v {
		i--
	}
	return i
}

func ceil(v float64) int { return -floor(-v) }

func (r raster) pixel(p point) point {
	return point{p[0]*r.scale + float64(r.dst.Rect.Min.X), p[1]*r.scale + float64(r.dst.Rect.Min.Y)}
}

func (r raster) blend(x, y int, shade uint8, coverage float64) {
	if coverage <= 0 {
		return
	}
	i := r.dst.PixOffset(x, y)
	if coverage < 1 {
		shade = uint8(float64(shade)*coverage + float64(r.dst.Pix[i])*(1-coverage) + .5)
	}
	r.dst.Pix[i], r.dst.Pix[i+1], r.dst.Pix[i+2], r.dst.Pix[i+3] = shade, shade, shade, 255
}

func (r raster) rect(x, y, endX, endY float64, shade uint8) {
	p, q := r.pixel(point{min(x, endX), min(y, endY)}), r.pixel(point{max(x, endX), max(y, endY)})
	box := image.Rect(floor(p[0]), floor(p[1]), ceil(q[0]), ceil(q[1])).Intersect(r.clip)
	for y := box.Min.Y; y < box.Max.Y; y++ {
		weight := min(float64(y+1), q[1]) - max(float64(y), p[1])
		for x := box.Min.X; x < box.Max.X; x++ {
			r.blend(x, y, shade, weight*(min(float64(x+1), q[0])-max(float64(x), p[0])))
		}
	}
}

// Clip a convex polygon to a pixel and use the area of the resulting polygon.
func (r raster) polygon(vertices []point, shade uint8) {
	var input [8]point
	minimum, maximum := r.pixel(vertices[0]), r.pixel(vertices[0])
	for i, p := range vertices {
		p = r.pixel(p)
		input[i] = p
		for axis := range 2 {
			minimum[axis] = min(minimum[axis], p[axis])
			maximum[axis] = max(maximum[axis], p[axis])
		}
	}
	box := image.Rect(floor(minimum[0]), floor(minimum[1]), ceil(maximum[0]), ceil(maximum[1])).Intersect(r.clip)
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			var a, b [8]point
			p := clipPolygon(a[:0], input[:len(vertices)], 0, float64(x), 1)
			p = clipPolygon(b[:0], p, 0, float64(x+1), -1)
			p = clipPolygon(a[:0], p, 1, float64(y), 1)
			p = clipPolygon(b[:0], p, 1, float64(y+1), -1)
			var twiceArea float64
			for j := 1; j+1 < len(p); j++ {
				twiceArea += (p[j][0]-p[0][0])*(p[j+1][1]-p[0][1]) - (p[j][1]-p[0][1])*(p[j+1][0]-p[0][0])
			}
			r.blend(x, y, shade, sn.FloatAbs(twiceArea)/2)
		}
	}
}

func clipPolygon(dst, src []point, axis int, edge, sign float64) []point {
	if len(src) == 0 {
		return dst
	}
	last := src[len(src)-1]
	before := (last[axis] - edge) * sign
	for _, p := range src {
		after := (p[axis] - edge) * sign
		if (before < 0) != (after < 0) {
			q := point{}
			q[axis] = edge
			other := 1 - axis
			q[other] = last[other] + (p[other]-last[other])*before/(before-after)
			dst = append(dst, q)
		}
		if after >= 0 {
			dst = append(dst, p)
		}
		last, before = p, after
	}
	return dst
}

func addSpan(row []float64, origin int, left, right float64) {
	left, right = max(left, float64(origin)), min(right, float64(origin+len(row)))
	if left >= right {
		return
	}
	for x := floor(left); x < ceil(right); x++ {
		row[x-origin] += (min(float64(x+1), right) - max(float64(x), left)) / rowSamples
	}
}

func (r raster) disk(x, y, outer, inner float64, shade uint8) {
	center := r.pixel(point{x, y})
	outer, inner = outer*r.scale, inner*r.scale
	box := image.Rect(floor(center[0]-outer), floor(center[1]-outer), ceil(center[0]+outer), ceil(center[1]+outer)).Intersect(r.clip)
	row := make([]float64, box.Dx())
	for y := box.Min.Y; y < box.Max.Y; y++ {
		clear(row)
		for sample := range rowSamples {
			dy := float64(y) + (float64(sample)+.5)/rowSamples - center[1]
			if dy*dy >= outer*outer {
				continue
			}
			dx := sn.FloatSqrt(outer*outer - dy*dy)
			if dy*dy < inner*inner {
				gap := sn.FloatSqrt(inner*inner - dy*dy)
				addSpan(row, box.Min.X, center[0]-dx, center[0]-gap)
				addSpan(row, box.Min.X, center[0]+gap, center[0]+dx)
			} else {
				addSpan(row, box.Min.X, center[0]-dx, center[0]+dx)
			}
		}
		for i, coverage := range row {
			r.blend(box.Min.X+i, y, shade, coverage)
		}
	}
}

// Fill letter outlines using the even-odd rule, including the holes in digits.
func (r raster) outlines(contours [][]point) {
	crossings := make([][]float64, r.clip.Dy()*rowSamples)
	start := r.clip.Min.Y * rowSamples
	for _, contour := range contours {
		previous := r.pixel(contour[len(contour)-1])
		for _, vertex := range contour {
			next := r.pixel(vertex)
			a, b := previous, next
			previous = next
			if a[1] > b[1] {
				a, b = b, a
			}
			first := max(start, ceil(a[1]*rowSamples-.5))
			end := min(start+len(crossings), ceil(b[1]*rowSamples-.5))
			for j := first; j < end; j++ {
				y := (float64(j) + .5) / rowSamples
				x := a[0] + (b[0]-a[0])*(y-a[1])/(b[1]-a[1])
				crossings[j-start] = append(crossings[j-start], x)
			}
		}
	}
	row := make([]float64, r.clip.Dx())
	for y := range r.clip.Dy() {
		clear(row)
		for _, edges := range crossings[y*rowSamples : (y+1)*rowSamples] {
			slices.Sort(edges)
			for k := 0; k+1 < len(edges); k += 2 {
				addSpan(row, r.clip.Min.X, edges[k], edges[k+1])
			}
		}
		for x, coverage := range row {
			r.blend(r.clip.Min.X+x, r.clip.Min.Y+y, 0, coverage)
		}
	}
}
