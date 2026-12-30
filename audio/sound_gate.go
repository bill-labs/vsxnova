package audio

import (
	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/pcm"
)

// soundGate resamples the board's common MUTE wire on the same frame grid as
// the sound sources. Even several mute pulses inside one output frame retain
// their duty cycle; changing mute never retrospectively discards a partial frame.
type soundGate struct {
	last, phase, frames uint64
	accumulator         uint64
	source              *pcm.Generator
}

func (g *soundGate) apply(samples []float64, scratch []int16) {
	g.source.Receive(scratch, len(samples))
	for i, gain := range scratch {
		samples[i] *= float64(gain) / 32767
	}
}

func (g *soundGate) advance(now uint64, enabled bool) {
	if now <= g.last {
		return
	}
	remaining := (now - g.last) * uint64(g.source.Rate()) * masterclock.Denominator
	for remaining != 0 {
		span := min(remaining, masterclock.Numerator-g.phase)
		if enabled {
			g.accumulator += span * 32767
		}
		g.phase += span
		remaining -= span
		if g.phase == masterclock.Numerator {
			g.frames++
			g.source.AddSample(g.frames, int16(g.accumulator/masterclock.Numerator))
			g.phase, g.accumulator = 0, 0
		}
	}
	g.last = now
}
