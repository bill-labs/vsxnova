package audio

import (
	"encoding/binary"
	"fmt"

	"go.one-one.info/emulation/masterclock"
	sn "go.one-one.info/sn-go"
)

const (
	opl4Rate            = 44_100
	opl4Clock           = 33_868_800
	opl4RAMBase         = 0x200000
	opl4MemoryMask      = 0x3fffff
	opl4Voices          = 24
	opl4PhaseBits       = 16
	opl4PCMVoiceDivisor = 4 // A PCM voice at unity uses one quarter of the DAC range.
)

const (
	MoonSoundROMSize       = opl4RAMBase
	DefaultMoonSoundRAMKiB = opl4RAMBase / 1024
)

// MoonSoundROM is the immutable YRW801 wave data in the lower half of OPL4 memory.
type MoonSoundROM struct {
	data [MoonSoundROMSize]byte
}

func NewMoonSoundROM(data []byte) (*MoonSoundROM, error) {
	if len(data) != MoonSoundROMSize {
		return nil, fmt.Errorf("MoonSound wave ROM must be exactly %d bytes", MoonSoundROMSize)
	}
	rom := new(MoonSoundROM)
	copy(rom.data[:], data)
	return rom, nil
}

// moonSound models YMF278B FM and wavetable synthesis with external sample SRAM.
// Register and sample formats follow the Yamaha OPL4 Application Manual.
type moonSound struct {
	rom    *MoonSoundROM
	ram    []byte
	regs   [256]byte
	voices [opl4Voices]opl4Voice

	fm                      oplFM
	pcmRegister             byte
	firstLoad               bool
	busyUntil, loadingUntil uint64
	memoryAddress           uint32

	tick, phase, fmPhase uint64
	dc                   [2]int64
	fmDecimator          oplFMDecimator
	fmHistory            pcmHistory
	fmKernels            *[opl4FMResamplePhases][pcmFIRTaps]int32
	waveDelay            [opl4MixDelay][2]int
	waveHead             int
	history              pcmHistory
	output               *moonSoundOutput
	outputDisabled       bool
}

func (s *Sound) EnableMoonSound() {
	s.EnableMoonSoundWithRAM(DefaultMoonSoundRAMKiB)
}

// EnableMoonSoundWithRAM installs a MoonSound with the given sample SRAM size
// in KiB. Zero selects the default.
func (s *Sound) EnableMoonSoundWithRAM(ramKiB int) {
	if s.moonSound == nil {
		switch ramKiB {
		case 0:
			ramKiB = DefaultMoonSoundRAMKiB
		case 128, 512, DefaultMoonSoundRAMKiB:
		default:
			panic("MoonSound SRAM must be 128, 512 or 2048 KiB")
		}
		s.moonSound = &moonSound{ram: make([]byte, ramKiB*1024), outputDisabled: s.outputDisabled}
		s.moonSound.fm.dualBank = true
		if !s.outputDisabled {
			s.moonSound.fmKernels = opl4FMKernels()
		}
		s.moonSound.regs[0xf8] = 0x1b // FM defaults to -9 dB on both channels
		for bank := range s.moonSound.fm.regs {
			for channel := range oplFMChannels {
				s.moonSound.fm.regs[bank][0xc0+channel] = 0x30
			}
		}
		for i := range s.moonSound.voices {
			s.moonSound.voices[i].step = 1 << (opl4PhaseBits - 1)
		}
	}
}

// InstallMoonSoundROM connects the wave ROM before the guest starts.
func (s *Sound) InstallMoonSoundROM(rom *MoonSoundROM) {
	s.EnableMoonSound()
	s.moonSound.rom = rom
}

func (s *Sound) ReadMoonSound(port byte, tick uint64) byte {
	if s.moonSound == nil {
		return 0xff
	}
	return s.moonSound.read(port, tick)
}

func (s *Sound) WriteMoonSound(port, value byte, tick uint64) {
	if s.moonSound != nil {
		s.moonSound.write(port, value, tick)
	}
}

