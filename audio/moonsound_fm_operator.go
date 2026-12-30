package audio

import sn "go.one-one.info/sn-go"

const (
	oplFMWaveSize    = 1024
	oplFMPhaseShift  = 32 - 10
	oplFMPhaseBits   = 19
	oplFMEnvelopeMax = 511 // 9-bit logarithmic attenuation, 0.1875 dB per step
	oplFMLogSign     = 1 << 15
	oplFMLogSilent   = 1 << 14
)

type oplFMPitch struct {
	number, block, keyScale int
	am, pm                  int
	frame                   uint32
}

type oplFMOperator struct {
	phase uint32
	level int
	keyOn bool
	stage opl4Envelope
}

func (o *oplFMOperator) key(on bool) bool {
	if on == o.keyOn {
		return false
	}
	o.keyOn = on
	if on {
		o.phase = 0
		if o.stage == opl4Off {
			o.level = oplFMEnvelopeMax
		}
		o.stage = opl4Attack
	} else if o.stage != opl4Off {
		o.stage = opl4Release
	}
	return on
}

var oplFMMultiples = [16]int{1, 2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 20, 24, 24, 30, 30}
var oplFMKeyLevels = [16]int{0, 24, 32, 37, 40, 42, 45, 46, 48, 50, 51, 52, 53, 54, 55, 56}

func (o *oplFMOperator) step(pitch oplFMPitch, mode, level, attackDecay, sustainRelease, wave byte, modulation oplFMSamples) (samples oplFMSamples) {
	o.advanceEnvelope(mode&0x20 != 0, attackDecay, sustainRelease, pitch.envelopeScale(mode), pitch.frame)
	phase := o.advancePhase(pitch, mode)
	if o.stage == opl4Off {
		return samples
	}
	attenuation := o.attenuation(pitch, mode, level)
	samples[0] = oplFMRender(wave, phase[0]+modulation[0], attenuation)
	if oplFMRateFactor == 2 {
		samples[oplFMMidpoint] = oplFMRender(wave, phase[oplFMMidpoint]+modulation[oplFMMidpoint], attenuation)
	}
	return samples
}

func (pitch oplFMPitch) envelopeScale(mode byte) int {
	if mode&0x10 == 0 {
		return pitch.keyScale >> 2
	}
	return pitch.keyScale
}

// Keep the raw phase separate from the ROM address supplied by feedback,
// modulation or the rhythm phase multiplexer.
func (o *oplFMOperator) advancePhase(pitch oplFMPitch, mode byte) (phase oplFMSamples) {
	number := pitch.number
	if mode&0x40 != 0 {
		// Truncate the magnitude of the signed offset. Preserve the 11th
		// bit when a positive excursion carries F-NUM above 1023.
		number += number * pitch.pm / 512
	}
	// The traced YM3812 phase generator applies BLOCK in its first
	// two shifters, discarding the fractional bit before MULT. The
	// multiplier's divide-by-two path can discard one more bit.
	base := (number << pitch.block) >> 1
	increment := uint32((base*oplFMMultiples[mode&15])>>1) << (32 - oplFMPhaseBits)
	o.phase += increment
	phase[0] = int(o.phase >> oplFMPhaseShift)
	if oplFMRateFactor == 2 {
		phase[oplFMMidpoint] = int((o.phase + increment/2) >> oplFMPhaseShift)
	}
	return phase
}

func (o *oplFMOperator) attenuation(pitch oplFMPitch, mode, level byte) int {
	// The measured log/exp ROM uses 256 attenuation units per octave.
	// TL occupies 6 bits at 32 units per step; EG has 8 units per step.
	attenuation := int(level&0x3f)*32 + o.level*8
	if keyScaleLevel := level >> 6; keyScaleLevel != 0 {
		base := max(0, oplFMKeyLevels[pitch.number>>6]-8*(7-pitch.block))
		attenuation += base * [...]int{0, 2, 1, 4}[keyScaleLevel] * 8
	}
	if mode&0x80 != 0 {
		attenuation += pitch.am * 8
	}
	return attenuation
}

func oplFMRender(wave byte, address, attenuation int) int {
	return oplFMOutput(oplFMWaves[wave][address&(oplFMWaveSize-1)], attenuation)
}

