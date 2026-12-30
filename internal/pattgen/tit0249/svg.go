package tit0249

import (
	"fmt"
	"io"
	"strings"
)

// WriteSVG writes the same geometry as Draw without quantizing the coordinates
// to the requested 4:3 image dimensions.
func WriteSVG(w io.Writer, width int, field float64) error {
	var s svgCanvas
	fmt.Fprintf(&s, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`+"\n",
		width, width/4*3, cardWidth, cardHeight)
	draw(&s, field)
	s.WriteString("</svg>\n")
	_, err := io.WriteString(w, s.String())
	return err
}

type svgCanvas struct{ strings.Builder }

func (s *svgCanvas) rect(x, y, endX, endY float64, shade uint8) {
	fmt.Fprintf(s, `<rect x="%.8g" y="%.8g" width="%.8g" height="%.8g" fill="#%02x%02x%02x"/>`+"\n",
		min(x, endX), min(y, endY), max(x, endX)-min(x, endX), max(y, endY)-min(y, endY), shade, shade, shade)
}

func (s *svgCanvas) disk(x, y, outer, inner float64, shade uint8) {
	if inner == 0 {
		fmt.Fprintf(s, `<circle cx="%.8g" cy="%.8g" r="%.8g" fill="#%02x%02x%02x"/>`+"\n", x, y, outer, shade, shade, shade)
		return
	}
	s.startPath(shade)
	for _, r := range []float64{outer, inner} {
		fmt.Fprintf(s, "M%.8g %.8ga%.8g %.8g 0 1 0 %.8g 0a%.8g %.8g 0 1 0 %.8g 0Z", x-r, y, r, r, 2*r, r, r, -2*r)
	}
	s.endPath()
}

func (s *svgCanvas) startPath(shade uint8) {
	fmt.Fprintf(s, `<path fill="#%02x%02x%02x" fill-rule="evenodd" d="`, shade, shade, shade)
}

func (s *svgCanvas) endPath() { s.WriteString("\"/>\n") }

func (s *svgCanvas) polygon(points []point, shade uint8) {
	s.startPath(shade)
	s.outline(points)
	s.endPath()
}

func (s *svgCanvas) outlines(contours [][]point) {
	s.startPath(0)
	for _, points := range contours {
		s.outline(points)
	}
	s.endPath()
}

func (s *svgCanvas) outline(points []point) {
	fmt.Fprintf(s, "M%.8g %.8g", points[0][0], points[0][1])
	for _, p := range points[1:] {
		fmt.Fprintf(s, "L%.8g %.8g", p[0], p[1])
	}
	s.WriteByte('Z')
}
