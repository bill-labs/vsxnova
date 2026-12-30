package audio

import sn "go.one-one.info/sn-go"

const (
	opl4LevelUnit = 1 << 40 // one 0.375 dB step, precise even for 89-second decays
	opl4Silent    = 256 * opl4LevelUnit
)

type opl4Envelope byte

const (
	opl4Off opl4Envelope = iota
	opl4Attack
	opl4Decay
	opl4Sustain
	opl4Release
)

type opl4Voice struct {
	format          byte
	start           uint32
	loop, length    uint32
	position        uint64
	step, lfoPhase  uint32
	stage           opl4Envelope
	envelope, level int64
	attackProgress  int64
}

var opl4Gain = func() [257]int {
	var gain [257]int
	for i := range 256 {
		gain[i] = int(sn.FloatRound(32768 * sn.FloatPow(10, -0.375*float64(i)/20)))
	}
	return gain
}()

// Attenuation of the left output for each PAN value, in 0.375 dB steps.
var opl4Pan = [16]int{0, 8, 16, 24, 32, 40, 48, 256, 256}

func opl4WaveAttenuate(sample int, level int64) int {
	index := int(level / opl4LevelUnit)
	if index >= len(opl4Gain)-1 {
		return 0
	}
	// Preserve the fractional envelope between adjacent 0.375 dB entries.
	// Integer gain settings still use the table exactly.
	// Use 32 fractional bits here to leave room for a signed 16-bit sample.
	gain := int64(opl4Gain[index]) << 32
	gain += int64(opl4Gain[index+1]-opl4Gain[index]) * ((level % opl4LevelUnit) >> 8)
	return int(int64(sample) * gain / (32768 << 32))
}

func (v *opl4Voice) moveLevel(target int64) {
	target *= opl4LevelUnit
	// Full-scale interpolation takes about 78.2 ms up or 156.4 ms down.
	if v.level > target {
		v.level = max(target, v.level-127*opl4LevelUnit*10_000/(opl4Rate*782))
	} else {
		v.level = min(target, v.level+127*opl4LevelUnit*10_000/(opl4Rate*1564))
	}
}

func opl4EffectiveRate(rate, pitch, correction byte) int {
	if rate == 0 {
		return 0
	}
	if rate == 15 {
		return 63
	}
	scaling := 0
	if correction != 15 {
		scaling = 2*(int(int8(pitch)>>4)+int(correction)) + int((pitch>>2)&1)
	}
	return max(0, min(63, 4*int(rate)+scaling))
}

type opl4EnvelopeRate struct {
	attack, decay int64
	// Attenuation at 1/256 intervals of the attack, in 1/256 level units.
	curve [257]int32
}

var opl4EnvelopeRates = func() [64]opl4EnvelopeRate {
	// Yamaha YMF278B Application Manual, pp. 24–25. Each row gives
	// attack 0–100%, attack 10–90%, and decay 0–100% in 10 µs units.
	// The shortest attacks and decays deviate from the nominal halving
	// of time every four rates.
	times := [64]struct{ attack, rise, decay int64 }{
		4: {622295, 371519, 8916463}, {497837, 297220, 7133175},
		{414866, 247683, 5944313}, {355601, 212299, 5095125},
		{311147, 185760, 4458231}, {248921, 148600, 3566590},
		{207433, 123841, 2972159}, {177800, 106150, 2547565},
		{155574, 92880, 2229116}, {124463, 74308, 1783297},
		{103719, 61923, 1486082}, {88902, 53075, 1273782},
		{77787, 46440, 1114558}, {62231, 37156, 891651},
		{51859, 30961, 743043}, {44454, 26540, 636893},
		{38893, 23220, 557279}, {31116, 18580, 445828},
		{25932, 15483, 371524}, {22227, 13270, 318449},
		{19447, 11610, 278639}, {15560, 9293, 222916},
		{12966, 7741, 185764}, {11116, 6635, 159220},
		{9723, 5805, 139320}, {7782, 4649, 111460},
		{6485, 3873, 92884}, {5560, 3320, 79615},
		{4862, 2902, 69660}, {3891, 2327, 55732},
		{3243, 1937, 46444}, {2780, 1660, 39810},
		{2431, 1451, 34830}, {1946, 1166, 27868},
		{1624, 970, 23224}, {1392, 830, 19905},
		{1215, 726, 17415}, {975, 585, 13937},
		{812, 485, 11615}, {698, 417, 9955},
		{608, 363, 8707}, {490, 295, 6971},
		{408, 245, 5810}, {349, 209, 4980},
		{304, 181, 4354}, {249, 145, 3483},
		{213, 122, 2902}, {190, 109, 2490},
		{172, 95, 2177}, {141, 77, 1741},
		{118, 63, 1451}, {104, 54, 1243},
		{91, 50, 1008}, {73, 36, 871},
		{59, 27, 723}, {50, 27, 621},
		{45, 23, 544}, {45, 23, 544}, {45, 23, 544}, {0, 0, 544},
	}
	step := func(duration int64) int64 {
		frames := (duration*opl4Rate + 50_000) / 100_000
		return (opl4Silent + frames - 1) / frames
	}
	var rates [64]opl4EnvelopeRate
	for i := 4; i < len(rates); i++ {
		timing := times[i]
		rate := &rates[i]
		rate.decay = step(timing.decay)
		if timing.attack == 0 {
			rate.attack = opl4Silent
			continue
		}
		rate.attack = step(timing.attack)
		// Approximate the curved attack in dB. Fit the exponential to
		// the specified 10–90% amplitude interval, then join the last
		// 10% to the specified full-scale endpoint.
		at90 := -20 * sn.FloatLog10(0.9)
		slope := sn.FloatLog(20/at90) * float64(timing.attack) / float64(timing.rise)
		end := sn.FloatLog(96/at90) / slope
		for j := range rate.curve {
			x := float64(j) / 256
			db := 96 * sn.FloatExp(-slope*x)
			if x > end {
				db = at90 * (1 - x) / (1 - end)
			}
			rate.curve[j] = int32(sn.FloatRound(db * 256 / 0.375))
		}
	}
	return rates
}()

