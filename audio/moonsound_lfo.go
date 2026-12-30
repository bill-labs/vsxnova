package audio

import sn "go.one-one.info/sn-go"

const opl4PitchUnity = 1 << 20

// All eight frequencies in the YMF278B manual round to multiples of
// 44100 / 2^18 Hz. Align the 18-bit phase with the top of the uint32.
var opl4LFOIncrement = [8]uint32{1, 12, 19, 25, 31, 35, 37, 42}

var opl4Vibrato = func() (ratios [8][256]uint32) {
	// The positive depths in cents match 1200*log2(1 + offset/1024).
	// Keep the triangular sweep symmetric in cents around the base note.
	for depth, offset := range [...]int{0, 2, 3, 4, 6, 12, 24, 48} {
		peak := 1 + float64(offset)/1024
		for phase := range ratios[depth] {
			height := min(phase%128, 128-phase%128)
			if phase >= 128 {
				height = -height
			}
			ratios[depth][phase] = uint32(sn.FloatRound(opl4PitchUnity * sn.FloatPow(peak, float64(height)/64)))
		}
	}
	return
}()

// Convert the documented millidecibel depths to fractional attenuation
// per triangle step. The peak is reached at phase 128.
var opl4TremoloStep = func() (steps [8]int64) {
	for i, depth := range [...]int64{0, 1781, 2906, 3656, 4406, 5906, 7406, 11910} {
		steps[i] = depth * opl4LevelUnit / (375 * 128)
	}
	return
}()

func (v *opl4Voice) modulate(key, lfo, am byte) (step uint32, attenuation int64) {
	step = v.step
	if key&0x20 != 0 {
		return step, 0
	}
	v.advanceLFO(lfo)
	phase := int(v.lfoPhase >> 24)
	if depth := lfo & 7; depth != 0 {
		product := uint64(step) * uint64(opl4Vibrato[depth][phase])
		step = uint32((product + opl4PitchUnity/2) / opl4PitchUnity)
	}
	return step, opl4TremoloStep[am&7] * int64(min(phase, 256-phase))
}

func (v *opl4Voice) advanceLFO(lfo byte) {
	v.lfoPhase += opl4LFOIncrement[lfo>>3&7] << (32 - 18)
}