func (o *oplFMOperator) advanceEnvelope(hold bool, attackDecay, sustainRelease byte, scale int, frame uint32) {
	switch o.stage {
	case opl4Attack:
		rate := oplFMEnvelopeRate(attackDecay>>4, scale)
		if rate >= 60 {
			o.level = 0
		} else if step := oplFMEnvelopeIncrement(rate, frame); step != 0 {
			// The measured attack subtracts ceil((EG+1)/8), or the
			// equivalent one-quarter/one-half step at the fast rates.
			o.level = max(0, o.level-((o.level+1)*step+7)/8)
		}
		if o.level == 0 {
			o.stage = opl4Decay
		}
	case opl4Decay:
		target := int(sustainRelease>>4) * 16
		if sustainRelease>>4 == 15 {
			target = 496
		}
		// A live SL write can change the target behind the current level.
		// Decay only increases attenuation; the new target does not restore
		// a louder level that the envelope has already passed.
		if o.level < target {
			o.level = min(target, o.level+oplFMEnvelopeIncrement(oplFMEnvelopeRate(attackDecay&15, scale), frame))
		}
		if o.level >= target {
			o.stage = opl4Sustain
		}
	case opl4Sustain, opl4Release:
		if o.stage == opl4Release || !hold {
			o.level += oplFMEnvelopeIncrement(oplFMEnvelopeRate(sustainRelease&15, scale), frame)
			if o.level >= oplFMEnvelopeMax {
				o.stage, o.level = opl4Off, oplFMEnvelopeMax
			}
		}
	}
}

func oplFMEnvelopeRate(rate byte, scale int) int {
	if rate == 0 {
		return 0
	}
	return min(63, int(rate)*4+scale)
}

// Measurements of the YMF262 digital output show alternating full and
// half step intervals at slow rates, and alternating step heights at fast
// rates. Use the common native scan count as the divider's phase reference.
// The measured cyclic patterns do not establish its absolute reset phase.
func oplFMEnvelopeIncrement(rate int, frame uint32) int {
	base := rate >> 2
	if base == 0 {
		return 0
	}
	if base >= 15 {
		return 4
	}
	// The fast rates double the step in two, four or six of eight
	// slots. At slow rates the same mask enables extra odd slots.
	extra := [...]uint8{0, 0xc0, 0xcc, 0xfc}[rate&3]
	if base <= 12 {
		shift := uint(12 - base)
		if frame&((1<<shift)-1) != 0 {
			return 0
		}
		position := frame >> shift & 7
		if position&1 == 0 || extra&(1<<position) != 0 {
			return 1
		}
		return 0
	}
	step := 1 << (base - 13)
	if extra&(1<<(frame&7)) != 0 {
		step *= 2
	}
	return step
}

// The logarithmic sine and exponential ROMs were recovered from decapped
// YM3812/YMF262 dies (Niemitalo and Gambrell). A 256-entry quarter uses
// the midpoint of each phase interval; the exponential table supplies
// the fractional octave. Hardware measurements give +4084 / -4085 at TL=0.
var oplFMExp = func() (table [256]int) {
	for i := range table {
		table[i] = int(sn.FloatRound((sn.FloatExp2(float64(i)/256) - 1) * 1024))
	}
	return
}()

func oplFMOutput(wave uint16, attenuation int) int {
	if wave == oplFMLogSilent {
		return 0
	}
	log := int(wave&^oplFMLogSign) + attenuation
	magnitude := (1024 + oplFMExp[255-(log&255)]) * 2 >> uint(log>>8)
	if wave&oplFMLogSign != 0 {
		return ^magnitude
	}
	return magnitude
}

var oplFMWaves = func() (waves [8][oplFMWaveSize]uint16) {
	const half = oplFMWaveSize / 2
	const quarter = oplFMWaveSize / 4
	var logSine [quarter]uint16
	for i := range logSine {
		angle := sn.Pi * (float64(i) + 0.5) / half
		logSine[i] = uint16(sn.FloatRound(-256 * sn.FloatLog2(sn.FloatSin(angle))))
	}
	var sine [oplFMWaveSize]uint16
	for i := range sine {
		phase := i & (quarter - 1)
		if i&quarter != 0 {
			phase ^= quarter - 1
		}
		sine[i] = logSine[phase]
		if i&half != 0 {
			sine[i] |= oplFMLogSign
		}
	}
	for i, value := range sine {
		waves[0][i], waves[2][i] = value, value&^oplFMLogSign
		waves[1][i], waves[3][i], waves[4][i], waves[5][i] = oplFMLogSilent, oplFMLogSilent, oplFMLogSilent, oplFMLogSilent
		if i >= half {
			waves[6][i] = oplFMLogSign
		} else {
			waves[1][i] = value
			double := sine[i*2]
			waves[4][i], waves[5][i] = double, double&^oplFMLogSign
		}
		if i%half < quarter {
			waves[3][i] = value &^ oplFMLogSign
		}
		// Measured YMF262 WS=7: amplitude halves every 32 phase steps.
		level, sign := i, uint16(0)
		if i >= half {
			level = oplFMWaveSize - 1 - i
			sign = oplFMLogSign
		}
		waves[7][i] = sign | uint16(level*8)
	}
	return
}()