// MoonSoundTimerWrite reports whether this data port targets a timer register.
func (s *Sound) MoonSoundTimerWrite(port byte) bool {
	if s.moonSound == nil || (port != 0xc5 && port != 0xc7) {
		return false
	}
	address := s.moonSound.fm.address
	return address >= 2 && address <= 4
}

func (s *Sound) MoonSoundIRQ(tick uint64) bool {
	return s.moonSound != nil && s.moonSound.fm.timers.status(tick)&0x80 != 0
}

func (s *Sound) NextMoonSoundIRQ() uint64 {
	if s.moonSound == nil {
		return sn.MaxUint64
	}
	return s.moonSound.fm.timers.nextIRQ()
}

func (m *moonSound) read(port byte, tick uint64) byte {
	switch port {
	case 0xc4:
		status := m.fm.timers.status(tick)
		if m.fm.pcmEnabled() {
			if tick < m.busyUntil {
				status |= 1
			}
			if m.firstLoad || tick < m.loadingUntil {
				status |= 2
			}
			m.firstLoad = false
		}
		return status
	case 0xc5, 0xc7:
		// MoonSound's mirrored FM data ports read back the selected register.
		// MoonBlaster uses this before enabling the wavetable registers.
		return m.fm.regs[m.fm.address>>8][byte(m.fm.address)]
	case 0x7f:
		if !m.fm.pcmEnabled() {
			break
		}
		switch m.pcmRegister {
		case 2:
			return m.regs[2] | 0x20
		case 6:
			if m.regs[2]&1 != 0 {
				data := m.readMemory(m.memoryAddress)
				m.incrementAddress()
				return data
			}
			return 0xff
		default:
			return m.regs[m.pcmRegister]
		}
	}
	return 0xff
}

func opl4Ticks(cycles uint64) uint64 {
	denominator := opl4Clock * masterclock.Denominator
	return (cycles*masterclock.Numerator + denominator - 1) / denominator
}

func (m *moonSound) write(port, value byte, tick uint64) {
	switch port {
	case 0xc4, 0xc6:
		m.fm.selectRegister(port, value)
		m.busyUntil = tick + opl4Ticks(56)
	case 0xc5, 0xc7:
		if m.fm.address < 2 || m.fm.address > 4 {
			m.advance(tick)
		}
		wasEnabled := m.fm.pcmEnabled()
		m.fm.write(value, tick)
		m.firstLoad = m.firstLoad || !wasEnabled && m.fm.pcmEnabled()
		m.busyUntil = tick + opl4Ticks(56)
	case 0x7e:
		if m.fm.pcmEnabled() {
			m.pcmRegister = value
			m.busyUntil = tick + opl4Ticks(88)
		}
	case 0x7f:
		if m.fm.pcmEnabled() {
			m.writePCM(m.pcmRegister, value, tick)
		}
	}
}

func (m *moonSound) writePCM(reg, value byte, tick uint64) {
	cycles := uint64(88)
	switch reg {
	case 2:
		m.advance(tick)
		m.regs[reg] = value & 0x1f
	case 3, 4, 5:
		if reg == 3 {
			value &= 0x3f
		}
		m.regs[reg] = value
		if reg == 5 {
			m.memoryAddress = uint32(m.regs[3])<<16 | uint32(m.regs[4])<<8 | uint32(value)
		}
	case 6:
		cycles = 28
		if m.regs[2]&1 != 0 {
			offset := m.memoryAddress - opl4RAMBase
			if offset < uint32(len(m.ram)) {
				m.ram[offset] = value
			}
			m.incrementAddress()
		}
	case 0xf8, 0xf9:
		m.advance(tick)
		m.regs[reg] = value & 0x3f
	default:
		if reg >= 8 && reg < 0xf8 {
			m.advance(tick)
			old := m.regs[reg]
			m.regs[reg] = value
			m.writeVoice(int(reg-8)/opl4Voices, int(reg-8)%opl4Voices, old, value, tick)
		}
	}
	m.busyUntil = tick + opl4Ticks(cycles)
}

