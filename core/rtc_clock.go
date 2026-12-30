package msx

import (
	"time"

	"go.one-one.info/calendar/timescale"
	"go.one-one.info/clock/mono"
	"go.one-one.info/pcm"
)

// machineRTCClock maps master ticks to a calendar instant. In a real-time
// session the frontend gives the RTC the same epoch used for CPU pacing.
type machineRTCClock struct {
	master   func() uint64
	wall     RTCClock
	hostMark time.Time
	tick     uint64
	calendar timescale.Ticks
}

func (c *machineRTCClock) NowTicks() timescale.Ticks {
	elapsed := pcm.MulDiv64(c.master()-c.tick, MasterClockDenominator*uint64(rtcTicksPerSecond), MasterClockNumerator)
	return c.calendar + timescale.Ticks(elapsed)
}

func (c *machineRTCClock) sync() {
	c.calendar = c.wall.NowTicks()
	if c.hostMark.IsZero() {
		c.tick = c.master()
		return
	}
	// Recalibrate the calendar at the pacing epoch. A late CPU must still
	// catch up at the existing rate after an explicit DATE --rtcsync.
	const tickDuration = time.Second / time.Duration(rtcTicksPerSecond)
	c.calendar -= timescale.Ticks(mono.Since(c.hostMark) / tickDuration)
}

// AnchorRTC aligns the calendar and CPU pacing when a real-time session
// starts or resumes. The guest's battery-backed clock adjustment is retained.
func (m *Machine) AnchorRTC(mark time.Time) {
	if c, ok := m.RTC.clock.(*machineRTCClock); ok {
		c.hostMark = mark
		c.tick = m.MasterTicks()
		c.sync()
		m.RTC.nextSecond = 0
	}
}
