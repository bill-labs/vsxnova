package audio

import (
	"go.one-one.info/emulation/ay"
	"go.one-one.info/vsxnova/internal/pcmmix"
)

// The Omega MSX analog mixer uses a 10 uF coupling capacitor and 2.2 kOhm
// PSG input resistor. This nominal corner is an initial linear board model.
const psgCouplingHz = 7.2

// In ordinary DAC units a voice ranges from zero to 32767. Reserve headroom
// for three fully aligned DAC levels per output, or nine with Darky enabled.
// The reconstruction filter can briefly overshoot, so the final limiter
// also protects the output from intersample and transition peaks.
// The gain depends only on the configured devices, not on voice activity.
const psgGain = 0.25

type psgOutput struct {
	voices   pcmmix.Mono
	coupling ay.OutputCoupling
	gain     float64
}

func attachPSG(chip *ay.AY, rate uint32, capacity int, gain float64) psgOutput {
	chip.AttachBandlimitedDACRenderer(rate, capacity)
	voices := chip.Sources()
	return psgOutput{
		voices:   voices[:],
		coupling: ay.NewOutputCoupling(rate, psgCouplingHz),
		gain:     gain * ay.BandlimitedDACScale,
	}
}

func (p *psgOutput) add(dst []float64, stride int, scratch []int16, sum []float64) {
	if len(p.voices) == 0 {
		return
	}
	p.voices.Sum(sum, 1, scratch)
	for i, sample := range sum {
		dst[i*stride] += p.gain * p.coupling.Process(sample)
	}
}