func (m *moonSound) incrementAddress() {
	m.memoryAddress = (m.memoryAddress + 1) & opl4MemoryMask
}

func (m *moonSound) readMemory(address uint32) byte {
	address &= opl4MemoryMask
	if offset := address - opl4RAMBase; offset < uint32(len(m.ram)) {
		return m.ram[offset]
	}
	if address < opl4RAMBase && m.rom != nil {
		return m.rom.data[address]
	}
	return 0xff
}

func (m *moonSound) writeVoice(group, index int, old, value byte, tick uint64) {
	v := &m.voices[index]
	switch group {
	case 0:
		m.loadWave(index, uint32(value)|uint32(m.regs[0x20+index]&1)<<8)
		m.loadingUntil = tick + opl4Ticks(10_160) // about 300 µs
	case 1, 2:
		number := uint32(m.regs[0x20+index]>>1) | uint32(m.regs[0x38+index]&7)<<7
		octave := int(int8(m.regs[0x38+index]) >> 4)
		// F-NUM 0 at octave 1 plays one source sample per native frame.
		v.step = (1024 + number) << (opl4PhaseBits - 10 - 1 + octave + 8) >> 8
	case 3:
		if value&1 != 0 {
			v.level = int64(value>>1) * opl4LevelUnit
		}
	case 4:
		if value&0x20 != 0 {
			v.lfoPhase = 0
		}
		if value&0x80 != 0 && old&0x80 == 0 {
			v.position = 0
			v.attackProgress = 0
			v.envelope = opl4Silent
			v.stage = opl4Attack
		} else if value&0x80 == 0 && old&0x80 != 0 && v.stage != opl4Off {
			v.stage = opl4Release
		}
	}
}

func (m *moonSound) loadWave(index int, number uint32) {
	address := number * 12
	if bank := uint32(m.regs[2]>>2) & 7; bank != 0 && number >= 384 {
		address = bank*0x80000 + (number-384)*12
	}
	var header [12]byte
	for offset := range header {
		header[offset] = m.readMemory(address + uint32(offset))
	}
	v := &m.voices[index]
	v.format = header[0] >> 6
	v.start = uint32(header[0]&0x3f)<<16 | uint32(binary.BigEndian.Uint16(header[1:3]))
	v.loop = uint32(binary.BigEndian.Uint16(header[3:5]))
	v.length = uint32(^binary.BigEndian.Uint16(header[5:7])) + 1
	v.loop = min(v.loop, v.length-1)
	for offset, value := range header[7:] {
		m.regs[0x80+offset*opl4Voices+index] = value
	}
}

func (m *moonSound) attach(now uint64, rate uint32, capacity int) *moonSoundOutput {
	m.advance(now)
	m.output = &moonSoundOutput{converter: moonSoundResampling(rate), stereoPCMQueue: newStereoPCMQueue(capacity)}
	return m.output
}

func (m *moonSound) advance(now uint64) {
	// Timers and PCM busy/load deadlines use master ticks independently.
	if m.outputDisabled {
		return
	}
	for m.tick < now {
		span := min(now-m.tick, (masterclock.Numerator-m.phase+opl4NativeClock-1)/opl4NativeClock)
		if m.output != nil {
			m.output.advance(span, m.phase, &m.history)
		}
		m.tick += span
		m.phase += span * opl4NativeClock
		m.fmPhase += span * opl4FMClock
		if m.phase >= masterclock.Numerator {
			m.phase -= masterclock.Numerator
			// The FM and Wave edges belong to the same crystal but each
			// has its own divider. A rounded master tick may contain an
			// FM edge after the exact Wave edge; leave it for the next mix.
			late := m.phase * opl4WaveDivider
			m.advanceFM(late)
			phase := (m.fmPhase - late) * opl4FMResamplePhases / opl4FMPeriod
			m.history.pushWide(m.step(int(phase)))
		}
		m.advanceFM(0)
	}
}

