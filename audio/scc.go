package audio

import "go.one-one.info/pcm"

const SCCMasterDivider uint64 = 16

// SCC supplies the five-voice SCC/SCC+ digital sound path. Registers and
// phases keep running without a renderer.
type SCC struct {
	wave           [5][32]int8
	plus, enhanced bool
	voices         [5]sccVoice
	enabled, mode  byte
	last           uint64
	observe        func(masterTick uint64, register, value byte)
}

type sccVoice struct {
	period           uint16
	volume, position byte
	left             uint64 // chip clocks to the next waveform step
	renderer         *bandlimitedPCMRenderer
}

type SCCState struct {
	Wave               [5][32]int8
	Enhanced           bool
	Periods            [5]uint16
	Volumes, Positions [5]byte
	Enabled, Test      byte
}

func NewSCC() *SCC { return &SCC{} }

// NewSCCPlus creates the physical five-waveform chip, initially in its
// compatible register mode. Compatible channel-4 writes also update wave 5.
func NewSCCPlus() *SCC { return &SCC{plus: true} }

// SetEnhanced changes register decoding at a serialized bus boundary. It
// preserves the physical waveform cells, counters and accepted audio tail.
func (s *SCC) SetEnhanced(enabled bool, now uint64) {
	s.Advance(now)
	s.enhanced = s.plus && enabled
}

// State is a copy for serialized inspection; it grants no mutable storage.
func (s *SCC) State() SCCState {
	r := SCCState{Wave: s.wave, Enabled: s.enabled, Test: s.mode, Enhanced: s.enhanced}
	for i := range s.voices {
		v := &s.voices[i]
		r.Periods[i], r.Volumes[i], r.Positions[i] = v.period, v.volume, v.position
	}
	return r
}

// ObserveWrites is an optional machine-lane diagnostic, like the OPLL observer.
// The callback must not call back into the machine.
func (s *SCC) ObserveWrites(f func(uint64, byte, byte)) { s.observe = f }

func (s *SCC) Read(register byte, now uint64) byte {
	s.Advance(now)
	limit := byte(0x80)
	if s.enhanced {
		limit = 0xa0
	}
	if register < limit {
		return s.readWave(register>>5, register&31)
	}
	if s.plus && !s.enhanced && register >= 0xa0 && register < 0xc0 {
		return s.readWave(4, register&31)
	}
	if !s.plus && register >= 0xe0 {
		// On the K051649 the address decoder clocks the test latch on a read
		// as well as a write. The undriven MSX data bus is modeled as FFh.
		s.mode = 0xff
	}
	return 255
}

// Test reads expose the running address without rotating the stored bytes.
// The K051649 shares one RAM between channels 4 and 5. Its two test bits
// select which counter addresses that RAM, or leave it on the CPU address.
func (s *SCC) readWave(channel, index byte) byte {
	counter := channel
	rotate := s.mode&0x40 != 0
	if !s.plus && channel == 3 {
		switch s.mode >> 6 {
		case 1:
			counter = 4
		case 2:
			rotate = true
		case 3:
			rotate = false
		}
	}
	if rotate {
		index = (index + s.voices[counter].position) & 31
	}
	return byte(s.wave[channel][index])
}

func (s *SCC) Write(register, value byte, now uint64) {
	s.Advance(now)
	if s.observe != nil {
		s.observe(now, register, value)
	}
	limit := byte(0x80)
	if s.enhanced {
		limit = 0xa0
	}
	switch {
	case register < limit:
		if s.mode&0x40 != 0 || !s.plus && register >= 0x60 && s.mode&0x80 != 0 {
			return
		}
		s.wave[register>>5][register&31] = int8(value)
		if s.plus && !s.enhanced && register >= 0x60 {
			s.wave[4][register&31] = int8(value)
		}
	case register < limit+0x20:
		r := register & 15
		switch {
		case r < 10:
			v := &s.voices[r/2]
			if r&1 == 0 {
				v.period = v.period&0xf00 | uint16(value)
			} else {
				v.period = v.period&255 | uint16(value&15)<<8
			}
			if s.mode&0x20 != 0 {
				v.position, v.left = 0, uint64(s.effectivePeriod(v.period))+1
			}
		case r < 15:
			s.voices[r-10].volume = value & 15
		default:
			s.enabled = value & 31
		}
	case !s.plus && register >= 0xe0, s.plus && register >= 0xc0 && register < 0xe0:
		s.mode = value
	}
}

// The test register selects the counter stages, leaving the full frequency
// register intact. The low eight bits take priority over the high nibble.
func (s *SCC) effectivePeriod(period uint16) uint16 {
	if s.mode&2 != 0 {
		return period & 0xff
	}
	if s.mode&1 != 0 {
		return period >> 8
	}
	return period
}

func (s *SCC) sample(channel int) int16 {
	v := &s.voices[channel]
	if s.enabled&(1<<channel) == 0 || v.volume == 0 {
		return 0
	}
	// Normalize the complete five-voice device to one ideal full-scale source.
	// Fixed gain avoids callback-dependent peak limiting inside the SCC mix.
	wave := channel
	if !s.plus {
		wave = min(channel, 3)
	}
	return int16(int(s.wave[wave][v.position]) * int(v.volume) * 32767 / (5 * 128 * 15))
}

// Advance reconstructs the DAC signal from timed waveform transitions. Detached voices use
// quotient/remainder arithmetic rather than iterating over every chip clock.
func (s *SCC) Advance(now uint64) {
	if now <= s.last {
		return
	}
	for i := range s.voices {
		v := &s.voices[i]
		clock, clocks := s.last/SCCMasterDivider, now/SCCMasterDivider-s.last/SCCMasterDivider
		effective := s.effectivePeriod(v.period)
		period := uint64(effective) + 1
		if effective < 8 { // the digital counter holds phase zero at these periods
			at := s.last
			if clocks != 0 {
				edge := (clock + 1) * SCCMasterDivider
				if v.renderer != nil {
					v.renderer.integrate(edge-at, s.sample(i))
				}
				at = edge
				v.position, v.left = 0, period
			}
			if v.renderer != nil {
				v.renderer.integrate(now-at, s.sample(i))
			}
			continue
		}
		left := max(v.left, 1)
		if v.renderer == nil || s.enabled&(1<<i) == 0 || v.volume == 0 {
			if v.renderer != nil {
				v.renderer.integrate(now-s.last, 0)
			}
			if clocks >= left {
				clocks -= left
				v.position = (v.position + byte(1+clocks/period)) & 31
				left = period
				clocks %= period
			}
			v.left = left - clocks
			continue
		}
		at := s.last
		for clocks >= left {
			edge := (clock + left) * SCCMasterDivider
			v.renderer.integrate(edge-at, s.sample(i))
			v.position = (v.position + 1) & 31
			at, clock, clocks = edge, clock+left, clocks-left
			left = period
		}
		v.renderer.integrate(now-at, s.sample(i))
		v.left = left - clocks
	}
	s.last = now
}

func (s *SCC) attach(now uint64, rate uint32, capacity int) []pcm.Source {
	s.Advance(now)
	result := make([]pcm.Source, 0, len(s.voices))
	for i := range s.voices {
		r := newBandlimitedPCMRenderer(rate, capacity, 1)
		s.voices[i].renderer = r
		result = append(result, r.generator)
	}
	return result
}

func (s *SCC) detach() {
	for i := range s.voices {
		s.voices[i].renderer = nil
	}
}
