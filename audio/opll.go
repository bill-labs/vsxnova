package audio

import "go.one-one.info/emulation/ym2413"

// opll clocks YM2413 from the absolute master timeline. The optional PCM
// renderer can be replaced without resetting operator or envelope state.
type opll struct {
	chip ym2413.Chip
	tick uint64
	pcm  fmPCM
}

func (o *opll) advance(now uint64) {
	for o.tick < now {
		// Bound each span by the next native sample edge. This also bounds
		// the intermediate product in the output-rate conversion.
		span := min(now-o.tick, ym2413.MasterTicksPerSample-o.tick%ym2413.MasterTicksPerSample)
		o.pcm.advance(o.tick, o.tick+span)
		o.tick += span
		if o.tick%ym2413.MasterTicksPerSample == 0 {
			o.pcm.push([2]int16{o.chip.Step()})
		}
	}
}

func (o *opll) attach(now uint64, rate uint32, capacity int) *nativePCMOutput {
	o.advance(now)
	return o.pcm.attach(nativePCMClock{1, ym2413.MasterTicksPerSample}, rate, capacity, true)
}