func (m *moonSound) advanceFM(late uint64) {
	for m.fmPhase >= opl4FMPeriod+late {
		m.fmPhase -= opl4FMPeriod
		fmLeft, fmRight := m.fm.step()
		left, right := fmLeft[0], fmRight[0]
		if oplFMRateFactor == 2 {
			left, right = m.fmDecimator.step([2]int{left, right}, [2]int{fmLeft[oplFMMidpoint], fmRight[oplFMMidpoint]}, [2]int{})
		}
		m.fmHistory.pushWide([2]int32{int32(left), int32(right)})
	}
}

func (m *moonSound) step(phase int) [2]int32 {
	fmLeft, fmRight := 0, 0
	if m.fmHistory.active != 0 {
		kernel := &m.fmKernels[phase]
		left, right := m.fmHistory.convolve(0, kernel)
		fmLeft, fmRight = int((left+pcmFIRUnit/2)>>24), int((right+pcmFIRUnit/2)>>24)
	}
	pcmLeft, pcmRight := m.stepPCM()
	pcm := m.waveDelay[m.waveHead]
	m.waveDelay[m.waveHead] = [2]int{pcmLeft, pcmRight}
	m.waveHead++
	if m.waveHead == opl4MixDelay {
		m.waveHead = 0
	}
	// The mix controls are downstream of the rate converter. Wave is
	// delayed by exactly the same number of output frames as FM.
	left := opl4Mix(fmLeft, m.regs[0xf8]&7) + opl4Mix(pcm[0], m.regs[0xf9]&7)
	right := opl4Mix(fmRight, m.regs[0xf8]>>3) + opl4Mix(pcm[1], m.regs[0xf9]>>3)
	return [2]int32{m.centerOutput(0, left), m.centerOutput(1, right)}
}

func (m *moonSound) centerOutput(side, value int) int32 {
	// DO2 is a signed 16-bit digital stream into the external DAC.
	// Retain the analog coupling response in a wider representation.
	value = max(-32768, min(32767, value))
	// Model the AC-coupled stereo output. FM oscillators at frequency zero
	// and PCM voices looping a single sample can both leave a DC level.
	const unit = 1 << 16
	m.dc[side] += (int64(value)*unit - m.dc[side]) / 585 // about 12 Hz
	value -= int(m.dc[side] / unit)
	return int32(value)
}

func opl4Mix(sample int, level byte) int {
	// FM and Wave sums can exceed 16 bits before the DO2 saturation.
	return int(int64(sample) * int64(opl4Gain[opl4Pan[level]]) / 32768)
}

func (m *moonSound) stepPCM() (left, right int) {
	if m.regs[2]&1 != 0 {
		return 0, 0
	}
	for index := range m.voices {
		v := &m.voices[index]
		v.moveLevel(int64(m.regs[0x50+index] >> 1))
		keyPan := m.regs[0x68+index]
		lfo := m.regs[0x80+index]
		if v.stage == opl4Off || v.length == 0 {
			// A silent voice still clocks its level and its running LFO.
			if keyPan&0x20 == 0 {
				v.advanceLFO(lfo)
			}
			continue
		}
		step, tremolo := v.modulate(keyPan, lfo, m.regs[0xe0+index])
		v.stepEnvelope(keyPan, m.regs[0x38+index], m.regs[0x98+index], m.regs[0xb0+index], m.regs[0xc8+index])
		sample := v.sample(m, step)
		// MoonSound uses the mixed Yamaha output (DO2).
		if keyPan&0x10 == 0 {
			level := v.envelope + v.level + tremolo
			pan := keyPan & 15
			left += opl4WaveAttenuate(sample, level+int64(opl4Pan[pan])*opl4LevelUnit) / opl4PCMVoiceDivisor
			right += opl4WaveAttenuate(sample, level+int64(opl4Pan[-pan&15])*opl4LevelUnit) / opl4PCMVoiceDivisor
		}
	}
	return left, right
}
