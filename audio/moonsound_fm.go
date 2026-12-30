package audio

const oplFMChannels = 9
const oplFMMidpoint = oplFMRateFactor - 1

// oplFM models Y8950 and the FM section of YMF278B. Each register bank
// contains nine channels and their two operators. In OPL3 mode the first
// three channels in each bank can each take the operators from a second
// channel.
type oplFM struct {
	regs             [2][256]byte
	channels         [2][oplFMChannels]oplFMChannel
	timers           oplFMTimers
	address          uint16
	frame            uint32
	amPhase          uint8
	noise            uint32
	dualBank         bool
	hhPhase, tcPhase oplFMSamples
}

type oplFMChannel struct {
	operators [2]oplFMOperator
	feedback  [2]oplFMSamples
}

// The first sample is on the native edge. The 2× renderer also evaluates
// the midpoint after that edge, with the same register and envelope state.
type oplFMSamples [oplFMRateFactor]int

func (s oplFMSamples) add(other oplFMSamples) oplFMSamples {
	s[0] += other[0]
	if oplFMRateFactor == 2 {
		s[oplFMMidpoint] += other[oplFMMidpoint]
	}
	return s
}

var oplFMOffsets = [oplFMChannels]byte{0, 1, 2, 8, 9, 10, 16, 17, 18}

func (f *oplFM) opl3() bool       { return f.regs[1][5]&1 != 0 }
func (f *oplFM) pcmEnabled() bool { return f.regs[1][5]&2 != 0 }

func (f *oplFM) selectRegister(port, value byte) {
	f.address = uint16(value)
	if port == 0xc6 {
		f.address |= 0x100
	}
}

func (f *oplFM) write(value byte, tick uint64) {
	bank, reg := int(f.address>>8), byte(f.address)
	if f.address >= 2 && f.address <= 4 {
		f.timers.write(reg, value, tick)
		return
	}
	if bank != 0 && !f.opl3() && reg != 5 {
		return
	}
	f.regs[bank][reg] = value
	switch {
	case f.address == 0x104 || f.address == 0x105 || f.address == 0xbd || reg >= 0xb0 && reg <= 0xb8:
		f.updateKeys()
	}
}

func (f *oplFM) paired(bank, channel int) bool {
	return f.opl3() && channel < 6 && f.regs[1][4]&(1<<(bank*3+channel%3)) != 0
}

func (f *oplFM) updateKeys() {
	rhythm := f.regs[0][0xbd]
	for bank := range f.channels {
		for index := range f.channels[bank] {
			source := index
			if index >= 3 && f.paired(bank, index) {
				source -= 3
			}
			on := f.regs[bank][0xb0+source]&0x20 != 0 && (bank == 0 || f.opl3())
			keys := [2]bool{on, on}
			if bank == 0 && index >= 6 && rhythm&0x20 != 0 {
				masks := [3][2]byte{{0x10, 0x10}, {1, 8}, {4, 2}}
				for side, mask := range masks[index-6] {
					// The traced YM3812 REG sheet combines rhythm KON and
					// the channel's melodic KON in the common OR gate.
					keys[side] = on || rhythm&mask != 0
				}
			}
			ch := &f.channels[bank][index]
			if ch.operators[0].key(keys[0]) {
				ch.feedback = [2]oplFMSamples{}
			}
			ch.operators[1].key(keys[1])
		}
	}
}

func (f *oplFM) step() (left, right oplFMSamples) {
	f.frame++
	banks := 1
	if f.opl3() {
		banks = 2
	}
	rhythm := f.regs[0][0xbd]
	// Digital captures of YMF297 in OPL3 mode show a 210-step triangle
	// clocked every 64 native scans. The depth selects the upper bits.
	if f.frame&63 == 0 {
		f.amPhase++
		if f.amPhase == 210 {
			f.amPhase = 0
		}
	}
	triangle := min(int(f.amPhase), 210-int(f.amPhase))
	tremolo := triangle >> 4
	if rhythm&0x80 != 0 {
		tremolo = triangle >> 2
	}
	// Eight pitch steps, each lasting 1024 native scans. Carry the
	// signed depth in units of 1/512 of F-NUM.
	vibrato := [...]int{0, 1, 2, 1, 0, -1, -2, -1}[f.frame>>10&7]
	if rhythm&0x40 != 0 {
		vibrato *= 2
	}
	f.advanceNoise()
	for bank := range banks {
		var pairedChannels byte
		if banks == 2 {
			// Bits 0–2 select the four-operator pairs for this bank.
			// Each bit covers the first channel and its partner three slots later.
			pairs := (f.regs[1][4] >> (3 * bank)) & 7
			pairedChannels = pairs | pairs<<3
		}
		for channel := 0; channel < oplFMChannels; channel++ {
			paired := uint16(pairedChannels)&(1<<channel) != 0
			if paired && channel >= 3 {
				continue
			}
			control := f.regs[bank][0xc0+channel]
			var sample oplFMSamples
			switch {
			case paired:
				var second oplFMSamples
				sample, second = f.fourOperators(bank, channel, control, tremolo, vibrato)
				// Hardware routes audible operators 3/4 using Cn+3,
				// independently of the first operator pair's destinations.
				secondControl := f.regs[bank][0xc3+channel]
				if secondControl&0x10 != 0 {
					left = left.add(second)
				}
				if secondControl&0x20 != 0 {
					right = right.add(second)
				}
			case bank == 0 && channel >= 7 && rhythm&0x20 != 0:
				sample = f.percussion(channel, tremolo, vibrato)
			default:
				ch := &f.channels[bank][channel]
				if (bank != 0 || channel < 7) && ch.operators[0].stage == opl4Off && ch.operators[1].stage == opl4Off {
					// Shift the silent sample into feedback. Bank 0 channels
					// 7 and 8 also clock the rhythm phases when silent.
					ch.feedback[1], ch.feedback[0] = ch.feedback[0], oplFMSamples{}
					continue
				}
				sample = f.twoOperators(bank, channel, control, tremolo, vibrato)
			}
			// MoonSound uses the mixed DO2 stereo output (CHA/CHB).
			if banks == 1 || control&0x10 != 0 {
				left = left.add(sample)
			}
			if banks == 1 || control&0x20 != 0 {
				right = right.add(sample)
			}
		}
	}
	return
}

