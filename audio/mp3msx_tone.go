package audio

import sn "go.one-one.info/sn-go"

// Philips TDA8425, tables 7–8 and fig. 17. Approximate the curves
// with first-order shelves at their half-gain points in dB.
type mp3Tone struct {
	bass, treble mp3Shelf
}

type mp3Shelf struct {
	db         int
	step, gain float64
	state      [2]float64
}

func (t *mp3Tone) configure(rate uint32, m *mp3Mixer) {
	if m.regs[8]&0x20 != 0 {
		*t = mp3Tone{}
		return
	}
	t.bass.set(rate, 350, 3*(clampToneCode(m.regs[2], 11)-6), false)
	t.treble.set(rate, 4000, 3*(clampToneCode(m.regs[3], 10)-6), true)
}

func clampToneCode(value byte, limit int) int {
	return min(limit, max(2, int(value&15)))
}

func (s *mp3Shelf) set(rate uint32, hz float64, db int, treble bool) {
	if db == s.db {
		return
	}
	if db == 0 {
		*s = mp3Shelf{}
		return
	}
	s.db = db
	s.gain = sn.FloatPow(10, float64(db)/20)
	// Prewarp the midpoint for the bilinear transform. The bass pole
	// moves down with boost, the treble pole moves up.
	pole := sn.FloatTan(sn.Pi * min(hz/float64(rate), 0.49))
	if treble {
		pole *= sn.FloatSqrt(s.gain)
	} else {
		pole /= sn.FloatSqrt(s.gain)
	}
	s.step = pole / (1 + pole)
}

func (s *mp3Shelf) low(channel int, input float64) float64 {
	state := s.state[channel]
	low := state + s.step*(input-state)
	s.state[channel] = 2*low - state
	if input == 0 && sn.FloatAbs(s.state[channel]) < 1e-8 {
		s.state[channel] = 0
	}
	return low
}

func (t *mp3Tone) active() bool {
	return t.bass.db != 0 || t.treble.db != 0
}

func (t *mp3Tone) pending() bool {
	return t.bass.state != [2]float64{} || t.treble.state != [2]float64{}
}

func (t *mp3Tone) process(sample [2]float32) [2]float32 {
	for ch, v := range sample {
		x := float64(v)
		if t.bass.db != 0 {
			x += (t.bass.gain - 1) * t.bass.low(ch, x)
		}
		if t.treble.db != 0 {
			x += (t.treble.gain - 1) * (x - t.treble.low(ch, x))
		}
		sample[ch] = float32(x)
	}
	return sample
}