func (v *opl4Voice) advanceAttack(rate int) {
	timing := &opl4EnvelopeRates[rate]
	if timing.attack == 0 {
		return
	}
	v.attackProgress += timing.attack
	if v.attackProgress >= opl4Silent {
		v.envelope, v.stage = 0, opl4Decay
		return
	}
	index := v.attackProgress / opl4LevelUnit
	fraction := v.attackProgress % opl4LevelUnit
	a, b := timing.curve[index], timing.curve[index+1]
	level := int64(a)<<32 + (int64(b-a)*fraction)>>8
	// A live AR change must never reverse the attack.
	v.envelope = min(v.envelope, level)
}

func (v *opl4Voice) stepEnvelope(key, pitch, attackDecay, sustain, release byte) {
	var rate byte
	switch v.stage {
	case opl4Attack:
		rate = attackDecay >> 4
	case opl4Decay:
		rate = attackDecay & 15
	case opl4Sustain:
		rate = sustain & 15
	case opl4Release:
		rate = release & 15
	}
	effective := opl4EffectiveRate(rate, pitch, release>>4)
	if v.stage == opl4Attack {
		v.advanceAttack(effective)
		return
	}
	const reverbLevel = 48 * opl4LevelUnit
	step := opl4EnvelopeRates[effective].decay
	if key&0x40 != 0 {
		// Yamaha p. 18: 256 frames to -12 dB, then 96 frames
		// to -48 dB and 64 frames per remaining 24 dB.
		if v.envelope < 32*opl4LevelUnit {
			v.envelope = min(32*opl4LevelUnit, v.envelope+opl4LevelUnit/8)
		} else {
			v.envelope += opl4LevelUnit
		}
	} else if pitch&0x08 != 0 && v.envelope >= reverbLevel {
		// The REV bit substitutes rate 5 from -18 dB onward.
		v.envelope += opl4EnvelopeRates[5].decay
	} else {
		if pitch&0x08 != 0 {
			step = min(step, reverbLevel-v.envelope)
		}
		if v.stage == opl4Decay {
			target := int64(sustain>>4) * 8
			if target == 120 {
				target = 248
			}
			target *= opl4LevelUnit
			if v.envelope < target {
				v.envelope = min(target, v.envelope+step)
			}
			if v.envelope >= target {
				v.stage = opl4Sustain
			}
		} else {
			v.envelope += step
		}
	}
	if v.envelope >= opl4Silent {
		v.envelope, v.stage = opl4Silent, opl4Off
	}
}

func (v *opl4Voice) sample(m *moonSound, step uint32) int {
	index := uint32(v.position >> opl4PhaseBits)
	if index >= v.length {
		// A new header can make an already playing position out of range.
		index = v.loop
	}
	next := index + 1
	if next == v.length {
		next = v.loop
	}
	current, following := v.decode(m, index), v.decode(m, next)
	const fractionMask = 1<<opl4PhaseBits - 1
	fraction := int(v.position & fractionMask)
	sample := current + int(int64(following-current)*int64(fraction)>>opl4PhaseBits)
	v.position = uint64(index)<<opl4PhaseBits | uint64(fraction)
	v.position += uint64(step)
	end := uint64(v.length) << opl4PhaseBits
	if v.position >= end {
		loop := uint64(v.loop) << opl4PhaseBits
		v.position = loop + (v.position-end)%(end-loop)
	}
	return sample
}

func (v *opl4Voice) decode(m *moonSound, index uint32) int {
	switch v.format {
	case 0:
		return int(int8(m.readMemory(v.start+index))) << 8
	case 1:
		address := v.start + index/2*3
		middle := uint16(m.readMemory(address + 1))
		if index&1 == 0 {
			return int(int16(uint16(m.readMemory(address))<<8 | (middle&15)<<4))
		}
		return int(int16(uint16(m.readMemory(address+2))<<8 | middle&0xf0))
	case 2:
		address := v.start + index*2
		return int(int16(uint16(m.readMemory(address))<<8 | uint16(m.readMemory(address+1))))
	default:
		return 0
	}
}
