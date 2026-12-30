package audio

import (
	"go.one-one.info/emulation/ay"
	"go.one-one.info/vsxnova/internal/pcmmix"
	sn "go.one-one.info/sn-go"
)

// Panasonic FS-A1GT Technical Guide No. 107, pp. 16, 41-42, 60-62.
// The normalized mono board output maps one volt peak to 32767 mixer units.
// Each gain describes an input of the IC8 summing amplifier. The PCM
// renderer already includes the common R55/C51 pole and the MUTE switch.
const (
	gtMixerFeedbackOhms = 39_000.0
	gtMixerFeedbackCap  = 560e-12
	gtPSGInputOhms      = 56_000.0
	gtSlotInputOhms     = 47_000.0
	gtClickInputOhms    = 270_000.0
	gtInputCap          = 0.1e-6
	gtPSGVoiceVolts     = 1.2 / 3 // approximate service waveform, three DACs
	gtPSGGain           = -gtPSGVoiceVolts * gtMixerFeedbackOhms / gtPSGInputOhms
	gtKeyClickGain      = 5 * gtMixerFeedbackOhms / gtClickInputOhms
	gtSlotPeakVolts     = 0.616 // nominal -5 dBm sine into the 600-ohm reference
	gtSlotGain          = -gtSlotPeakVolts * gtMixerFeedbackOhms / gtSlotInputOhms
	gtPCMPeakVolts      = 3.5 // nominal bipolar DAC amplifier swing
	gtPCMGain           = gtPCMPeakVolts * 47_000 / (39_000 + 4_700) * gtMixerFeedbackOhms / 150_000
	gtOutputLoadOhms    = 47_000.0 // nominal external high-impedance line input
	gtOutputCap         = 1e-6
	gtFMSeriesOhms      = 4_700.0 // R13/R15 and R17/R18
	gtFMFilterCap       = 33e-9   // C17/C18
	gtFMCouplingCap     = 1e-6    // C44, shared across MO/RO
	gtFMFeedbackOhms    = 56_000.0
	gtFMFeedbackCap     = 470e-12
	gtFMInputOhms       = 39_000.0 // R47 in the service guide and parts list
	gtFMDACPeakVolts    = 0.8      // Yamaha nominal 1.6 Vpp at 2.2 kOhm
	gtFMScanSlots       = 18
	gtFMDACUnits        = 2048
)

// Each input reaches the summing amplifier through a coupling capacitor.
// A path with real RC poles has H(s) = gain*s*taus[0]/product(1+s*tau).
// Evolve its continuous step response under held source frames, integrating
// only once at the output. The shared summing pole distributes over the
// linear input sum, as it does in the exact PCM event renderer.
type gtRCMode struct {
	weight, decay, area, state float64
}

type gtRCPath struct {
	modes  [4]gtRCMode
	count  int
	input  float64
	active bool
}

func newGTRCPath(rate uint32, gain float64, taus ...float64) gtRCPath {
	path := gtRCPath{count: len(taus)}
	for i, tau := range taus {
		weight := gain * taus[0] / tau
		for j, other := range taus {
			if i != j {
				weight /= 1 - other/tau
			}
		}
		x := 1 / (float64(rate) * tau)
		path.modes[i] = gtRCMode{weight: weight, decay: sn.FloatExp(-x), area: -sn.FloatExpm1(-x) / x}
	}
	return path
}

func (p *gtRCPath) process(input float64) float64 {
	if !p.active && input == p.input {
		return 0
	}
	delta := input - p.input
	p.input = input
	p.active = false
	var output float64
	for i := 0; i < p.count; i++ {
		mode := &p.modes[i]
		state := mode.state + delta*mode.weight
		output += state * mode.area
		state *= mode.decay
		if sn.FloatAbs(state) < 1e-8 {
			state = 0
		}
		mode.state = state
		p.active = p.active || state != 0
	}
	return output
}

