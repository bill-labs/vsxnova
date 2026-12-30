package audio

import (
	"sync"

	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

const (
	pcmFIRTaps = 64
	pcmFIRUnit = 1 << 24
	// Also retain the preceding FIR window for consumers with delayed input.
	pcmHistoryFrames = 2 * pcmFIRTaps
)

type pcmKernelKey struct {
	inputRate, outputRate uint32
	phases                int
}

var pcmKernels sync.Map // pcmKernelKey -> [][pcmFIRTaps]int32

func pcmResampleKernels(inputRate, outputRate uint32, phases int) [][pcmFIRTaps]int32 {
	key := pcmKernelKey{inputRate, outputRate, phases}
	if cached, ok := pcmKernels.Load(key); ok {
		return cached.([][pcmFIRTaps]int32)
	}
	kernels := make([][pcmFIRTaps]int32, phases+1)
	fillPCMKernels(kernels, inputRate, outputRate)
	cached, _ := pcmKernels.LoadOrStore(key, kernels)
	return cached.([][pcmFIRTaps]int32)
}

// Each phase is a low-pass sinc with a Blackman window. The symmetric
// kernel is delayed by half its length to use only available native samples.
func fillPCMKernels(kernels [][pcmFIRTaps]int32, inputRate, outputRate uint32) {
	bandwidth := (2 * 21_000.0 / 44_100) * float64(min(inputRate, outputRate)) / float64(inputRate)
	var weights [pcmFIRTaps]float64
	for phase := range kernels {
		fillPCMKernel(kernels[phase][:], weights[:], float64(phase)/float64(len(kernels)-1), bandwidth)
	}
}

// fillPCMKernel is shared by the fixed and rate-adaptive native PCM filters.
func fillPCMKernel(kernel []int32, weights []float64, phase, bandwidth float64) {
	delay := len(kernel) / 2
	var sum float64
	for tap := range kernel {
		x := float64(tap-delay) + phase
		angle := sn.Pi * x
		sinc := bandwidth
		if angle != 0 {
			sinc = sn.FloatSin(bandwidth*angle) / angle
		}
		window := 0.42 + 0.5*sn.FloatCos(angle/float64(delay)) + 0.08*sn.FloatCos(2*angle/float64(delay))
		weights[tap] = sinc * window
		sum += weights[tap]
	}
	// Enforce unity DC gain after quantizing each phase.
	remainder := int32(pcmFIRUnit)
	for tap, weight := range weights {
		kernel[tap] = int32(sn.FloatRound(weight * pcmFIRUnit / sum))
		remainder -= kernel[tap]
	}
	kernel[delay] += remainder
}

type pcmHistory struct {
	// Mirror the ring so that both channels can use a contiguous dot product.
	samples [2 * fmPCMHistoryFrames][2]int32
	frames  int // zero selects the fixed 128-frame history
	head    int
	active  int
}

func (h *pcmHistory) push(sample [2]int16) {
	h.pushWide([2]int32{int32(sample[0]), int32(sample[1])})
}

func (h *pcmHistory) pushWide(sample [2]int32) {
	frames := max(h.frames, pcmHistoryFrames)
	h.head = (h.head - 1) & (frames - 1)
	old := h.samples[h.head]
	if old == sample {
		return
	}
	if old != [2]int32{} {
		h.active--
	}
	if sample != [2]int32{} {
		h.active++
	}
	h.samples[h.head], h.samples[h.head+frames] = sample, sample
}

func (h *pcmHistory) convolve(offset int, kernel *[pcmFIRTaps]int32) (left, right int64) {
	samples := (*[pcmFIRTaps][2]int32)(h.samples[h.head+offset:])
	for tap, coefficient := range kernel {
		sample := samples[tap]
		left += int64(sample[0]) * int64(coefficient)
		right += int64(sample[1]) * int64(coefficient)
	}
	return
}

func (h *pcmHistory) interpolate(offset int, kernel *[pcmFIRTaps]int32) [2]float32 {
	left, right := h.convolve(offset, kernel)
	return [2]float32{float32(left) / pcmFIRUnit, float32(right) / pcmFIRUnit}
}

func (h *pcmHistory) hold(offset int) [2]float32 {
	sample := h.samples[h.head+offset]
	return [2]float32{float32(sample[0]), float32(sample[1])}
}

type stereoPCMQueue struct {
	samples           [][2]float32
	head, tail, count int
}

func newStereoPCMQueue(capacity int) stereoPCMQueue {
	return stereoPCMQueue{samples: make([][2]float32, capacity)}
}

func (q *stereoPCMQueue) push(sample [2]float32) {
	q.samples[q.tail] = sample
	q.tail++
	if q.tail == len(q.samples) {
		q.tail = 0
	}
	if q.count == len(q.samples) {
		q.head = q.tail
	} else {
		q.count++
	}
}

func (q *stereoPCMQueue) mixMono(dst []float64, stride int) {
	for i := 0; i < len(dst); i += stride {
		dst[i] += float64(q.samples[q.head][0])
		q.head++
		if q.head == len(q.samples) {
			q.head = 0
		}
		q.count--
	}
}

func (o *stereoPCMQueue) mix(stereo []float64) {
	for i := 0; i < len(stereo); i += 2 {
		sample := o.samples[o.head]
		stereo[i] += float64(sample[0])
		stereo[i+1] += float64(sample[1])
		o.head++
		if o.head == len(o.samples) {
			o.head = 0
		}
	}
	o.count -= len(stereo) / 2
}

// bandlimitedPCMRenderer maps master-clock DAC edges onto the shared PCM
// reconstruction grid. Timing and sample values remain the chip's own.
type bandlimitedPCMRenderer struct {
	generator  *pcm.Generator
	dac        *pcm.BandlimitedDAC
	rateFactor uint64
	maxSpan    uint64
}

func newBandlimitedPCMRenderer(rate uint32, capacity int, scale int) *bandlimitedPCMRenderer {
	generator := pcm.NewGenerator(rate, capacity)
	rateFactor := uint64(rate) * masterclock.Denominator
	return &bandlimitedPCMRenderer{
		generator:  generator,
		dac:        pcm.NewBandlimitedDAC(generator, masterclock.Numerator, scale),
		rateFactor: rateFactor,
		maxSpan:    sn.MaxUint64 / rateFactor,
	}
}

func (r *bandlimitedPCMRenderer) integrate(ticks uint64, sample int16) {
	for ticks != 0 {
		span := min(ticks, r.maxSpan)
		r.dac.Advance(sample, span*r.rateFactor)
		ticks -= span
	}
}
