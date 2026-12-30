// Package pcmmix provides linear PCM summation and stereo output conversion.
package pcmmix

import (
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

const BlockFrames = 1024

// Mono is a set of synchronous mono generators on the machine's output clock.
type Mono []pcm.Source

func (m Mono) Available(count int) int {
	for _, input := range m {
		count = min(count, input.Available(count))
	}
	return count
}

// Sum writes a wide sum into one channel of a strided destination.
// The caller reserves the same number of frames from all sources first.
func (m Mono) Sum(dst []float64, stride int, scratch []int16) {
	count := len(scratch)
	for i := range count {
		dst[i*stride] = 0
	}
	for _, input := range m {
		got := input.Receive(scratch, count)
		for i, sample := range scratch[:got] {
			dst[i*stride] += float64(sample)
		}
	}
}

// PCM16Output applies a fixed output gain and delivers borrowed stereo PCM.
// Inputs use signed-16 sample units with room for values above full scale.
// Callers supply complete interleaved frames in blocks of up to BlockFrames.
func PCM16Output(write func([]int16), gain float64) func([]float64) {
	var output [BlockFrames * 2]int16
	return func(mix []float64) {
		for i := 0; i < len(mix); i += 2 {
			left, right := mix[i]*gain, mix[i+1]*gain
			// A final overload uses one gain for the frame so that the
			// stereo image is preserved if the fixed headroom is exceeded.
			if peak := max(sn.FloatAbs(left), sn.FloatAbs(right)); peak > 32767 {
				scale := 32767 / peak
				left *= scale
				right *= scale
			}
			output[i], output[i+1] = int16(sn.FloatRound(left)), int16(sn.FloatRound(right))
		}
		write(output[:len(mix)])
	}
}