func (f *oplFM) twoOperators(bank, index int, control byte, am, pm int) oplFMSamples {
	params := f.pitch(bank, index, am, pm)
	modulator := f.feedbackOperator(bank, index, control, params)
	if control&1 != 0 {
		return modulator.add(f.operator(bank, index, 1, params, oplFMSamples{}))
	}
	return f.operator(bank, index, 1, params, modulator)
}

func (f *oplFM) fourOperators(bank, index int, control byte, am, pm int) (oplFMSamples, oplFMSamples) {
	params := f.pitch(bank, index, am, pm)
	first := f.feedbackOperator(bank, index, control, params)
	other := index + 3
	secondControl := f.regs[bank][0xc0+other]
	switch (control&1)<<1 | secondControl&1 {
	case 0: // 1 -> 2 -> 3 -> 4
		second := f.operator(bank, index, 1, params, first)
		third := f.operator(bank, other, 0, params, second)
		return oplFMSamples{}, f.operator(bank, other, 1, params, third)
	case 1: // (1 -> 2) + (3 -> 4)
		second := f.operator(bank, index, 1, params, first)
		third := f.operator(bank, other, 0, params, oplFMSamples{})
		return second, f.operator(bank, other, 1, params, third)
	case 2: // 1 + (2 -> 3 -> 4)
		second := f.operator(bank, index, 1, params, oplFMSamples{})
		third := f.operator(bank, other, 0, params, second)
		return first, f.operator(bank, other, 1, params, third)
	default: // 1 + (2 -> 3) + 4
		second := f.operator(bank, index, 1, params, oplFMSamples{})
		third := f.operator(bank, other, 0, params, second)
		return first, third.add(f.operator(bank, other, 1, params, oplFMSamples{}))
	}
}

func (f *oplFM) feedbackOperator(bank, index int, control byte, params oplFMPitch) oplFMSamples {
	ch := &f.channels[bank][index]
	var mod oplFMSamples
	// Each phase feeds back its values from one and two native periods ago.
	// In a 2× stream these are delays of two and four samples. The
	// resulting phase displacement ranges from pi/16 to 4*pi (FB 1–7).
	if depth := (control >> 1) & 7; depth != 0 {
		mod[0] = (ch.feedback[0][0] + ch.feedback[1][0]) >> (9 - depth)
		if oplFMRateFactor == 2 {
			mod[oplFMMidpoint] = (ch.feedback[0][oplFMMidpoint] + ch.feedback[1][oplFMMidpoint]) >> (9 - depth)
		}
	}
	sample := f.operator(bank, index, 0, params, mod)
	ch.feedback = [2]oplFMSamples{sample, ch.feedback[0]}
	return sample
}

func (f *oplFM) percussion(index, am, pm int) oplFMSamples {
	params := f.pitch(0, index, am, pm)
	if index == 7 {
		return f.rhythmOperator(index, 0, params).add(f.rhythmOperator(index, 1, params))
	}
	return f.operator(0, index, 0, params, oplFMSamples{}).add(f.rhythmOperator(index, 1, params))
}

func (f *oplFM) pitch(bank, index, am, pm int) oplFMPitch {
	high := f.regs[bank][0xb0+index]
	noteBit := 8 + int((f.regs[0][8]>>6)&1)
	number := int(f.regs[bank][0xa0+index]) | int(high&3)<<8
	block := int(high>>2) & 7
	return oplFMPitch{
		number:   number,
		block:    block,
		keyScale: block*2 + (number>>noteBit)&1,
		am:       am,
		pm:       pm,
		frame:    f.frame,
	}
}

func (f *oplFM) operator(bank, index, side int, pitch oplFMPitch, modulation oplFMSamples) oplFMSamples {
	op := &f.channels[bank][index].operators[side]
	// HH and TC supply raw phase bits to the rhythm generator, including
	// after a melodic-to-rhythm transition. Their phase keeps running
	// while the corresponding envelope is silent.
	if op.stage == opl4Off {
		if bank == 0 && (index == 7 && side == 0 || index == 8 && side == 1) {
			offset := oplFMOffsets[index] + 3*byte(side)
			op.advancePhase(pitch, f.regs[bank][0x20+offset])
		}
		return oplFMSamples{}
	}
	offset := oplFMOffsets[index] + 3*byte(side)
	reg := &f.regs[bank]
	return op.step(pitch, reg[0x20+offset], reg[0x40+offset], reg[0x60+offset], reg[0x80+offset], f.wave(bank, offset), modulation)
}

func (f *oplFM) wave(bank int, offset byte) byte {
	reg := &f.regs[bank]
	wave := reg[0xe0+offset] & 7
	if !f.opl3() {
		wave &= 3
	}
	return wave
}
