package main

import (
	"context"
	"time"

	"go.one-one.info/clock/mono"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/serialclock"
)

// frontendMachine controls guest time and field boundaries. Its caller owns
// the machine lane, presents completed fields and waits on host deadlines.
type frontendMachine struct {
	schedulerDiagnostics
	session       *machineSession
	resetHardware func() error
	showStartup   bool
	pacing        machinePacing
}

func (f *frontendMachine) reset() error {
	if err := f.resetHardware(); err != nil {
		return err
	}
	if f.showStartup {
		if err := f.session.installStartupScreen(mono.Mark); err != nil {
			return err
		}
	}
	f.rebaseClock()
	return nil
}

func (f *frontendMachine) rebaseClock() {
	s := f.session
	mark := mono.Mark()
	s.machine.AnchorRTC(mark)
	clock := serialclock.NewSynchronizer(s.machine.MasterTicks(), mark)
	f.pacing = machinePacing{clock: clock, window: s.opts.schedulerWindow()}
	s.machine.SetHostIOClock(clock.TickAt)
	f.attachSchedulerStats()
}

func (f *frontendMachine) advance(ready bool) (frameReady bool, waitUntil time.Time, err error) {
	s := f.session
	field := s.machine.FieldCount()
	waitUntil, restarted, err := s.runPacedStep(&f.pacing, ready, f.reset)
	return restarted || s.machine.FieldCount() != field, waitUntil, err
}

// wait blocks the machine lane until the guest deadline, a frontend wake,
// or a notification from a serial endpoint or host worker. An early wake can
// service host work but cannot authorize another CPU slice.
func (f *frontendMachine) wait(ctx context.Context, timer *time.Timer, until time.Time, wake <-chan struct{}) bool {
	if !until.IsZero() {
		var input <-chan struct{}
		if member := f.session.classroom; member != nil {
			input = member.InputWake()
		} else if port := f.session.serialPort; port != nil {
			input = port.InputWake()
		}
		delay := mono.Until(until)
		if delay <= 0 {
			return false
		}
		timer.Reset(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer.C:
		case <-input:
			return true
		case <-f.session.machine.HostIOWake():
			return true
		}
	}
	return false
}

type machinePacing struct {
	clock  *serialclock.Synchronizer
	window time.Duration
}

// Each budget starts at the actual instruction boundary, including any
// overshoot. Keep the epoch fixed so oversleep reduces the next wait.
func (p *machinePacing) target(start time.Time, fieldEnd uint64) uint64 {
	if p.window == 0 {
		return fieldEnd
	}
	return min(fieldEnd, p.clock.TickAt(start.Add(p.window)))
}

func (s *machineSession) runPacedStep(pacing *machinePacing, ready bool, reset func() error) (waitUntil time.Time, restarted bool, err error) {
	machine := s.machine
	if ready {
		machine.RunToClockCheckpoint(machine.MasterTicks())
	}
	if s.resetRequested {
		return time.Time{}, true, reset()
	}
	due, err := pacing.clock.Deadline(machine.MasterTicks())
	if err != nil || mono.Mark().Before(due) {
		return due, false, err
	}
	machine.AdmitNetworkInput()
	if machine.CPU.InputPending() {
		machine.ResumeInput()
		due, err = pacing.clock.Deadline(machine.MasterTicks())
		return due, false, err
	}
	s.pumpEscape()
	target := pacing.target(due, machine.NextFieldTick())
	if trap := machine.RunToClockCheckpoint(target); trap.Active() && !machine.CPU.InputPending() {
		return time.Time{}, false, localize.Errorf("unhandled Z80 trap %+v at PC %04X", trap, machine.CPU.PC)
	}
	if s.resetRequested {
		return time.Time{}, true, reset()
	}
	// An output ends the quantum at the instruction boundary. A deferred
	// input stops at the port cycle and will complete after this deadline.
	due, err = pacing.clock.Deadline(machine.MasterTicks())
	return due, false, err
}
