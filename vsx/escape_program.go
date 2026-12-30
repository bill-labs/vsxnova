package vsx

import (
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

var errEscapeUnavailable = localize.New("Escape program unavailable")

// EscapeRunner supplies work that must be serviced on the machine lane.
// Close cancels pending requests and releases the program's resources.
type EscapeRunner interface {
	Poll(park func() msx.TrapDisposition) (msx.TrapDisposition, bool)
	Done() bool
	Close()
}

// programWait parks at an entry owned by the caller. The guest IRQ handler
// returns to that entry on its normal stack before the host program can finish.
type programWait struct {
	entry, sp uint16
	bank      msx.RAMBank
	release   func()
	finish    func() msx.TrapDisposition
	dismissed bool
	runner    EscapeRunner
}

func startProgramWait(m *msx.Machine, entry uint16, show func(func()) func(), finish func() msx.TrapDisposition) *programWait {
	bank, ram := m.Memory.MappedRAM(m.CPU.SP)
	if !ram {
		return nil
	}
	w := &programWait{entry: entry, sp: m.CPU.SP, bank: bank, finish: finish}
	w.release = show(func() {
		if w.finish == nil {
			return
		}
		w.dismissed = true
		if m.CPU.Halted && w.at(m, m.CPU.PC) {
			m.CPU.Halted = false
		}
	})
	if w.release == nil {
		w.finish = nil
		return nil
	}
	m.ReleaseKeyboardInput()
	m.CPU.PC, m.CPU.Halted = entry, !w.dismissed
	m.CPU.IFF1, m.CPU.IFF2, m.CPU.PendingEI = true, true, false
	return w
}

func (w *programWait) at(m *msx.Machine, address uint16) bool {
	if w == nil || w.release == nil || address != w.entry || m.CPU.SP != w.sp {
		return false
	}
	bank, ram := m.Memory.MappedRAM(w.sp)
	return ram && bank == w.bank
}

func (w *programWait) resume(m *msx.Machine, address uint16) (msx.TrapDisposition, bool) {
	if !w.at(m, address) {
		return msx.TrapUnhandled, false
	}
	if w.dismissed || w.runner != nil && w.runner.Done() {
		finish := w.finish
		w.close()
		return finish(), true
	}
	park := func() msx.TrapDisposition {
		m.CPU.PC, m.CPU.Halted = w.entry, true
		return msx.TrapContinue
	}
	if w.runner != nil {
		if result, serviced := w.runner.Poll(park); serviced {
			return result, true
		}
	}
	return park(), true
}

func (w *programWait) close() {
	if w != nil && w.release != nil {
		release := w.release
		w.release, w.finish = nil, nil
		release()
	}
}

func (d *dosSession) closeProgram() {
	d.program.close()
	d.program = nil
}

// PumpEscape lets a waiting host runner make progress even with the VDP IRQ
// disabled. It leaves any executing BIOS routine or guest IRQ handler alone.
func (s *Service) PumpEscape() {
	if s.dos == nil {
		return
	}
	m, w := s.machine, s.dos.program
	if w != nil && w.runner != nil && m.CPU.Halted && w.at(m, m.CPU.PC) {
		m.CPU.Halted = false
	}
}

func (d *dosSession) RunEscape(runner EscapeRunner, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	if d.program == nil && len(d.biosCalls) == 0 {
		d.program = startProgramWait(d.machine, d.residentAddress(dosCommand), func(func()) func() {
			return runner.Close
		}, func() msx.TrapDisposition {
			d.program = nil
			d.setGuestActive(false)
			return done(nil)
		})
		if d.program != nil {
			d.program.runner = runner
			d.setGuestActive(true)
			return msx.TrapContinue
		}
	}
	runner.Close()
	return done(errEscapeUnavailable)
}
