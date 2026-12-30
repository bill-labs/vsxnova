// Package audio connects MSX sound devices to the shared host-independent PCM graph.
package audio

import (
	"go.one-one.info/emulation/ay"
	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/vsxnova/internal/pcmmix"
	"go.one-one.info/pcm"
)

const OutputRate = 48_000

// OutputRates lists the exact render rates supported by the complete
// playback graph, including the optional native MIDI synthesizer.
func OutputRates() [7]uint32 {
	return [7]uint32{OutputRate, 44_100, 96_000, 88_200, 32_000, 24_000, 22_050}
}

func SupportsOutputRate(rate uint32) bool {
	for _, supported := range OutputRates() {
		if rate == supported {
			return true
		}
	}
	return false
}

type PCMOutput interface {
	WriteS16Stereo([]int16)
}

const (
	builtinOPLL = iota
	fmPACOPLL
	opllCount
)

// Sound owns the bus-visible sound devices and their optional renderer.
// AY remains usable as the joystick I/O device without an audio consumer.
type Sound struct {
	chip              *ay.AY
	integratedPSG     bool
	psgIndex          byte
	keyClickActive    bool
	pcm               *TurboRPCM
	opll              [opllCount]*opll
	scc               []*SCC
	darky             *darky
	sn76489           *sn76489
	mp3               *MP3MSX
	moonSound         *moonSound
	y8950             *y8950
	opm               *OPM
	opna              *OPNA
	turboRBoard       bool
	msxAudioStereo    bool
	outputDisabled    bool
	renderer          *renderer
	opllWriteObserver func(masterTick uint64, port, value byte)
}

func NewSound() *Sound { return NewSoundWithPSG(ay.YM2149) }

func NewSoundWithPSG(model ay.Model) *Sound {
	return &Sound{chip: ay.NewAYWithModel(model)}
}

func (s *Sound) Chip() *ay.AY { return s.chip }

// DisableOutput turns off synthesis that only serves the host speaker.
// Guest-visible device clocks, timers, registers and interrupts still run.
func (s *Sound) DisableOutput() {
	if s.Rendering() {
		s.Detach()
	}
	s.outputDisabled = true
	if s.moonSound != nil {
		s.moonSound.outputDisabled = true
	}
	if s.y8950 != nil {
		s.y8950.outputDisabled = true
	}
	if s.opm != nil {
		s.opm.pcm.disabled = true
	}
	if s.opna != nil {
		s.opna.pcm.disabled = true
	}
}

// InstallMP3MSX connects the cartridge to the sound graph before audio attach.
func (s *Sound) InstallMP3MSX(board *MP3MSX) { s.mp3 = board }

// EnableSCC adds a cartridge's chip during construction, before Attach.
func (s *Sound) EnableSCC(chip *SCC) { s.scc = append(s.scc, chip) }

func (s *Sound) SCC() *SCC {
	if len(s.scc) > 0 {
		return s.scc[0]
	}
	return nil
}

// EnableTurboRPCM installs the A4/A5 device and its playback filter. Reset mute
// belongs to this machine's sound graph.
func (s *Sound) EnableTurboRPCM() *TurboRPCM {
	if s.pcm == nil {
		s.pcm = newTurboRPCM(s.Sync)
	}
	return s.pcm
}

// UseIntegratedPSG selects the fixed port wiring of the MSX-Engine.
func (s *Sound) UseIntegratedPSG() {
	s.integratedPSG = true
	s.chip.WriteRegister(7, 0x80, 0)
}

// EnableTurboRBoard selects the complete FS-A1GT main-board audio path.
func (s *Sound) EnableTurboRBoard() *TurboRPCM {
	s.turboRBoard = true
	s.UseIntegratedPSG()
	return s.EnableTurboRPCM()
}

// EnableOPLL installs the built-in MSX-MUSIC chip during construction.
func (s *Sound) EnableOPLL() {
	s.enableOPLL(builtinOPLL)
}

// EnableFMPAC installs the cartridge's independent MSX-MUSIC chip before Attach.
func (s *Sound) EnableFMPAC() {
	s.enableOPLL(fmPACOPLL)
}

