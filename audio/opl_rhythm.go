package audio

// The traced YM3812 PG sheet exposes the 23-stage noise register. Its
// feedback is the XOR of stages 22 and 8, with the last stage as output.
// Here bit zero holds the oldest output bit. Nine clocks can be computed
// together, before the newly inserted bits reach either input tap.
func oplFMNoise9(state uint32) uint32 {
	return state>>9 | ((state^state>>14)&0x1ff)<<14
}

func (f *oplFM) advanceNoise() {
	if f.noise == 0 {
		// The physical feedback circuit escapes the all-zero state. Use
		// a fixed nonzero seed; the absolute initial phase is unknown.
		f.noise = 1
	}
	f.noise = oplFMNoise9(oplFMNoise9(f.noise))
	if f.dualBank {
		f.noise = oplFMNoise9(oplFMNoise9(f.noise))
	}
}

// The three XOR gates and OR3 on the YM3812 PG sheet select the sign
// of both metallic voices from the latched HH/TC phase accumulator bits.
// h and c are the top ten bits of the original 19-bit accumulator.
func oplFMMetalSign(h, c int) int {
	return ((h>>2 ^ h>>7) | (h>>3 ^ c>>5) | (c>>3 ^ c>>5)) & 1
}

// The rhythm phase multiplexer replaces the normal sine ROM address.
// HH uses the metallic sign and the current noise bit, SD uses the HH
// accumulator's bit 8 and a later noise bit, TC uses the metallic sign.
func oplFMHatPhase(h, c, noise int) int {
	sign := oplFMMetalSign(h, c)
	address := 0x34
	if sign^noise != 0 {
		address = 0xd0
	}
	return sign<<9 | address
}

func oplFMSnarePhase(h, noise int) int {
	sign := h >> 8 & 1
	return sign<<9 | (sign^noise)<<8
}

func (f *oplFM) rhythmOperator(index, side int, pitch oplFMPitch) (samples oplFMSamples) {
	op := &f.channels[0][index].operators[side]
	offset := oplFMOffsets[index] + 3*byte(side)
	reg := &f.regs[0]
	mode := reg[0x20+offset]
	op.advanceEnvelope(mode&0x20 != 0, reg[0x60+offset], reg[0x80+offset], pitch.envelopeScale(mode), pitch.frame)
	phase := op.advancePhase(pitch, mode)
	switch {
	case index == 7 && side == 0:
		// HH is latched at slot 14; the TC latch still contains the
		// previous scan. Envelope state does not gate these latches.
		f.hhPhase = phase
		noise := int(f.noise & 1)
		for i, h := range f.hhPhase {
			phase[i] = oplFMHatPhase(h, f.tcPhase[i], noise)
		}
	case index == 7:
		// SD follows HH three operator clocks later (slot 17).
		noise := int(f.noise >> 3 & 1)
		for i, h := range f.hhPhase {
			phase[i] = oplFMSnarePhase(h, noise)
		}
	default:
		// TC latches its current phase at slot 18, after HH and SD.
		f.tcPhase = phase
		for i, c := range f.tcPhase {
			phase[i] = oplFMMetalSign(f.hhPhase[i], c)<<9 | 0x100
		}
	}
	if op.stage == opl4Off {
		return samples
	}
	attenuation := op.attenuation(pitch, mode, reg[0x40+offset])
	wave := f.wave(0, offset)
	for i, address := range phase {
		samples[i] = oplFMRender(wave, address, attenuation)
	}
	return samples
}
