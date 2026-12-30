package audio

import (
	sn "go.one-one.info/sn-go"
)

const y8950SampleTicks = 16 * 72 // 72 clocks at the MSX 3.58 MHz reference

// y8950 uses the first bank of the OPL operator engine and clocks its
// Delta-T voice on the same native sample grid. Yamaha Y8950 Application
// Manual sections 3-1, 3-5, 3-7 and 3-9 define the register interface.
type y8950 struct {
	fm             oplFM
	adpcm          y8950ADPCM
	tick           uint64
	pcm            fmPCM
	decimator      oplFMDecimator
	panasonic      bool
	gpioInput      byte
	outputDisabled bool
}

func (s *Sound) EnableMSXAudio(stereo, expandedRAM bool) {
	if s.y8950 == nil {
		// The NMS 1205 pulls IO3 high through R46, enabling IC17C
		// while the pin is configured as an input.
		s.y8950 = &y8950{outputDisabled: s.outputDisabled, gpioInput: 8}
		size := 32 * 1024
		if expandedRAM {
			size = 256 * 1024
		}
		s.y8950.adpcm.ram = make([]byte, size)
		s.y8950.fm.timers.samplePeriod = y8950SampleTicks
		s.y8950.adpcm.mask = y8950End | y8950Ready
	}
	s.msxAudioStereo = stereo
}

// EnableFSCA1 connects the Panasonic cartridge's firmware switch and GPIO.
func (s *Sound) EnableFSCA1(stereo, expandedRAM, bootSynth bool) {
	s.EnableMSXAudio(stereo, expandedRAM)
	s.y8950.panasonic = true
	s.y8950.gpioInput = 0
	if bootSynth {
		s.y8950.gpioInput = 4
	}
}

func (s *Sound) ReadMSXAudio(port byte, tick uint64) byte {
	chip := s.y8950
	if chip == nil {
		return 0xff
	}
	chip.advance(tick)
	if port == 0xc0 {
		status := chip.status(tick)
		if chip.panasonic {
			status |= 6 // Y8950 detection reads the two fixed status pins.
		}
		return status
	}
	if chip.fm.address == 0x0f {
		return chip.adpcm.readData(tick)
	}
	if chip.fm.address == 0x19 {
		return 0xf0 | chip.gpio()
	}
	return 0xff // no keyboard or external pins attached
}

func (y *y8950) gpio() byte {
	direction, output := y.fm.regs[0][0x18], y.fm.regs[0][0x19]
	return output&direction | y.gpioInput&^direction
}

func (s *Sound) WriteMSXAudio(port, value byte, tick uint64) {
	chip := s.y8950
	if chip == nil {
		return
	}
	if port == 0xc0 {
		chip.fm.selectRegister(port, value)
		return
	}
	chip.advance(tick)
	register := byte(chip.fm.address)
	switch {
	case register == 4:
		chip.fm.write(value, tick)
		chip.adpcm.writeFlags(value)
	case register == 7:
		chip.adpcm.writeControl(value, tick)
	case register == 0x0f:
		chip.adpcm.writeData(value, tick)
	case register >= 8 && register <= 0x12:
		chip.fm.regs[0][register] = value
		chip.adpcm.regs[register-8] = value
	case register == 0x18 || register == 0x19:
		chip.fm.regs[0][register] = value & 0x0f
	case register == 2 || register == 3 || register >= 0x20 && register <= 0xc8:
		chip.fm.write(value, tick)
	}
}

// MSXAudioDataAccessChangesIRQ covers bus operations that change deadlines or
// flags. Ordinary FM register writes only change synthesis state.
func (s *Sound) MSXAudioDataAccessChangesIRQ(write bool) bool {
	if s.y8950 == nil {
		return false
	}
	reg := s.y8950.fm.address
	return reg == 0x0f || write && (reg >= 2 && reg <= 4 || reg >= 7 && reg <= 0x11)
}

func (s *Sound) MSXAudioIRQ(tick uint64) bool {
	if s.y8950 == nil {
		return false
	}
	s.y8950.advance(tick)
	return s.y8950.status(tick)&0x80 != 0
}

func (s *Sound) NextMSXAudioIRQ() uint64 {
	if s.y8950 == nil {
		return sn.MaxUint64
	}
	return min(s.y8950.fm.timers.nextIRQ(), s.y8950.adpcm.nextIRQ(s.y8950.tick))
}

func (y *y8950) status(tick uint64) byte {
	flags := y.fm.timers.status(tick)&0x60 | y.adpcm.flags&^y.adpcm.mask
	if flags != 0 {
		flags |= 0x80
	}
	if y.adpcm.active {
		flags |= 1
	}
	return flags
}

func (y *y8950) attach(tick uint64, rate uint32, capacity int) *nativePCMOutput {
	y.advance(tick)
	return y.pcm.attach(nativePCMClock{1, y8950SampleTicks}, rate, capacity, true)
}

func (y *y8950) advance(now uint64) {
	for y.tick < now {
		if y.outputDisabled && !y.adpcm.active {
			y.tick = now
			break
		}
		span := min(now-y.tick, y8950SampleTicks-y.tick%y8950SampleTicks)
		y.pcm.advance(y.tick, y.tick+span)
		y.tick += span
		if y.tick%y8950SampleTicks == 0 {
			if y.outputDisabled {
				// ADPCM playback still drives READY, EOS and BUSY.
				y.adpcm.advancePlayback()
				continue
			}
			fm, _ := y.fm.step()
			adpcm := y.adpcm.step()
			// Retain the FS-CA1 output convention until its board
			// wiring is verified. The decoder always keeps running.
			if y.panasonic && y.adpcm.control&y8950SPOff != 0 {
				adpcm = 0
			}
			sample := fm[0] + adpcm
			if oplFMRateFactor == 2 {
				sample, _ = y.decimator.step([2]int{fm[0]}, [2]int{fm[oplFMMidpoint]}, [2]int{adpcm})
			}
			// On the Philips board SP-OFF is unconnected. IO3 gates
			// the common Y3014 output after FM and ADPCM are mixed.
			if !y.panasonic && y.gpio()&8 == 0 {
				sample = 0
			}
			y.pcm.push([2]int16{yamahaFloatingDACSample(sample)})
		}
	}
	y.adpcm.advanceTransfer(now)
}