func (s *Sound) enableOPLL(index int) {
	if s.opll[index] == nil {
		s.opll[index] = &opll{}
	}
}

// ObserveOPLLWrites installs an optional diagnostic callback on the machine
// lane. It observes each write delivered to an OPLL. It must not call the machine.
func (s *Sound) ObserveOPLLWrites(observe func(masterTick uint64, port, value byte)) {
	s.opllWriteObserver = observe
}

// WriteOPLL applies the address/data I/O of the built-in chip. Capture the
// preceding interval before a register change, even without an audio sink.
func (s *Sound) WriteOPLL(port, value byte, now uint64) {
	s.writeOPLL(s.opll[builtinOPLL], port, value, now)
}

// WriteFMPAC applies an I/O or memory-mapped write on the cartridge OPLL.
func (s *Sound) WriteFMPAC(port, value byte, now uint64) {
	s.writeOPLL(s.opll[fmPACOPLL], port, value, now)
}

func (s *Sound) writeOPLL(chip *opll, port, value byte, now uint64) {
	if chip == nil {
		return
	}
	if s.opllWriteObserver != nil {
		s.opllWriteObserver(now, port, value)
	}
	if port == 0x7c {
		chip.chip.Select(value)
	} else {
		if !s.outputDisabled {
			chip.advance(now)
		}
		chip.chip.Write(value)
	}
}

// WriteIndex and WriteData model CPU accesses to ports A0h/A1h. Each Darky
// PSG has its own address latch; mirroring forwards only these bus writes.
func (s *Sound) WriteIndex(value byte, masterTick uint64) {
	s.psgIndex = value & 15
	s.chip.WriteIndex(value)
	if s.darky != nil {
		s.advanceDarky(masterTick)
		for i, chip := range s.darky.chips {
			if s.darky.control&(1<<i) != 0 {
				chip.WriteIndex(value)
			}
		}
	}
}

func (s *Sound) WriteData(value byte, masterTick uint64) {
	tick := uint64(0)
	if s.renderer != nil {
		tick = s.renderer.ayTick(masterTick)
	}
	// On the MSX-Engine, port A is always an input and B an output.
	// A mirrored write still reaches each external PSG unmodified.
	builtin := value
	if s.integratedPSG && s.psgIndex == 7 {
		builtin = value&0x3f | 0x80
	}
	s.chip.WriteData(builtin, tick)
	if s.darky != nil {
		s.advanceDarky(masterTick)
		for i, chip := range s.darky.chips {
			if s.darky.control&(1<<i) != 0 {
				chip.WriteData(value, tick)
			}
		}
	}
}

func (s *Sound) Attach(output PCMOutput, nowMaster uint64) bool {
	if output == nil {
		return false
	}
	return s.AttachMix(pcmmix.PCM16Output(output.WriteS16Stereo, 1), nowMaster)
}

// AttachMix supplies borrowed interleaved stereo at OutputRate in signed-16
// sample units. The wide linear sum can exceed full scale. The callback may
// read it until it returns and owns the final conversion to the output format.
func (s *Sound) AttachMix(output func([]float64), nowMaster uint64) bool {
	return s.AttachMixAtRate(output, nowMaster, OutputRate)
}

