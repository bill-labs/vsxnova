package audio

import (
	"go.one-one.info/emulation/ay"
	"go.one-one.info/vsxnova/internal/pcmmix"
	"go.one-one.info/pcm"
)

// Darky's two PT2322s receive all six PSG DAC outputs. Read each voice once,
// remove its DC component, and feed the independently programmed mixers.
// Queue the result on the machine's PCM grid before applying a controller
// change; other sound devices need not advance to that earlier timestamp.
type darkyOutput struct {
	stereoPCMQueue
	voices     [6]pcm.Source
	coupling   [6]ay.OutputCoupling
	settled    [6]bool
	lastDAC    [6]int16
	mixers     [2]pt2322Output
	factoryROM *DarkyFactoryROM
	fx         *darkyFXOutput
	fxSelected bool
	rate       uint32
	gain       float64
	produced   uint64
	scratch    [pcmmix.BlockFrames]int16
	block      [pcmmix.BlockFrames][2]float64
}

func (d *darky) attach(rate uint32, capacity int, gain float64) *darkyOutput {
	o := &darkyOutput{
		stereoPCMQueue: newStereoPCMQueue(capacity),
		factoryROM:     d.factoryROM,
		rate:           rate,
		gain:           gain * ay.BandlimitedDACScale,
	}
	for bank, chip := range d.chips {
		chip.AttachBandlimitedDACRenderer(rate, capacity)
		for voice, source := range chip.Sources() {
			i := bank*3 + voice
			o.voices[i] = source
			o.coupling[i] = ay.NewOutputCoupling(rate, psgCouplingHz)
			o.settled[i] = true
		}
	}
	for side, settings := range d.mixers {
		o.mixers[side].configure(settings, rate, o.gain)
	}
	o.configureFX(d.darkySettings, &d.eeprom, true)
	return o
}

func (d *darky) renderUntil(r *renderer, masterTick uint64) {
	tick := r.ayTick(masterTick)
	for _, chip := range d.chips {
		chip.Tic(tick)
	}
	o := r.darky
	target := pcm.MulDiv64(tick, uint64(o.rate)*ay.ClockDenominator, ay.ClockNumerator)
	for o.produced < target {
		count := int(min(target-o.produced, pcmmix.BlockFrames))
		count = pcmmix.Mono(o.voices[:]).Available(count)
		if count == 0 {
			break
		}
		o.render(count)
		o.produced += uint64(count)
	}
}

func (o *darkyOutput) render(count int) {
	block := o.block[:count]
	clear(block)
	left, right := &o.mixers[0], &o.mixers[1]
	scratch := o.scratch[:count]
	for voice, source := range o.voices {
		got := source.Receive(scratch, count)
		if got == 0 {
			continue
		}
		tonePath := voice < 2 && (left.toneActive || right.toneActive)
		// Once the coupling capacitor has settled to a constant DAC level,
		// identical input samples are exactly silent. Continue draining the
		// source, but skip gain and coupling work until its signal changes.
		if !tonePath && o.settled[voice] && constantDAC(scratch[:got], o.lastDAC[voice]) {
			continue
		}
		coupling := &o.coupling[voice]
		var level float64
		if tonePath {
			for i, sample := range scratch[:got] {
				level = coupling.Process(float64(sample))
				block[i][0] += left.toneSample(voice, level)
				block[i][1] += right.toneSample(voice, level)
			}
		} else {
			lgain, rgain := left.gain[voice], right.gain[voice]
			for i, sample := range scratch[:got] {
				level = coupling.Process(float64(sample))
				block[i][0] += level * lgain
				block[i][1] += level * rgain
			}
		}
		o.lastDAC[voice] = scratch[got-1]
		o.settled[voice] = level == 0
	}
	if o.fxSelected {
		o.fx.render(block)
	} else if o.fx != nil {
		o.fx.advanceIdle(count)
	}
	for _, sample := range block {
		o.push([2]float32{float32(sample[0]), float32(sample[1])})
	}
}

func constantDAC(samples []int16, value int16) bool {
	for _, sample := range samples {
		if sample != value {
			return false
		}
	}
	return true
}