func newGTFMPath(rate uint32) gtRCPath {
	// The two equal source branches (R13/C17/R15 and R17/C18/R18)
	// drive the shared C44 into virtual ground. For ideal pin voltages
	// their summed transfer has denominator 1 + s*sum + s*s*product.
	sum := gtFMSeriesOhms * (gtFMFilterCap + gtFMCouplingCap)
	product := gtFMSeriesOhms * gtFMSeriesOhms * gtFMFilterCap * gtFMCouplingCap / 2
	slow := (sum + sn.FloatSqrt(sum*sum-4*product)) / 2
	fast := product / slow
	// MO/RO samples are integrated sums in 11-bit per-slot units. Scale
	// by the scan length and the nominal pin swing before the two op-amps.
	gain := gtFMDACPeakVolts * 32767 / (gtFMScanSlots * gtFMDACUnits)
	gain *= gtFMFeedbackOhms * gtFMCouplingCap / (2 * slow)
	gain *= gtMixerFeedbackOhms / gtFMInputOhms
	return newGTRCPath(rate, gain, slow, fast, gtFMFeedbackOhms*gtFMFeedbackCap, gtMixerFeedbackOhms*gtMixerFeedbackCap)
}

type turboRMixer struct {
	fm, psg, click gtRCPath
	slot           [2]gtRCPath
	output         [2]ay.OutputCoupling
	fmInput        [pcmmix.BlockFrames]float64
	right          [pcmmix.BlockFrames]float64
}

func newTurboRMixer(rate uint32) *turboRMixer {
	const mixerTau = gtMixerFeedbackOhms * gtMixerFeedbackCap
	m := &turboRMixer{
		fm:    newGTFMPath(rate),
		psg:   newGTRCPath(rate, gtPSGGain*ay.BandlimitedDACScale, gtInputCap*gtPSGInputOhms, mixerTau),
		click: newGTRCPath(rate, gtKeyClickGain, gtInputCap*gtClickInputOhms, mixerTau),
	}
	for i := range m.slot {
		m.slot[i] = newGTRCPath(rate, gtSlotGain, gtInputCap*gtSlotInputOhms, mixerTau)
		m.output[i] = ay.NewOutputCoupling(rate, 1/(2*sn.Pi*gtOutputLoadOhms*gtOutputCap))
	}
	return m
}

// mix consumes the mono cartridge bus already accumulated in center. The
// optional MSX-AUDIO stereo routing preserves an independent right-channel
// OPLL path. External stereo line outputs are added by renderer.mix later.
func (m *turboRMixer) mix(r *renderer, count int) {
	center := r.center[:count]
	right := m.right[:count]
	fm := m.fmInput[:count]
	scratch := r.scratch[:count]
	clear(right)
	clear(fm)
	fmSide := center
	if r.msxAudioStereo {
		fmSide = right
	}
	if pac := r.opll[fmPACOPLL]; pac != nil {
		pac.mixMono(fmSide, 1)
	}
	if r.msxAudio != nil && !r.msxAudioStereo {
		r.msxAudio.mixMono(center, 1)
	}
	for i := range center {
		center[i] = m.slot[0].process(center[i])
	}
	if r.msxAudioStereo {
		for i := range right {
			right[i] = m.slot[1].process(right[i])
		}
	}
	if opll := r.opll[builtinOPLL]; opll != nil {
		opll.mixMono(fm, 1)
		for i, sample := range fm {
			fmSide[i] += m.fm.process(sample)
		}
	}
	r.psg.voices.Sum(fm, 1, scratch)
	for i, sample := range fm {
		center[i] += m.psg.process(sample)
	}
	got := r.keyClick.signal.Source().Receive(scratch, count)
	for i, sample := range scratch[:got] {
		center[i] += m.click.process(float64(sample))
	}
	r.gate.apply(center, scratch)
	clear(fm)
	r.dac.mixMono(fm, 1)
	for i, sample := range center {
		mono := sample + gtPCMGain*fm[i]
		r.stereo[2*i] = m.output[0].Process(mono)
		r.stereo[2*i+1] = m.output[1].Process(mono + right[i]*float64(scratch[i])/32767)
	}
}
