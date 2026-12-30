package audio

import (
	"sync"

	"go.one-one.info/emulation/masterclock"
)

const (
	fmPCMPhases        = 2048
	fmPCMHistoryFrames = 512
)

// nativePCMClock expresses native frames per master tick as a reduced ratio.
type nativePCMClock struct {
	numerator, denominator uint64
}

func newNativePCMClock(numerator, denominator uint64) nativePCMClock {
	a, b := numerator, denominator
	for b != 0 {
		a, b = b, a%b
	}
	return nativePCMClock{numerator / a, denominator / a}
}

func (c nativePCMClock) phase(tick uint64) uint64 {
	return tick % c.denominator * c.numerator % c.denominator
}

type fmPCMKernelKey struct {
	clock nativePCMClock
	rate  uint32
}

type fmPCMKernel struct {
	taps    int
	weights []int32
}

var fmPCMKernels sync.Map // fmPCMKernelKey -> *fmPCMKernel

func fmPCMResampling(clock nativePCMClock, rate uint32) *fmPCMKernel {
	key := fmPCMKernelKey{clock, rate}
	if cached, ok := fmPCMKernels.Load(key); ok {
		return cached.(*fmPCMKernel)
	}
	input := float64(clock.numerator*masterclock.Numerator) / float64(clock.denominator*masterclock.Denominator)
	ratio := min(1.0, float64(rate)/input)
	// With the cutoff at 45% of the smaller sample rate, at least
	// 64 native taps per ratio provide a Blackman transition band up
	// to the smaller Nyquist limit, even for the 166.7 kHz OPNA stream.
	taps := pcmFIRTaps
	for float64(taps)*ratio < pcmFIRTaps {
		taps *= 2
	}
	if taps > fmPCMHistoryFrames {
		panic("FM resampler exceeds native history")
	}
	kernel := &fmPCMKernel{taps: taps, weights: make([]int32, (fmPCMPhases+1)*taps)}
	scratch := make([]float64, taps)
	for phase := range fmPCMPhases + 1 {
		fillPCMKernel(kernel.weights[phase*taps:(phase+1)*taps], scratch, float64(phase)/fmPCMPhases, 0.9*ratio)
	}
	cached, _ := fmPCMKernels.LoadOrStore(key, kernel)
	return cached.(*fmPCMKernel)
}

// fmPCM keeps native history across detach and reattach. A detached device
// clocks its synthesis as before so the next attachment resumes its phase.
type fmPCM struct {
	history  pcmHistory
	output   *nativePCMOutput
	disabled bool
}

func (p *fmPCM) push(sample [2]int16) {
	p.pushWide([2]int32{int32(sample[0]), int32(sample[1])})
}

func (p *fmPCM) pushWide(sample [2]int32) {
	if !p.disabled {
		p.history.frames = fmPCMHistoryFrames
		p.history.pushWide(sample)
	}
}

func (p *fmPCM) advance(from, to uint64) {
	if p.output != nil && to > from {
		p.output.advance(to-from, p.output.clock.phase(from), &p.history)
	}
}

func (p *fmPCM) attach(clock nativePCMClock, rate uint32, capacity int, mono bool) *nativePCMOutput {
	p.output = &nativePCMOutput{
		clock: clock, rateFactor: uint64(rate) * masterclock.Denominator,
		kernel: fmPCMResampling(clock, rate), mono: mono,
		stereoPCMQueue: newStereoPCMQueue(capacity),
	}
	p.output.phaseDenominator = clock.denominator * p.output.rateFactor
	return p.output
}

type nativePCMOutput struct {
	stereoPCMQueue
	clock                               nativePCMClock
	rateFactor, phase, phaseDenominator uint64
	kernel                              *fmPCMKernel
	mono                                bool
}

// The caller supplies spans ending at or before the next native edge. Output
// frame timestamps and the fractional native position both use integer ratios.
func (o *nativePCMOutput) advance(ticks, nativePhase uint64, history *pcmHistory) {
	elapsed := ticks * o.rateFactor
	next := masterclock.Numerator - o.phase
	for next <= elapsed {
		var sample [2]float32
		if history.active != 0 {
			position := nativePhase*o.rateFactor + next*o.clock.numerator
			// A fractional master-clock edge may be rounded up by the
			// chip. Use the end of the current native interval there.
			phase := min(fmPCMPhases, (position*fmPCMPhases+o.phaseDenominator/2)/o.phaseDenominator)
			taps := o.kernel.taps
			kernel := o.kernel.weights[int(phase)*taps : int(phase)*taps+taps]
			sample = history.interpolateFM(kernel, o.mono)
		}
		o.push(sample)
		next += masterclock.Numerator
	}
	o.phase = elapsed + masterclock.Numerator - next
}

func (h *pcmHistory) interpolateFM(kernel []int32, mono bool) [2]float32 {
	samples := h.samples[h.head : h.head+len(kernel)]
	var left, right int64
	if mono {
		for i, coefficient := range kernel {
			left += int64(samples[i][0]) * int64(coefficient)
		}
	} else {
		for i, coefficient := range kernel {
			left += int64(samples[i][0]) * int64(coefficient)
			right += int64(samples[i][1]) * int64(coefficient)
		}
	}
	return [2]float32{float32(left) / pcmFIRUnit, float32(right) / pcmFIRUnit}
}
