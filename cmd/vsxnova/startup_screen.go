package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"sync"
	"time"

	"go.one-one.info/framebuffer"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/firmware"
	"go.one-one.info/ukc"
)

//go:embed startup.png
var startupArtwork []byte

const (
	startupDisplayFetch = 0x2a5
	startupDisplayTime  = 2 * time.Second
	startupRetryTime    = 2 * time.Second
	startupFontScale    = 6
	startupGlyphWidth   = 6 * startupFontScale
	startupGlyphHeight  = 8 * startupFontScale
)

var decodeStartupArtwork = sync.OnceValues(func() (image.Image, error) {
	return png.Decode(bytes.NewReader(startupArtwork))
})

func (s *machineSession) installStartupScreen(now func() time.Time) error {
	entry, ok := firmware.StartupDisplayEntry(s.opts.model, s.roms)
	if !ok {
		return nil
	}
	m := s.machine
	for _, address := range entry.Calls {
		if code, ok := m.Memory.ROMTrap(entry.Page, address&(msx.PageSize-1)); !ok || code != 0 {
			return nil
		}
	}
	art, err := decodeStartupArtwork()
	if err != nil {
		return err
	}

	var font []byte
	if entry.RTC {
		font, err = firmware.StartupFont(s.roms)
		if err != nil {
			return err
		}
	}
	showing := false
	m.Traps.RegisterFetch(startupDisplayFetch, func(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
		index := slices.Index(entry.Calls, call.Address)
		if index < 0 {
			return m.ContinueROMInstruction(entry.Page, startupDisplayFetch)
		}
		if index == 0 && !showing {
			size := art.Bounds().Size()
			surface, err := framebuffer.NewSurface(size.X, size.Y, framebuffer.RGBA8888, size)
			if err == nil {
				pixels := image.RGBA{Pix: surface.Pixels(), Stride: surface.Stride(), Rect: surface.Bounds()}
				draw.Draw(&pixels, pixels.Bounds(), art, art.Bounds().Min, draw.Src)
				var dialogue startupDialogue
				if font != nil {
					dialogue = readStartupDialogue(m, s.roms.Language.Codec)
					drawStartupLabel(&pixels, font, dialogue.label)
				}
				surface.Damage(pixels.Bounds())
				showing = true
				s.showStartupScreen(m, surface, now, dialogue, art, font)
				return msx.TrapContinue
			}
		}
		// Continue past the unexecuted CALL with the caller's stack intact.
		showing = false
		m.CPU.PC = call.Address + 3
		return msx.TrapContinue
	})
	for _, address := range entry.Calls {
		m.Memory.ArmROMTrap(entry.Page, address&(msx.PageSize-1), startupDisplayFetch)
	}
	return nil
}

func drawStartupLabel(dst *image.RGBA, font, label []byte) {
	x := (dst.Rect.Dx() - len(label)*startupGlyphWidth) / 2
	y := dst.Rect.Dy() - 2*startupGlyphHeight
	ink := color.RGBA{255, 255, 255, 255}
	for _, ch := range label {
		offset := int(ch) * 8
		for row, bits := range font[offset : offset+8] {
			for col := range 6 {
				if bits&(0x80>>col) == 0 {
					continue
				}
				for dy := range startupFontScale {
					for dx := range startupFontScale {
						dst.SetRGBA(x+col*startupFontScale+dx, y+row*startupFontScale+dy, ink)
					}
				}
			}
		}
		x += startupGlyphWidth
	}
}

func maskedStartupLabel(prompt []byte, length, columns int) []byte {
	if length == 0 {
		return prompt
	}
	available := columns - len(prompt) - 1
	label := make([]byte, 0, len(prompt)+1+min(length, available))
	label = append(label, prompt...)
	label = append(label, ' ')
	if length > available {
		label = append(label, '.', '.', '.')
		length = available - 3
	}
	for range length {
		label = append(label, '*')
	}
	return label
}

func (s *machineSession) showStartupScreen(m *msx.Machine, surface *framebuffer.Surface, now func() time.Time, dialogue startupDialogue, art image.Image, font []byte) {
	release := m.HoldCPU()
	deadline := now().Add(startupDisplayTime)
	var retryAt time.Time
	redraw := func(label []byte) {
		pixels := image.RGBA{Pix: surface.Pixels(), Stride: surface.Stride(), Rect: surface.Bounds()}
		area := pixels.Bounds()
		area.Min.Y = area.Max.Y - 2*startupGlyphHeight
		area.Max.Y = area.Min.Y + startupGlyphHeight
		draw.Draw(&pixels, area, art, art.Bounds().Min.Add(area.Min), draw.Src)
		drawStartupLabel(&pixels, font, label)
		surface.Damage(area)
	}
	retryReady := func() bool {
		if !retryAt.IsZero() {
			if now().Before(retryAt) {
				return false
			}
			retryAt = time.Time{}
			redraw(dialogue.label)
		}
		return true
	}
	var program *escapeProgram
	var resumedAt uint64
	resume := func() {
		resumedAt = m.FieldCount()
		release()
		program.renderGuest = true
		s.updateVideoRendering()
	}
	program = s.escape.start(escapeProgram{
		surface: surface,
		keyboard: func(key ukc.UKC) bool {
			// Track releases during the pause so a held modifier cannot
			// affect the next attempt after it has been released.
			if program.renderGuest || (!retryReady() && !key.Released()) {
				return true
			}
			switch dialogue.accept(key) {
			case startupAccepted:
				resume()
			case startupRejected:
				retryAt = now().Add(startupRetryTime)
				redraw(dialogue.incorrect)
			case startupMasked:
				// Leave one character of padding on each side.
				columns := surface.Bounds().Dx()/startupGlyphWidth - 2
				redraw(maskedStartupLabel(dialogue.label, dialogue.password.length, columns))
			}
			return true
		},
		resetInput: dialogue.resetInput,
		draw: func(*time.Location) {
			if !program.renderGuest {
				retryReady()
				if len(dialogue.label) == 0 && !now().Before(deadline) {
					resume()
				}
				return
			}
			// A resumed VDP repaints its standing picture immediately.
			// Wait for a new field with video enabled before exposing it.
			if m.FieldCount() > resumedAt && m.VDP.Register(1)&0x40 != 0 {
				program.Close()
			}
		},
		onClose: func() {
			if !program.renderGuest {
				release()
			}
		},
	})
}
