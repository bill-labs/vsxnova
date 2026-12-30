package audio

import sn "go.one-one.info/sn-go"

const (
	oplFMDecimationDelay = 16 // native FM frames (32 samples at 2x)
	oplFMDecimationMid   = 2 * oplFMDecimationDelay
	oplFMDecimationUnit  = 1 << 24
)

// The 65-tap Blackman half-band FIR has a half-scale center and symmetric
// odd taps. All other even taps are zero. Normalize the odd taps to 1/4
// per side to preserve unity gain with fixed-point arithmetic.
var oplFMDecimationCoefficients = func() (coefficients [oplFMDecimationDelay]int32) {
	if oplFMRateFactor != 2 {
		return
	}
	var weights [oplFMDecimationDelay]float64
	var sum float64
	for i := range weights {
		x := sn.Pi * float64(2*i+1-oplFMDecimationMid)
		w := x / oplFMDecimationMid
		weights[i] = sn.FloatSin(x/2) / x * (0.42 + 0.5*sn.FloatCos(w) + 0.08*sn.FloatCos(2*w))
		sum += weights[i]
	}
	remainder := int32(oplFMDecimationUnit / 4)
	for i, weight := range weights {
		coefficients[i] = int32(sn.FloatRound(weight * (oplFMDecimationUnit / 4) / sum))
		remainder -= coefficients[i]
	}
	coefficients[len(coefficients)-1] += remainder
	return
}()

type oplFMDecimator struct {
	// Store twice the delayed center contribution (FM + 2*PCM). The
	// odd phase supplies the other half of the filtered FM signal.
	centers [oplFMDecimationDelay][2]int32
	odd     [2 * oplFMDecimationMid][2]int32
	head    int
	active  int
}

func (d *oplFMDecimator) step(native, midpoint, pcm [2]int) (left, right int) {
	slot := d.head & (oplFMDecimationDelay - 1)
	center := d.centers[slot]
	d.centers[slot] = [2]int32{int32(native[0] + 2*pcm[0]), int32(native[1] + 2*pcm[1])}
	leftSum, rightSum := int64(center[0])*(oplFMDecimationUnit/2), int64(center[1])*(oplFMDecimationUnit/2)
	if d.active != 0 {
		history := (*[oplFMDecimationMid][2]int32)(d.odd[d.head:])
		for i, coefficient := range &oplFMDecimationCoefficients {
			a, b := history[i], history[oplFMDecimationMid-1-i]
			leftSum += int64(a[0]+b[0]) * int64(coefficient)
			rightSum += int64(a[1]+b[1]) * int64(coefficient)
		}
	}
	// The midpoint after the current native edge is used by later
	// outputs. This keeps the FIR causal on the native output clock.
	d.head = (d.head - 1) & (oplFMDecimationMid - 1)
	sample := [2]int32{int32(midpoint[0]), int32(midpoint[1])}
	old := d.odd[d.head]
	if old != sample {
		if old != [2]int32{} {
			d.active--
		}
		if sample != [2]int32{} {
			d.active++
		}
		d.odd[d.head], d.odd[d.head+oplFMDecimationMid] = sample, sample
	}
	return int((leftSum + oplFMDecimationUnit/2) >> 24), int((rightSum + oplFMDecimationUnit/2) >> 24)
}
