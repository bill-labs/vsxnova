package audio

import (
	"sync"

	"go.one-one.info/emulation/masterclock"
	sn "go.one-one.info/sn-go"
)

// FS-A1GT Technical Guide, main board sheet 3/3: IC8 input pole
// (R32/C31), the R33-R36/C32-C35 network and the PCM contribution to
// the summing amplifier (R55/C51). The ideal unity-DC-gain transfer
// function and component values are derived in docs/turbor-pcm-audit.md.
// For a unit step, y(t) = 1 + real(sum(residue * exp(pole*t))).
// The complex entry includes the conjugate pole's contribution.
var turboRPCMPoles = [...]struct{ pole, residue complex128 }{
	{-80586.715570183644, 0.025528717518336313},
	{-45787.545787545788, -0.834761721549965},
	{-25947.067981318111, 11.849557217907002},
	{-21972.233189387632, -12.578045765610534},
	{-5117.786133137746 + 25832.562627354793i, 0.5377215517351602 + 0.08976883669510058i},
}

const turboRPCMFilterPhases = 1024

type turboRPCMFilterCoefficients struct {
	decay, area [len(turboRPCMPoles)]complex128
}

type turboRPCMFilterTable [turboRPCMFilterPhases + 1]turboRPCMFilterCoefficients

var turboRPCMFilterTables sync.Map // output rate -> *turboRPCMFilterTable

func turboRPCMFilterForRate(rate uint32) *turboRPCMFilterTable {
	if cached, ok := turboRPCMFilterTables.Load(rate); ok {
		return cached.(*turboRPCMFilterTable)
	}
	table := new(turboRPCMFilterTable)
	for i := range table {
		for j, mode := range turboRPCMPoles {
			// These fixed coefficients describe a fraction of an output
			// frame. Event times and accumulated phase remain integers.
			t := float64(i) / (turboRPCMFilterPhases * float64(rate))
			sine, cosine := sn.FloatSinCos(imag(mode.pole) * t)
			decay := complex(cosine, sine) * complex(sn.FloatExp(real(mode.pole)*t), 0)
			table[i].decay[j] = decay
			table[i].area[j] = (decay - 1) / mode.pole * complex(float64(rate), 0)
		}
	}
	cached, _ := turboRPCMFilterTables.LoadOrStore(rate, table)
	return cached.(*turboRPCMFilterTable)
}

type turboRPCMFilter struct {
	table     *turboRPCMFilterTable
	transient [len(turboRPCMPoles)]complex128
	input     int64
}

// integrate returns the integral over span in output-frame units. Only
// changes of input, MUTE or output frame edges divide the analog interval.
// The pole states are amplitudes, and remain continuous through MUTE.
func (f *turboRPCMFilter) integrate(span uint64, input int64) float64 {
	area := float64(input) * float64(span) / float64(masterclock.Numerator)
	if input == f.input && f.transient == [len(turboRPCMPoles)]complex128{} {
		return area
	}
	delta := complex(float64(input-f.input), 0)
	f.input = input
	position := span * turboRPCMFilterPhases
	index := position / masterclock.Numerator
	frac := complex(float64(position%masterclock.Numerator)/float64(masterclock.Numerator), 0)
	a := &f.table[index]
	b := &f.table[min(index+1, turboRPCMFilterPhases)]
	for i, mode := range turboRPCMPoles {
		state := f.transient[i] + delta*mode.residue
		decay := a.decay[i] + frac*(b.decay[i]-a.decay[i])
		integral := a.area[i] + frac*(b.area[i]-a.area[i])
		area += real(state * integral)
		state *= decay
		// Stop computing a tail once it is far below an output LSB.
		if sn.FloatAbs(real(state))+sn.FloatAbs(imag(state)) < 1e-8 {
			state = 0
		}
		f.transient[i] = state
	}
	return area
}
