package audio

// Darky's parameter sets contain the board controller's settings, not the
// independent PSG registers. The audio-input registers retain their
// values for configuration tools and presets while those inputs are deferred.
type darkySettings struct {
	mixers    [2]pt2322Settings
	control   byte
	pots      [3]byte
	program   byte
	inputTrim [2]byte
	routing   byte
	external  byte
}

func defaultDarkySettings() darkySettings {
	// The initial pan and neutral levels are the agreed PT2322 profile.
	// The native DARKYCFG default configuration selects FV-1 program 5
	// with all three pots at zero and the input volume at zero.
	return darkySettings{mixers: defaultDarkyMixers(), control: darkyDefaultControl, program: darkyTestProgram}
}

func (s *darkySettings) write(register, value byte) {
	if register < 0x20 && register&15 <= 11 {
		s.mixers[register>>4].write(register&15, value)
		return
	}
	switch register {
	case 0x20, 0x21, 0x22:
		s.pots[register-0x20] = value & 31
	case 0x24:
		s.program = value & 15
	case 0x30, 0x31:
		s.inputTrim[register-0x30] = value & 31
	case 0x32:
		s.routing = value & 7
	case 0x40:
		s.control = value & darkyDefaultControl
	case 0x50:
		s.external = value & 1
	}
}

func (s *darkySettings) read(register byte) byte {
	if register < 0x20 && register&15 <= 11 {
		return s.mixers[register>>4].read(register & 15)
	}
	switch register {
	case 0x20, 0x21, 0x22:
		return s.pots[register-0x20]
	case 0x24:
		return s.program
	case 0x30, 0x31:
		return s.inputTrim[register-0x30]
	case 0x32:
		return s.routing
	case 0x40:
		// The mirror flags are readable at port 41h, not through 40h.
		return s.control & darkyFastClock
	case 0x50:
		return s.external
	}
	return 0xff
}

// applyDarkySettings changes the entire configuration at one controller
// completion timestamp. Render preceding PCM once before changing the
// PT2322 or FV-1; switching the second PSG clock preserves oscillator phase.
func (s *Sound) applyDarkySettings(settings darkySettings, masterTick uint64) {
	d := s.darky
	r := s.renderer
	programChanged := d.program != settings.program
	fxChanged := programChanged || (settings.program != darkyTestProgram &&
		(d.pots != settings.pots || (d.routing^settings.routing)&darkyPSGBypass != 0))
	// Once instantiated, the FV-1 control ADCs keep running in Test mode.
	if d.pots != settings.pots && r != nil && r.darky != nil && r.darky.fx != nil {
		fxChanged = true
	}
	if r != nil && r.darky != nil && (d.mixers != settings.mixers || fxChanged) {
		d.renderUntil(r, masterTick)
		for side, mixer := range settings.mixers {
			if mixer != d.mixers[side] {
				r.darky.mixers[side].configure(mixer, r.rate, r.darky.gain)
			}
		}
		if fxChanged {
			r.darky.configureFX(settings, &d.eeprom, programChanged)
		}
	}
	if (settings.control^d.control)&darkyFastClock != 0 {
		tick := uint64(0)
		if r != nil {
			tick = r.ayTick(masterTick)
		}
		d.chips[1].SetClock1800kHz(settings.control&darkyFastClock != 0, tick)
	}
	d.darkySettings = settings
}
