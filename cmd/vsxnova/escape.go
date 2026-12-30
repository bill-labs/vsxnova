package main

import (
	"time"

	"go.one-one.info/framebuffer"
	"go.one-one.info/vsxnova/vsx"
	"go.one-one.info/ukc"
)

// escapeMode owns the presentation and input of host programs on the machine lane.
// A program with no overrides continues to use the guest console.
type escapeMode struct {
	video          *framebuffer.Display
	programs       []*escapeProgram
	surfaces       int
	onScreenChange func()
}

type escapeProgram struct {
	mode        *escapeMode
	surface     *framebuffer.Surface
	keyboard    func(ukc.UKC) bool
	resetInput  func()
	draw        func(*time.Location)
	onClose     func()
	lease       *framebuffer.Lease
	ended       bool
	guestActive bool
	renderGuest bool
}

func (e *escapeMode) startConsole() vsx.ConsoleSession {
	return e.start(escapeProgram{})
}

func (e *escapeMode) start(program escapeProgram) *escapeProgram {
	program.mode = e
	e.programs = append(e.programs, &program)
	if program.surface != nil {
		program.lease = e.video.Acquire(program.surface)
		e.surfaces++
		if e.surfaces == 1 && e.onScreenChange != nil {
			e.onScreenChange()
		}
	}
	return &program
}

func (p *escapeProgram) SetGuestActive(active bool) {
	p.guestActive = active
}

func (p *escapeProgram) Close() {
	if p.ended {
		return
	}
	p.ended = true
	if p.onClose != nil {
		p.onClose()
	}
	p.mode.releaseEnded()
}

func (e *escapeMode) releaseEnded() {
	hadSurface := e.surfaces != 0
	for len(e.programs) != 0 {
		last := len(e.programs) - 1
		program := e.programs[last]
		if !program.ended {
			break
		}
		if program.lease != nil {
			_ = program.lease.Close() // all display leases belong to this stack
			e.surfaces--
		}
		e.programs[last] = nil
		e.programs = e.programs[:last]
	}
	if hadSurface && e.surfaces == 0 && e.onScreenChange != nil {
		e.onScreenChange()
	}
}

func (e *escapeMode) input(key ukc.UKC) bool {
	if n := len(e.programs); n != 0 {
		program := e.programs[n-1]
		return !program.guestActive && program.keyboard != nil && program.keyboard(key)
	}
	return false
}

func (e *escapeMode) resetInput() {
	if n := len(e.programs); n != 0 {
		program := e.programs[n-1]
		if program.resetInput != nil {
			program.resetInput()
		}
	}
}

func (e *escapeMode) visibleProgram() *escapeProgram {
	// A program with no screen of its own leaves the last visible surface in place.
	for i := len(e.programs) - 1; i >= 0; i-- {
		program := e.programs[i]
		if program.lease != nil {
			return program
		}
	}
	return nil
}

func (e *escapeMode) draw(zone *time.Location) {
	if program := e.visibleProgram(); program != nil && !program.ended && program.draw != nil {
		program.draw(zone)
	}
}

func (e *escapeMode) close() {
	for len(e.programs) != 0 {
		e.programs[len(e.programs)-1].Close()
	}
}

