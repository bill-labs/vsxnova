package main

import (
	"image"
	"time"

	"go.one-one.info/clock"
	"go.one-one.info/framebuffer"
	"go.one-one.info/vsxnova/internal/pattgen"
	"go.one-one.info/vsxnova/internal/pattgen/tit0249"
	"go.one-one.info/ukc"
)

type testCardService struct {
	escape           *escapeMode
	wall             clock.Clock
	drawer           *pattgen.Generator
	program          *escapeProgram
	viewport         image.Point
	index, presented int
	digits           int
	bright           bool
	dismiss          func()
}

// show lends the monitor to the test card while its caller waits.
func (s *testCardService) show(index int, dismiss func()) func() {
	if index == -1 {
		index = pattgen.PM5544
	}
	if index < 0 || index >= pattgen.Count || s.drawer != nil {
		return nil
	}
	size := testCardSize(index, s.viewport)
	surface, err := framebuffer.NewSurface(size.X, size.Y, framebuffer.RGBA8888, image.Pt(4, 3))
	if err != nil {
		return nil
	}
	s.index, s.presented = index, -1
	s.drawer = new(pattgen.Generator)
	s.dismiss = dismiss
	s.program = s.escape.start(escapeProgram{
		surface: surface, keyboard: s.input,
		draw:    s.draw,
		onClose: func() { s.drawer, s.dismiss, s.program = nil, nil, nil },
	})
	return s.program.Close
}

func testCardSize(index int, viewport image.Point) image.Point {
	if viewport.X <= 0 || viewport.Y <= 0 {
		viewport = image.Pt(pattgen.Width, pattgen.Height)
	}
	// Round up the fitted 4:3 field in physical pixels so neither axis
	// needs to be enlarged at presentation time.
	units := min((viewport.X+3)/4, (viewport.Y+2)/3)
	if index == pattgen.TIT0249 {
		return image.Pt(4*units, 3*units)
	}
	scale := (units + pattgen.Width/4 - 1) / (pattgen.Width / 4)
	return image.Pt(pattgen.Width*scale, pattgen.Height*scale)
}

func (s *testCardService) draw(zone *time.Location) {
	program := s.program
	surface := program.surface
	if size := testCardSize(s.index, s.viewport); size != surface.Bounds().Size() {
		next, err := framebuffer.NewSurface(size.X, size.Y, framebuffer.RGBA8888, image.Pt(4, 3))
		if err != nil {
			return
		}
		// Escape draws only the top visible surface, so its lease can be
		// exchanged while the caller remains suspended.
		if err := program.lease.Close(); err != nil {
			return
		}
		program.surface, program.lease = next, s.escape.video.Acquire(next)
		surface, s.presented = next, -1
	}
	if s.index == pattgen.TIT0249 {
		if s.presented != s.index {
			s.drawer.ReleaseCanvas()
			frame := image.RGBA{Pix: surface.Pixels(), Stride: surface.Stride(), Rect: surface.Bounds()}
			tit0249.Draw(&frame, frame.Rect, tit0249.DefaultFieldHeight)
			surface.Damage(frame.Rect)
			s.presented = s.index
		}
		return
	}
	if !s.drawer.SetScale(surface.Bounds().Dx() / pattgen.Width) {
		return
	}
	digits, width := 0, 0
	bright := true
	mode, blink := pattgen.Mode(s.index), pattgen.Blinks(s.index)
	if mode != pattgen.Static || blink {
		now := s.wall.Now().In(zone)
		switch mode {
		case pattgen.Year:
			digits, width = now.Year()%10000, 4
		case pattgen.Clock:
			digits, width = now.Hour()*100+now.Minute(), 4
		case pattgen.ClockSeconds:
			digits, width = (now.Hour()*100+now.Minute())*100+now.Second(), 6
		}
		bright = !blink || now.Nanosecond() < 500_000_000
	}
	same := s.presented == s.index
	if same && digits == s.digits && bright == s.bright {
		return
	}
	var text [6]byte
	value := digits
	for i := width - 1; i >= 0; i-- {
		text[i] = '0' + byte(value%10)
		value /= 10
	}
	area := s.drawer.Draw(surface.Pixels(), surface.Stride(), s.index, string(text[:width]), bright, same)
	surface.Damage(area)
	s.presented, s.digits, s.bright = s.index, digits, bright
}

func (s *testCardService) input(key ukc.UKC) bool {
	if key.Released() || key.IsSymbol() || s.dismiss == nil {
		return true
	}
	switch key.Code() {
	case ukc.KeyArrowLeft:
		s.index = (s.index + pattgen.Count - 1) % pattgen.Count
	case ukc.KeyArrowRight:
		s.index = (s.index + 1) % pattgen.Count
	case ukc.KeyEscape:
		dismiss := s.dismiss
		s.dismiss = nil
		dismiss()
	}
	return true
}
