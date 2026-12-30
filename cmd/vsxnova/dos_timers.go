package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.one-one.info/emulation/masterclock"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

const dosDelayUsage = "Use DELAY [/M] [/B] [/F] [duration]"

type dosDelay struct {
	deadline   uint64
	breakOnKey bool
	flushOnEnd bool
}

func (d *dosShell) delayCommand(args []string) msx.TrapDisposition {
	values, options, err := dosFileOptions(args, "MBF")
	if err != nil {
		return d.commandError(err)
	}
	if len(values) > 1 {
		return d.commandError(errors.New(dosDelayUsage))
	}
	duration := time.Second
	if len(values) == 1 {
		unit := "s"
		if options["M"] {
			unit = "ms"
		}
		duration, err = time.ParseDuration(values[0] + unit)
		if err != nil || duration < 0 || strings.Trim(values[0], "0123456789.+-") != "" {
			return d.commandError(localize.New("Invalid DELAY duration"))
		}
	}
	ticks, fractional := masterclock.Advance(duration, 0)
	if fractional != 0 {
		ticks++
	}
	now := d.MasterTicks()
	if ticks > sn.MaxUint64-now {
		return d.commandError(localize.New("DELAY exceeds the machine clock range"))
	}
	d.delay = &dosDelay{deadline: now + ticks, breakOnKey: options["B"], flushOnEnd: options["F"]}
	return d.runDelay()
}

func (d *dosShell) runDelay() msx.TrapDisposition {
	delay := d.delay
	poll := func(done func(byte) msx.TrapDisposition) msx.TrapDisposition {
		return d.PollBreak(true, done)
	}
	if delay.breakOnKey {
		poll = d.ReadPendingKey
	}
	return poll(func(key byte) msx.TrapDisposition {
		if key == 3 || key == 0x1b {
			d.delay = nil
			return d.stopOutput(key)
		}
		now := d.MasterTicks()
		if key != 0 || now >= delay.deadline {
			d.delay = nil
			if delay.flushOnEnd {
				d.DiscardKeys()
			}
			return d.completeDOSCommand(dosSuccess)
		}
		// The timer deadline is exact. Periodic wakes also service keyboard
		// input if the VDP interrupts are disabled.
		const keyboardPoll = masterclock.Numerator / (50 * masterclock.Denominator)
		return d.WaitForShellTick(now + min(delay.deadline-now, keyboardPoll))
	})
}

type dosTimer struct {
	start   uint64
	running bool
}

func (t dosTimer) elapsed(now uint64) string {
	var hundredths uint64
	if t.running && now >= t.start {
		hundredths = pcm.MulDiv64(now-t.start, 100*masterclock.Denominator, masterclock.Numerator)
	}
	seconds := hundredths / 100
	return fmt.Sprintf("%d:%02d:%02d.%02d", seconds/3600, seconds/60%60, seconds%60, hundredths%100)
}

const dosTimerUsage = "Use TIMER [/1|/2|/3] [/Q] [/S] [ON|OFF]"

func (d *dosShell) timerCommand(args []string) msx.TrapDisposition {
	number, mode := 1, ""
	var quiet, split bool
	for _, arg := range args {
		name := strings.ToUpper(arg)
		if mode == "" && (name == "ON" || name == "OFF") {
			mode = name
			continue
		}
		if !strings.HasPrefix(name, "/") || len(name) == 1 {
			return d.commandError(errors.New(dosTimerUsage))
		}
		for _, flag := range name[1:] {
			switch flag {
			case '1', '2', '3':
				number = int(flag - '0')
			case 'Q':
				quiet = true
			case 'S':
				split = true
			default:
				return d.commandError(errors.New(dosTimerUsage))
			}
		}
	}

	timer := &d.timers[number-1]
	now := d.MasterTicks()
	start := mode == "ON" || mode == "" && !timer.running
	split = split && mode == "" && timer.running
	elapsed := ""
	if start {
		*timer = dosTimer{start: now, running: true}
	} else {
		elapsed = timer.elapsed(now)
		if !split {
			timer.running = false
		}
	}
	finish := func() msx.TrapDisposition { return d.completeDOSCommand(dosSuccess) }
	if quiet {
		return finish()
	}
	if split {
		return d.message(d.format("Timer %d  Elapsed: %s\r\n", number, elapsed), finish)
	}
	wall, err := d.Clock().Time()
	clock := "--:--:--"
	if err == nil {
		clock = wall.Format("15:04:05")
	}
	if start {
		return d.message(d.format("Timer %d on: %s\r\n", number, clock), finish)
	}
	return d.message(d.format("Timer %d off: %s  Elapsed: %s\r\n", number, clock, elapsed), finish)
}

func (d *dosShell) timerValue(argument string) (string, error) {
	return dosTimerValue(d.timers, d.MasterTicks(), argument)
}

func dosTimerValue(timers [3]dosTimer, tick uint64, argument string) (string, error) {
	number, err := strconv.Atoi(strings.TrimSpace(argument))
	if err != nil || number < 1 || number > len(timers) {
		return "", localize.New("Use @TIMER[1], @TIMER[2] or @TIMER[3]")
	}
	return timers[number-1].elapsed(tick), nil
}
