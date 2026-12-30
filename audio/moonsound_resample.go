package audio

import (
	"sync"

	"go.one-one.info/emulation/masterclock"
)

const (
	opl4NativeClock = opl4Rate * masterclock.Denominator
	// YMF278B Application Manual, p. 48: FM pitch is calculated at
	// master clock / 684. Wave and the digital output use / 768.
	opl4FMDivider         = 684
	opl4WaveDivider       = 768
	opl4FMClock           = opl4NativeClock * opl4WaveDivider
	opl4FMPeriod          = masterclock.Numerator * opl4FMDivider
	opl4FMResamplePhases  = 57 // 768 / 684 = 64 / 57
	opl4FMResampleAdvance = 64
	opl4FMPrefilterDelay  = (oplFMRateFactor - 1) * oplFMDecimationDelay
	// Round the combined FIR delay up to a whole DAC frame, then
	// adjust the fractional kernel positions to that exact delay.
	opl4MixDelay      = ((pcmFIRTaps/2+opl4FMPrefilterDelay)*opl4FMResamplePhases + opl4FMResampleAdvance - 1) / opl4FMResampleAdvance
	opl4FMPhaseOffset = opl4MixDelay*opl4FMResampleAdvance - (pcmFIRTaps/2+opl4FMPrefilterDelay)*opl4FMResamplePhases
)

var opl4FMNativeClock = newNativePCMClock(opl4FMClock, opl4FMPeriod)

// The internal FM-to-Wave converter has 57 distinct fractional phases.
// Its hardware filter is undocumented. Use the existing Blackman-windowed
// sinc kernel, with a cutoff at 21 kHz and an exact common FM/Wave delay.
var opl4FMKernels = sync.OnceValue(func() *[opl4FMResamplePhases][pcmFIRTaps]int32 {
	kernels := new([opl4FMResamplePhases][pcmFIRTaps]int32)
	const bandwidth = (2 * 21_000.0 / opl4Rate) * opl4FMResamplePhases / opl4FMResampleAdvance
	var weights [pcmFIRTaps]float64
	for phase := range kernels {
		position := float64(phase-opl4FMPhaseOffset) / opl4FMResamplePhases
		fillPCMKernel(kernels[phase][:], weights[:], position, bandwidth)
	}
	return kernels
})

type opl4Resampling struct {
	clock, phases, advance uint64
	kernels                [][pcmFIRTaps]int32
}

var moonSoundKernels sync.Map // uint32 -> *opl4Resampling

func moonSoundResampling(rate uint32) *opl4Resampling {
	if cached, ok := moonSoundKernels.Load(rate); ok {
		return cached.(*opl4Resampling)
	}
	converter := &opl4Resampling{clock: uint64(rate) * masterclock.Denominator}
	if rate != opl4Rate {
		a, b := rate, uint32(opl4Rate)
		for b != 0 {
			a, b = b, a%b
		}
		converter.phases = uint64(rate / a)
		converter.advance = uint64(opl4Rate / a)
		converter.kernels = pcmResampleKernels(opl4Rate, rate, int(converter.phases))
	}
	result, _ := moonSoundKernels.LoadOrStore(rate, converter)
	return result.(*opl4Resampling)
}

type moonSoundOutput struct {
	converter *opl4Resampling
	phase     uint64
	stereoPCMQueue
}

// advance consumes a master-clock span ending at or before the next native
// sample edge. The history contains the samples available over that span.
func (o *moonSoundOutput) advance(ticks, nativePhase uint64, history *pcmHistory) {
	converter := o.converter
	elapsed := ticks * converter.clock
	next := masterclock.Numerator - o.phase
	for next <= elapsed {
		var sample [2]float32
		if converter.kernels == nil {
			sample = history.hold(0)
		} else if history.active != 0 {
			// Use the fractional native position at the rational output
			// edge. The endpoint also covers a native edge rounded to
			// the same whole master tick.
			phase := (nativePhase*converter.phases + next*converter.advance + masterclock.Numerator/2) / masterclock.Numerator
			sample = history.interpolate(0, &converter.kernels[min(phase, converter.phases)])
		}
		o.push(sample)
		next += masterclock.Numerator
	}
	o.phase = elapsed + masterclock.Numerator - next
}
