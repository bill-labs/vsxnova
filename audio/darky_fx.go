package audio

import (
	"go.one-one.info/vsxnova/internal/fv1"
	"go.one-one.info/vsxnova/internal/pcmmix"
)

const (
	DarkyFactoryROMSize = 8 * fv1.ProgramBytes
	darkyExternalFX     = 8
	darkyTestProgram    = 5
	darkyPSGBypass      = 1
	darkyFXPhases       = 1024
	// Hardware tests report approximately 18 ms of DAC mute on a
	// program change, before the first instruction executes.
	darkyFXStartup = (fv1.SampleRate*18 + 999) / 1000
)

// DarkyFactoryROM holds the eight 512-byte slots of the FV-1 internal bank.
type DarkyFactoryROM [DarkyFactoryROMSize]byte

// The analogue switches in Darky's Appendix A feed the DSP with the
// PT2322 output or silence. The final analogue sum always includes the
// DSP output, plus the direct PSG signal when bypass is selected.
type darkyFXOutput struct {
	engine        *fv1.Engine
	valid         bool
	bypass        bool
	startup       int
	rate          uint32
	phase         uint32
	inputKernels  [][pcmFIRTaps]int32
	outputKernels [][pcmFIRTaps]int32
	input         darkyFXHistory
	output        darkyFXHistory
	// All supported host rates exceed half the DSP rate. This bounds
	// native samples per render block, including a partial native period.
	native [2 * pcmmix.BlockFrames][2]float32
}

func newDarkyFXOutput(rate uint32) *darkyFXOutput {
	return &darkyFXOutput{
		rate:          rate,
		inputKernels:  pcmResampleKernels(rate, fv1.SampleRate, darkyFXPhases),
		outputKernels: pcmResampleKernels(fv1.SampleRate, rate, darkyFXPhases),
	}
}

func (f *darkyFXOutput) selectProgram(program *[fv1.ProgramBytes]byte, produced uint64) {
	f.valid = false
	f.startup = darkyFXStartup
	f.phase = uint32(produced % uint64(f.rate) * fv1.SampleRate % uint64(f.rate))
	f.input = darkyFXHistory{}
	f.output = darkyFXHistory{}
	if f.engine == nil && fv1.Available {
		f.engine, _ = fv1.New()
	}
	if f.engine != nil {
		f.valid = f.engine.Load(program) == nil
	}
}

func (f *darkyFXOutput) setPots(pots [3]byte) {
	if f.engine != nil {
		var values [3]float32
		for i, pot := range pots {
			values[i] = float32(pot) / 31
		}
		if f.engine.SetPots(values) != nil {
			f.valid = false
		}
	}
}

func (f *darkyFXOutput) advancePots(nativeFrames int) {
	if f.engine != nil && nativeFrames != 0 && f.engine.AdvancePots(nativeFrames) != nil {
		f.valid = false
	}
}

// The control converters run on the native FV-1 clock even during
// direct output or an invalid program, without executing DSP instructions.
func (f *darkyFXOutput) advanceIdle(hostFrames int) {
	total := uint64(f.phase) + uint64(hostFrames)*fv1.SampleRate
	f.phase = uint32(total % uint64(f.rate))
	f.advancePots(int(total / uint64(f.rate)))
}

func (f *darkyFXOutput) close() {
	if f.engine != nil {
		f.engine.Close()
	}
}

func (o *darkyOutput) configureFX(settings darkySettings, eeprom *darkyEEPROM, reload bool) {
	external := settings.program&darkyExternalFX != 0
	o.fxSelected = external || (o.factoryROM != nil && settings.program != darkyTestProgram)
	if !o.fxSelected {
		if o.fx != nil {
			o.fx.setPots(settings.pots)
		}
		return
	}
	if o.fx == nil {
		o.fx = newDarkyFXOutput(o.rate)
		reload = true
	}
	if reload {
		start := int(settings.program&7) * fv1.ProgramBytes
		if external {
			o.fx.selectProgram((*[fv1.ProgramBytes]byte)(eeprom.data[start:]), o.produced)
		} else {
			o.fx.selectProgram((*[fv1.ProgramBytes]byte)(o.factoryROM[start:]), o.produced)
		}
	}
	o.fx.setPots(settings.pots)
	o.fx.bypass = settings.routing&darkyPSGBypass != 0
}

// render consumes one host block, interpolates the native sample edges and
// calls the SDK once for all native frames. A second interpolation pass
// returns to the host grid. The integer phase is carried across blocks.
func (f *darkyFXOutput) render(block [][2]float64) {
	if !f.valid {
		f.advanceIdle(len(block))
		if !f.bypass {
			clear(block)
		}
		return
	}
	phase := f.phase
	count := 0
	for _, frame := range block {
		var input [2]float32
		if !f.bypass {
			input = [2]float32{float32(frame[0] / 32768), float32(frame[1] / 32768)}
		}
		f.input.push(input)
		phase += fv1.SampleRate
		for phase >= f.rate {
			phase -= f.rate
			// The native edge lies between the previous and current
			// host samples. Interpolate from the previous host sample.
			fraction := ((fv1.SampleRate-phase)*darkyFXPhases + fv1.SampleRate/2) / fv1.SampleRate
			f.native[count] = f.input.interpolate(1, &f.inputKernels[fraction])
			count++
		}
	}
	native := f.native[:count]
	muted := min(f.startup, count)
	clear(native[:muted])
	f.startup -= muted
	f.advancePots(muted)
	if !f.valid || (muted < count && f.engine.Process(native[muted:]) != nil) {
		f.valid = false
		clear(native)
		f.output = darkyFXHistory{}
	}
	phase = f.phase
	index := 0
	for i := range block {
		phase += fv1.SampleRate
		for phase >= f.rate {
			phase -= f.rate
			f.output.push(native[index])
			index++
		}
		fraction := (phase*darkyFXPhases + f.rate/2) / f.rate
		wet := f.output.interpolate(0, &f.outputKernels[fraction])
		if !f.bypass {
			block[i] = [2]float64{}
		}
		block[i][0] += float64(wet[0]) * 32768
		block[i][1] += float64(wet[1]) * 32768
	}
	f.phase = phase
}

// Retain the full signed 24-bit precision of the SDK's normalized float
// samples through the FIR and allow headroom before the DSP's ADC clipping.
type darkyFXHistory struct {
	samples [2 * pcmHistoryFrames][2]float32
	head    int
	active  int
}

func (h *darkyFXHistory) push(sample [2]float32) {
	h.head = (h.head - 1) & (pcmHistoryFrames - 1)
	old := h.samples[h.head]
	if old == sample {
		return
	}
	if old != [2]float32{} {
		h.active--
	}
	if sample != [2]float32{} {
		h.active++
	}
	h.samples[h.head], h.samples[h.head+pcmHistoryFrames] = sample, sample
}

func (h *darkyFXHistory) interpolate(offset int, kernel *[pcmFIRTaps]int32) [2]float32 {
	if h.active == 0 {
		return [2]float32{}
	}
	samples := (*[pcmFIRTaps][2]float32)(h.samples[h.head+offset:])
	var left, right float64
	for tap, coefficient := range kernel {
		left += float64(samples[tap][0]) * float64(coefficient)
		right += float64(samples[tap][1]) * float64(coefficient)
	}
	return [2]float32{float32(left / pcmFIRUnit), float32(right / pcmFIRUnit)}
}
