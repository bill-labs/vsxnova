package audio

import (
	"go.one-one.info/vsxnova/internal/ymfm"
)

const OPMAvailable = ymfm.Available

// OPM clocks the SFG module's YM2151 or YM2164 from the MSX master clock.
type OPM struct {
	chip    ymfm.OPM
	address byte
	tick    uint64
	pcm     fmPCM
	samples [512][2]int16
}

func (s *Sound) EnableOPM(opp bool) *OPM {
	s.opm = &OPM{chip: ymfm.NewOPM(opp), pcm: fmPCM{disabled: s.outputDisabled}}
	return s.opm
}

func (o *OPM) Status(tick uint64) byte {
	o.advance(tick)
	return o.chip.Status()
}

func (o *OPM) IRQ(tick uint64) bool {
	if o.NextEvent() <= tick {
		o.advance(tick)
	}
	return o.chip.IRQ()
}

func (o *OPM) NextEvent() uint64 { return o.chip.Deadline() }

func (o *OPM) WriteAddress(value byte) { o.address = value }

// WriteData reports a change to timer scheduling or the interrupt line.
func (o *OPM) WriteData(value byte, tick uint64) bool {
	o.advance(tick)
	o.chip.Write(o.address, value)
	return o.address == 0x14
}

func (o *OPM) advance(tick uint64) {
	for o.tick < tick {
		nextSample := o.tick + ymfm.OPMSampleTicks - o.tick%ymfm.OPMSampleTicks
		end := min(tick, nextSample+(uint64(len(o.samples))-1)*ymfm.OPMSampleTicks)
		count := o.chip.Advance(end, o.samples[:])
		if o.pcm.output == nil {
			if !o.pcm.disabled {
				for _, sample := range o.samples[:count] {
					o.pcm.push(opmDACSample(sample))
				}
			}
			o.tick = end
			continue
		}
		for _, sample := range o.samples[:count] {
			o.pcm.advance(o.tick, nextSample)
			o.tick = nextSample
			o.pcm.push(opmDACSample(sample))
			nextSample += ymfm.OPMSampleTicks
		}
		o.pcm.advance(o.tick, end)
		o.tick = end
	}
}

func (o *OPM) attach(tick uint64, rate uint32, capacity int) *nativePCMOutput {
	o.advance(tick)
	return o.pcm.attach(nativePCMClock{1, ymfm.OPMSampleTicks}, rate, capacity, false)
}

func opmDACSample(sample [2]int16) [2]int16 {
	return [2]int16{
		yamahaFloatingDACSample(int(sample[0])),
		yamahaFloatingDACSample(int(sample[1])),
	}
}
