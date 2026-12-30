package audio

// The SN76489AN on the Musical Memory Mapper divides ColorBurst by 16
// before clocking the counters. ColorBurst is itself master clock / 16.
const sn76489CounterTicks = 16 * 16

// Each voice takes up to a quarter of full scale, with 2 dB per step.
var sn76489Levels = [16]int16{8191, 6507, 5168, 4105, 3261, 2590, 2058, 1634,
	1298, 1031, 819, 651, 517, 410, 326, 0}

type sn76489Tone struct {
	period uint16
	next   uint64
	high   bool
}

type sn76489 struct {
	tones       [3]sn76489Tone
	attenuation [4]byte
	latch       byte
	noise       byte
	shift       uint16
	noiseNext   uint64
	tick        uint64
	output      *bandlimitedPCMRenderer
}

func (s *Sound) EnableSN76489() {
	if s.sn76489 == nil {
		chip := &sn76489{attenuation: [4]byte{15, 15, 15, 15}}
		for i := range chip.tones {
			chip.tones[i].next = sn76489CounterTicks
		}
		chip.resetNoise()
		s.sn76489 = chip
	}
}

func (s *Sound) WriteSN76489(value byte, tick uint64) {
	// This write-only expansion has no guest-visible state beyond its sound.
	if s.sn76489 != nil && !s.outputDisabled {
		s.sn76489.write(value, tick)
	}
}

func (c *sn76489) write(value byte, tick uint64) {
	c.advance(tick)
	latch := value&0x80 != 0
	if latch {
		c.latch = value >> 4 & 7
	}
	channel := c.latch >> 1
	switch {
	case c.latch&1 != 0:
		c.attenuation[channel] = value & 15
	case channel == 3:
		c.noise = value & 7
		c.resetNoise()
	case latch:
		tone := &c.tones[channel]
		tone.period = tone.period&0x3f0 | uint16(value&15)
	default:
		tone := &c.tones[channel]
		tone.period = tone.period&15 | uint16(value&0x3f)<<4
	}
}

func (c *sn76489) noisePeriod() uint64 {
	return (uint64(32) << (c.noise & 3)) * sn76489CounterTicks
}

func (c *sn76489) resetNoise() {
	c.shift = 1 << 14
	c.noiseNext = c.tick - c.tick%sn76489CounterTicks + c.noisePeriod()
}

func (c *sn76489) shiftNoise() {
	// The discrete TI part uses 15 bits with white-noise taps at 0 and 1.
	feedback := c.shift & 1
	if c.noise&4 != 0 {
		feedback ^= c.shift >> 1 & 1
	}
	c.shift = c.shift>>1 | feedback<<14
}

func (c *sn76489) level() int16 {
	noise := sn76489Levels[c.attenuation[3]]
	if c.shift&1 == 0 {
		noise = -noise
	}
	mix := noise
	for i, tone := range c.tones {
		level := sn76489Levels[c.attenuation[i]]
		if !tone.high {
			level = -level
		}
		mix += level
	}
	return mix
}

func (c *sn76489) advance(tick uint64) {
	for c.tick < tick {
		next := min(tick, c.tones[0].next, c.tones[1].next, c.tones[2].next)
		toneNoise := c.noise&3 == 3
		if !toneNoise {
			next = min(next, c.noiseNext)
		}
		if c.output != nil {
			c.output.integrate(next-c.tick, c.level())
		}
		c.tick = next
		for i := range c.tones {
			tone := &c.tones[i]
			if tone.next == next {
				tone.high = !tone.high
				// Zero reload wraps the discrete chip's 10-bit down counter.
				period := uint64(tone.period)
				if period == 0 {
					period = 1024
				}
				tone.next += period * sn76489CounterTicks
				if toneNoise && i == 2 && tone.high {
					c.shiftNoise()
				}
			}
		}
		if !toneNoise && c.noiseNext == next {
			c.shiftNoise()
			c.noiseNext += c.noisePeriod()
		}
	}
}
