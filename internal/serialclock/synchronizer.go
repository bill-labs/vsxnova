// Package serialclock maps machine ticks to a process-local monotonic clock.
package serialclock

import (
	"errors"
	"time"

	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

// Synchronizer maps the machine's guest ticks to one local monotonic epoch.
// CPU admission, video pacing, UART deadlines and host I/O use the same mapping.
type Synchronizer struct {
	anchor time.Time
	tick   uint64
}

func NewSynchronizer(tick uint64, mark time.Time) *Synchronizer {
	return &Synchronizer{anchor: mark, tick: tick}
}

// TickAt maps a timestamp to the last completed master tick.
// Work completed before the current epoch is due at the anchor tick.
func (s *Synchronizer) TickAt(mark time.Time) uint64 {
	ticks, _ := masterclock.Advance(max(0, mark.Sub(s.anchor)), 0)
	return s.tick + ticks
}

// Deadline returns the first host instant at which tick is due.
func (s *Synchronizer) Deadline(tick uint64) (time.Time, error) {
	if tick < s.tick {
		return time.Time{}, errors.New("machine clock needs reanchoring after reset")
	}
	elapsed, err := tickDuration(tick - s.tick)
	if err != nil {
		return time.Time{}, err
	}
	return s.anchor.Add(elapsed), nil
}

func tickDuration(ticks uint64) (time.Duration, error) {
	const scale = masterclock.Denominator * uint64(time.Second)
	if ticks > pcm.MulDiv64(sn.MaxInt64, masterclock.Numerator, scale) {
		return 0, errors.New("machine clock duration overflow")
	}
	ns := pcm.MulDiv64(ticks, scale, masterclock.Numerator)
	// ceil: a virtual event must never acquire an earlier host deadline.
	if pcm.MulDiv64(ns, masterclock.Numerator, scale) < ticks {
		ns++
	}
	return time.Duration(ns), nil
}