// AttachMixAtRate starts a new output frame grid at nowMaster. Each borrowed
// block is interleaved stereo at rate, in the same units as AttachMix.
func (s *Sound) AttachMixAtRate(output func([]float64), nowMaster uint64, rate uint32) bool {
	if s.outputDisabled || output == nil || !SupportsOutputRate(rate) {
		return false
	}
	if s.darky != nil {
		s.advanceDarky(nowMaster)
	}
	s.Detach()
	capacity := int(rate / 4)
	r := &renderer{output: output, originMaster: nowMaster, rate: rate}
	gain := psgGain
	if s.darky != nil {
		gain /= 3
		r.darky = s.darky.attach(rate, capacity, gain)
	}
	if s.turboRBoard {
		r.gt = newTurboRMixer(rate)
	}
	r.keyClick = newKeyClickOutput(rate, capacity, s.keyClickActive)
	r.psg = attachPSG(s.chip, rate, capacity, gain)
	r.msxAudioStereo = s.msxAudioStereo
	for i, chip := range s.opll {
		if chip != nil {
			r.opll[i] = chip.attach(nowMaster, rate, capacity)
		}
	}
	for _, chip := range s.scc {
		r.internal = append(r.internal, chip.attach(nowMaster, rate, capacity)...)
	}
	if s.sn76489 != nil {
		s.sn76489.advance(nowMaster)
		s.sn76489.output = newBandlimitedPCMRenderer(rate, capacity, pcm.BandlimitedDACScale)
		r.sn76489 = s.sn76489.output.generator
	}
	if s.pcm != nil {
		r.gate = &soundGate{last: nowMaster, source: pcm.NewGenerator(rate, capacity)}
		r.dac = s.pcm.attachRenderer(nowMaster, rate, capacity)
	}
	if s.mp3 != nil {
		r.mp3 = s.mp3.attach(nowMaster, rate, capacity)
	}
	if s.moonSound != nil {
		r.moonSound = s.moonSound.attach(nowMaster, rate, capacity)
	}
	if s.y8950 != nil {
		r.msxAudio = s.y8950.attach(nowMaster, rate, capacity)
	}
	if s.opm != nil {
		r.opm = s.opm.attach(nowMaster, rate, capacity)
	}
	if s.opna != nil {
		r.opna = s.opna.attach(nowMaster, rate, capacity)
	}
	s.renderer = r
	return true
}

func (s *Sound) Detach() {
	if r := s.renderer; r != nil && r.darky != nil && r.darky.fx != nil {
		r.darky.fx.close()
	}
	if s.moonSound != nil {
		s.moonSound.output = nil
	}
	if s.y8950 != nil {
		s.y8950.pcm.output = nil
	}
	if s.opm != nil {
		s.opm.pcm.output = nil
	}
	if s.opna != nil {
		s.opna.pcm.output = nil
	}
	s.chip.DetachRenderer()
	if s.darky != nil {
		for _, chip := range s.darky.chips {
			chip.DetachRenderer()
		}
	}
	if s.mp3 != nil {
		s.mp3.output = nil
	}
	for _, chip := range s.scc {
		chip.detach()
	}
	if s.sn76489 != nil {
		s.sn76489.output = nil
	}
	if s.pcm != nil {
		s.pcm.renderer = nil
	}
	for _, chip := range s.opll {
		if chip != nil {
			chip.pcm.output = nil
		}
	}
	s.renderer = nil
}

func (s *Sound) Rendering() bool { return s.renderer != nil }

func (s *Sound) Sync(masterTick uint64) {
	if s.darky != nil {
		s.advanceDarky(masterTick)
	}
	if s.moonSound != nil {
		s.moonSound.advance(masterTick)
	}
	if s.y8950 != nil {
		s.y8950.advance(masterTick)
	}
	// OPM and OPNA use their native clocks for guest status and IRQs.
	if s.opm != nil {
		s.opm.advance(masterTick)
	}
	if s.opna != nil {
		s.opna.advance(masterTick)
	}
	if s.mp3 != nil {
		s.mp3.Advance(masterTick)
	}
	for _, chip := range s.scc {
		chip.Advance(masterTick)
	}
	if s.pcm != nil {
		s.pcm.Advance(masterTick)
	}
	if !s.outputDisabled {
		if s.sn76489 != nil {
			s.sn76489.advance(masterTick)
		}
		for _, chip := range s.opll {
			if chip != nil {
				chip.advance(masterTick)
			}
		}
	}
	if s.renderer == nil {
		return
	}
	r := s.renderer
	r.keyClick.signal.Advance(r.elapsed(masterTick) * masterclock.Denominator)
	if r.gate != nil {
		r.gate.advance(masterTick, s.pcm.soundOn())
	}
	tick := r.ayTick(masterTick)
	s.chip.Tic(tick)
	if r.darky != nil {
		s.darky.renderUntil(r, masterTick)
	}
	target := pcm.MulDiv64(r.elapsed(masterTick), uint64(r.rate)*ay.ClockDenominator, ay.ClockNumerator)
	for r.rendered < target {
		count := int(min(target-r.rendered, pcmmix.BlockFrames))
		count = r.available(count)
		if count == 0 {
			break
		}
		r.mix(count)
		r.output(r.stereo[:count*2])
		r.rendered += uint64(count)
	}
}

