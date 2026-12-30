package audio

import (
	"go.one-one.info/emulation/ay"
	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

// Nominal Yamaha YIS-805 key-click mixer branch. C377 and R349 set the
// coupling time constant. R425/R349 sets the gain for a normalized logic
// swing, with positive output when PC7 pulls the diode input low.
const (
	keyClickInputOhms = 47_000
	keyClickGain      = 5_600.0 / keyClickInputOhms
	keyClickCutoffHz  = 1 / (2 * sn.Pi * keyClickInputOhms * 4.7e-6)
	keyClickStep      = int16(32767)
)

type keyClickOutput struct {
	signal   *pcm.LevelSignal
	initial  int16
	coupling ay.OutputCoupling
}

func newKeyClickOutput(rate uint32, capacity int, active bool) keyClickOutput {
	output := keyClickOutput{
		signal:   pcm.NewLevelSignal(rate, capacity, masterclock.Numerator),
		coupling: ay.NewOutputCoupling(rate, keyClickCutoffHz),
	}
	if active {
		// Treat the line at attach time as already settled.
		output.initial = keyClickStep
	}
	return output
}

// SetKeyClick records whether the PPI pin is pulling the audio input low.
func (s *Sound) SetKeyClick(active bool, masterTick uint64) {
	if active == s.keyClickActive {
		return
	}
	s.keyClickActive = active
	if r := s.renderer; r != nil {
		level := -r.keyClick.initial
		if active {
			level += keyClickStep
		}
		// LevelSignal takes an integer source rate. Scale elapsed ticks by
		// the denominator to keep the rational master clock exact.
		r.keyClick.signal.SetLevel(level, r.elapsed(masterTick)*masterclock.Denominator)
	}
}

func (o *keyClickOutput) add(dst []float64, scratch []int16) {
	got := o.signal.Source().Receive(scratch, len(scratch))
	for i, sample := range scratch[:got] {
		dst[i] += keyClickGain * o.coupling.Process(float64(sample))
	}
}
