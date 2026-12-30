package audio

import sn "go.one-one.info/sn-go"

const (
	pt2322ToneDefeat = 1 << 1
	pt2322Mute       = 1 << 3
)

// One PT2322 has six input trims, a common decimal-coded attenuation and
// functions shared by its two tone-control paths. Darky sums its six outputs
// to one stereo side (Darky manual Rev 2.0, pp. 6, 10 and 17).
type pt2322Settings struct {
	trim     [6]byte
	function byte
	tone     [3]byte
	master   byte // attenuation in dB, 0..79
}

func defaultDarkyMixers() [2]pt2322Settings {
	// The native Paxanga Soft DARKYCFG 0.64 embeds these two pan profiles.
	// Use maximum master volume and neutral tone until the factory EEPROM
	// preset can be measured. Code 7 is the neutral tone setting.
	return [2]pt2322Settings{
		{trim: [6]byte{1, 8, 15, 1, 8, 15}, tone: [3]byte{7, 7, 7}},
		{trim: [6]byte{15, 8, 1, 15, 8, 1}, tone: [3]byte{7, 7, 7}},
	}
}

func (p *pt2322Settings) write(register, value byte) {
	switch register {
	case 0, 1, 2, 3, 4, 5:
		p.trim[register] = value & 15
	case 6:
		p.function = value & 0x0e
	case 7, 8, 9:
		p.tone[register-7] = value & 15
	case 10:
		// The chip specifies decimal ones 0..9 and tens 0..7.
		// Codes outside the valid decimal range are undefined by Darky.
		if value&15 <= 9 {
			p.master = (value>>4)*10 + (value & 15)
		}
	case 11:
		if value <= 63 {
			p.master = value
		}
	}
}

func (p *pt2322Settings) read(register byte) byte {
	switch register {
	case 0, 1, 2, 3, 4, 5:
		return p.trim[register]
	case 6:
		return p.function
	case 7, 8, 9:
		return p.tone[register-7]
	case 10:
		return (p.master/10)<<4 | p.master%10
	case 11:
		return min(p.master, 63)
	}
	return 0xff
}

// PT2322 V1.4 p. 10: negative gain is 0..7, positive gain is 8..15.
// Both 7 and 15 select flat response.
func pt2322ToneDB(code byte) float64 {
	if code < 8 {
		return float64(int(code)-7) * 2
	}
	return float64(15-code) * 2
}

// Trim and master attenuation are expressed in amplitude dB, not power dB.
var pt2322Gain = func() [95]float64 {
	var gains [95]float64
	for db := range gains {
		gains[db] = sn.FloatPow(10, -float64(db)/20)
	}
	return gains
}()

// The fitted band centers and shapes come from the manufacturer's measured
// frequency curves (PT2322 V1.4, p. 15). Bass and middle are peaking filters;
// treble is a broad high shelf. The Darky PCB's exact RC values are unknown.
const (
	pt2322BassHz      = 92.0
	pt2322BassQ       = 0.61
	pt2322MiddleHz    = 1064.0
	pt2322MiddleQ     = 0.53
	pt2322TrebleHz    = 2635.0
	pt2322TrebleSlope = 0.50
)

type pt2322Biquad struct {
	b0, b1, b2, a1, a2 float64
	active             bool
}

func pt2322Normalize(b0, b1, b2, a0, a1, a2 float64) pt2322Biquad {
	return pt2322Biquad{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: a1 / a0, a2: a2 / a0, active: true}
}

func pt2322Peak(rate uint32, db, hz, q float64) pt2322Biquad {
	if db == 0 {
		return pt2322Biquad{}
	}
	a := sn.FloatPow(10, db/40)
	sin, cos := sn.FloatSinCos(2 * sn.Pi * hz / float64(rate))
	alpha := sin / (2 * q)
	return pt2322Normalize(1+alpha*a, -2*cos, 1-alpha*a,
		1+alpha/a, -2*cos, 1-alpha/a)
}

func pt2322Shelf(rate uint32, db float64) pt2322Biquad {
	if db == 0 {
		return pt2322Biquad{}
	}
	a := sn.FloatPow(10, db/40)
	sin, cos := sn.FloatSinCos(2 * sn.Pi * pt2322TrebleHz / float64(rate))
	alpha := sin / 2 * sn.FloatSqrt((a+1/a)*(1/pt2322TrebleSlope-1)+2)
	beta := 2 * sn.FloatSqrt(a) * alpha
	return pt2322Normalize(
		a*((a+1)+(a-1)*cos+beta),
		-2*a*((a-1)+(a+1)*cos),
		a*((a+1)+(a-1)*cos-beta),
		(a+1)-(a-1)*cos+beta,
		2*((a-1)-(a+1)*cos),
		(a+1)-(a-1)*cos-beta,
	)
}

// Direct form I retains recent input and output samples when coefficients
// change. An inactive band bypasses without floating-point filter work.
type pt2322Filter struct {
	x1, x2, y1, y2 float64
}

func (f *pt2322Filter) process(c pt2322Biquad, input float64) float64 {
	if !c.active {
		return input
	}
	out := c.b0*input + c.b1*f.x1 + c.b2*f.x2 - c.a1*f.y1 - c.a2*f.y2
	// Prevent denormal tails and let a settled idle signal become exactly 0.
	if input == 0 && sn.FloatAbs(out) < 1e-8 {
		out = 0
	}
	f.x1, f.x2 = input, f.x1
	f.y1, f.y2 = out, f.y1
	return out
}

// Only the FL/FR paths of a PT2322 have tone control (datasheet p. 2).
// Darky maps logical channels 1 and 2 to these inputs in this model.
type pt2322Output struct {
	gain       [6]float64
	masterGain float64
	trim       [6]float64
	tone       [3]pt2322Biquad
	toneDB     [3]float64
	filter     [2][3]pt2322Filter
	toneActive bool
}

func (p *pt2322Output) configure(settings pt2322Settings, rate uint32, gain float64) {
	p.masterGain = gain * pt2322Gain[settings.master]
	if settings.function&pt2322Mute != 0 {
		p.masterGain = 0
	}
	for voice, attenuation := range settings.trim {
		p.trim[voice] = pt2322Gain[attenuation]
		p.gain[voice] = p.masterGain * p.trim[voice]
	}
	var db [3]float64
	if p.masterGain != 0 && settings.function&pt2322ToneDefeat == 0 {
		for i, code := range settings.tone {
			db[i] = pt2322ToneDB(code)
		}
	}
	if db == p.toneDB {
		return
	}
	// Recalculate only the changed tone bands, even during a stream of
	// master-volume and pan commands.
	for i, value := range db {
		if value == p.toneDB[i] {
			continue
		}
		switch i {
		case 0:
			p.tone[i] = pt2322Peak(rate, value, pt2322BassHz, pt2322BassQ)
		case 1:
			p.tone[i] = pt2322Peak(rate, value, pt2322MiddleHz, pt2322MiddleQ)
		case 2:
			p.tone[i] = pt2322Shelf(rate, value)
		}
		if !p.tone[i].active {
			for voice := range p.filter {
				p.filter[voice][i] = pt2322Filter{}
			}
		}
	}
	p.toneDB = db
	p.toneActive = db != [3]float64{}
}

func (p *pt2322Output) toneSample(voice int, input float64) float64 {
	if !p.toneActive {
		return input * p.gain[voice]
	}
	input *= p.masterGain
	for i, coeff := range p.tone {
		input = p.filter[voice][i].process(coeff, input)
	}
	return input * p.trim[voice]
}