type renderer struct {
	output         func([]float64)
	originMaster   uint64
	rendered       uint64
	rate           uint32
	internal       pcmmix.Mono
	sn76489        pcm.Source
	psg            psgOutput
	keyClick       keyClickOutput
	darky          *darkyOutput
	dac            *pcmRenderer
	gate           *soundGate
	gt             *turboRMixer
	moonSound      *moonSoundOutput
	msxAudio       *nativePCMOutput
	msxAudioStereo bool
	opll           [opllCount]*nativePCMOutput
	opm, opna      *nativePCMOutput
	mp3            *mp3Output
	scratch        [pcmmix.BlockFrames]int16
	center         [pcmmix.BlockFrames]float64
	psgSum         [pcmmix.BlockFrames]float64
	stereo         [pcmmix.BlockFrames * 2]float64
}

func (r *renderer) available(count int) int {
	count = r.internal.Available(count)
	count = r.psg.voices.Available(count)
	count = min(count, r.keyClick.signal.Source().Available(count))
	if r.sn76489 != nil {
		count = min(count, r.sn76489.Available(count))
	}
	if r.darky != nil {
		count = min(count, r.darky.count)
	}
	if r.dac != nil {
		count = min(count, r.dac.count, r.gate.source.Available(count))
	}
	if r.moonSound != nil {
		count = min(count, r.moonSound.count)
	}
	for _, output := range r.opll {
		if output != nil {
			count = min(count, output.count)
		}
	}
	for _, output := range []*nativePCMOutput{r.msxAudio, r.opm, r.opna} {
		if output != nil {
			count = min(count, output.count)
		}
	}
	if r.mp3 != nil {
		count = min(count, r.mp3.count)
	}
	return count
}

func (r *renderer) mix(count int) {
	scratch := r.scratch[:count]
	center := r.center[:count]
	r.internal.Sum(center, 1, scratch)
	if r.gt == nil && !r.msxAudioStereo {
		for _, output := range r.opll {
			if output != nil {
				output.mixMono(center, 1)
			}
		}
	}
	if r.sn76489 != nil {
		got := r.sn76489.Receive(scratch, count)
		for i, sample := range scratch[:got] {
			center[i] += float64(sample) * pcm.BandlimitedDACScale
		}
	}
	if r.gt != nil {
		r.gt.mix(r, count)
	} else {
		psgSum := r.psgSum[:count]
		r.psg.add(center, 1, scratch, psgSum)
		r.keyClick.add(center, scratch)
		if r.gate != nil {
			r.gate.apply(center, scratch)
			r.dac.mixMono(center, 1)
		}
		if r.msxAudio != nil && !r.msxAudioStereo {
			r.msxAudio.mixMono(center, 1)
		}
		for i, sample := range center {
			r.stereo[2*i], r.stereo[2*i+1] = sample, sample
		}
	}
	if r.msxAudioStereo {
		if r.msxAudio != nil {
			r.msxAudio.mixMono(r.stereo[:count*2], 2)
		}
		if r.gt == nil {
			for _, output := range r.opll {
				if output != nil {
					output.mixMono(r.stereo[1:count*2], 2)
				}
			}
		}
	}
	if r.opm != nil {
		r.opm.mix(r.stereo[:count*2])
	}
	if r.opna != nil {
		r.opna.mix(r.stereo[:count*2])
	}
	if r.darky != nil {
		r.darky.mix(r.stereo[:count*2])
	}
	if r.moonSound != nil {
		r.moonSound.mix(r.stereo[:count*2])
	}
	if r.mp3 != nil {
		r.mp3.mix(r.stereo[:count*2])
	}
}

func (r *renderer) elapsed(masterTick uint64) uint64 {
	if masterTick <= r.originMaster {
		return 0
	}
	return masterTick - r.originMaster
}

func (r *renderer) ayTick(masterTick uint64) uint64 {
	return r.elapsed(masterTick)
}
