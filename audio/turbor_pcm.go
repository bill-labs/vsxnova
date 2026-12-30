package audio

import (
	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/pcm"
)

const (
	pcmDouble = 1 << iota
	pcmSoundOn
	pcmFilter
	pcmMicrophone
	pcmHold

	// S1990 measurements give 228 base Z80 clocks per PCM counter edge.
	// Each base Z80 clock is 16 master ticks, in all CPU modes.
	pcmPeriodTicks uint64 = 228 * 16
)

// PCMInput supplies an ideal unsigned 8-bit microphone level at a reference
// master timestamp. Nil means a disconnected, silent input (midpoint 128).
// The machine lane owns both the binding and calls; no host capture is opened.
type PCMInput func(masterTick uint64) byte

// TurboRPCM implements the digital A4/A5 DAC, sample/hold and comparator.
// The CPU performs successive approximation; A4 reads only the 2-bit counter.
// Playback uses the FS-A1GT analog filter. The input comparator retains its
// ideal sample level until the recording path is modeled.
type TurboRPCM struct {
	control       byte
	data, dac     byte
	held          byte
	queued        bool
	counterOrigin uint64 // divider edge at or before the latest CT clear
	last          uint64
	input         PCMInput
	renderer      *pcmRenderer
	syncMix       func(uint64)
}

func newTurboRPCM(syncMix func(uint64)) *TurboRPCM {
	return &TurboRPCM{held: 128, syncMix: syncMix}
}

func (p *TurboRPCM) SetInput(input PCMInput, now uint64) {
	p.Advance(now)
	p.input = input
}

func (p *TurboRPCM) microphone(now uint64) byte {
	if p.input != nil {
		return p.input(now)
	}
	return 128
}

func (p *TurboRPCM) filterInput(now uint64) byte {
	if p.control&pcmMicrophone != 0 {
		return p.microphone(now)
	}
	return p.dac
}

func (p *TurboRPCM) sampleInput(now uint64) byte {
	if p.control&pcmFilter == 0 {
		return 128 // analog reference ground, represented in offset binary
	}
	return p.filterInput(now)
}

func (p *TurboRPCM) Read(port byte, now uint64) byte {
	p.Advance(now)
	if port == 0xa4 {
		elapsed := now - p.counterOrigin
		return byte(elapsed/pcmPeriodTicks) & 3
	}
	sample := p.held
	if p.control&pcmHold == 0 {
		sample = p.sampleInput(now)
	}
	value := p.control
	if p.dac <= sample { // the original Japanese Datapack includes equality
		value |= 0x80
	}
	return value
}

func (p *TurboRPCM) Write(port, value byte, now uint64) {
	p.Advance(now)
	if port == 0xa4 {
		p.data = value
		if p.control&pcmDouble != 0 {
			// Clearing CT retains the divider phase. All writes between
			// successive divider edges share the same DAC latch time.
			p.counterOrigin, p.queued = now-now%pcmPeriodTicks, true
		} else {
			p.dac = value
		}
		return
	}
	value &= 0x1f
	if (value^p.control)&pcmSoundOn != 0 {
		// Publish the old interval before changing the gain of the entire
		// machine mix. Other host mixer voices are outside this sound graph.
		p.syncMix(now)
	}
	previous := p.control
	p.control = value
	if previous&pcmHold == 0 && value&pcmHold != 0 {
		p.held = p.sampleInput(now)
	}
	if previous&pcmDouble != 0 && value&pcmDouble == 0 {
		// Single-buffer mode bypasses the second DAC latch. The most recent
		// data becomes visible without resetting the free-running counter.
		p.dac, p.queued = p.data, false
	}
}

func (p *TurboRPCM) soundOn() bool { return p.control&pcmSoundOn != 0 }

// Advance is lazy and independent of CPU speed, sound attachment and callbacks.
// A pending DAC latch has just one changing edge; later counter edges repeat it.
func (p *TurboRPCM) Advance(now uint64) {
	if now < p.last {
		return
	}
	if p.queued {
		edge := p.counterOrigin + pcmPeriodTicks
		if edge <= now {
			p.renderUntil(edge)
			p.dac, p.queued = p.data, false
		}
	}
	p.renderUntil(now)
	p.last = now
}

func (p *TurboRPCM) attachRenderer(now uint64, rate uint32, capacity int) *pcmRenderer {
	p.Advance(now)
	sample := pcmDACSample(p.filterInput(now))
	p.renderer = &pcmRenderer{
		stereoPCMQueue: newStereoPCMQueue(capacity),
		origin:         now, last: now, rate: rate,
		sample: sample, enabled: p.soundOn(),
		filter: turboRPCMFilter{table: turboRPCMFilterForRate(rate), input: sample},
	}
	return p.renderer
}

type pcmRenderer struct {
	stereoPCMQueue
	origin, last uint64
	frames       uint64
	phase, span  uint64
	rate         uint32
	sample       int64
	enabled      bool
	accumulator  float64
	filter       turboRPCMFilter
}

func (r *pcmRenderer) flushSpan() {
	if r.span == 0 {
		return
	}
	area := r.filter.integrate(r.span, r.sample)
	if r.enabled {
		r.accumulator += area
	}
	r.span = 0
}

func (r *pcmRenderer) integrateSpan(span uint64, sample int64, enabled bool) {
	if sample != r.sample || enabled != r.enabled {
		r.flushSpan()
		r.sample, r.enabled = sample, enabled
	}
	r.span += span
	r.phase += span
	if r.phase == masterclock.Numerator {
		r.flushSpan()
		r.frames++
		// A resonant analog filter can exceed the nominal DAC range.
		// Keep the full signal in the shared wide mix until final output.
		value := float32(r.accumulator)
		r.push([2]float32{value, value})
		r.phase, r.accumulator = 0, 0
	}
}

func pcmDACSample(value byte) int64 {
	return int64(int(value)-128) * 32767 / 128
}

func (p *TurboRPCM) renderUntil(now uint64) {
	r := p.renderer
	if r == nil || now <= r.last {
		return
	}
	clock := uint64(r.rate) * masterclock.Denominator
	remaining := (now - r.last) * clock
	for remaining != 0 {
		span := min(remaining, masterclock.Numerator-r.phase)
		value := p.dac
		if p.control&pcmMicrophone != 0 {
			// Monitor input on a fixed output-frame grid, so callback chunking
			// never changes which input timestamps are sampled.
			at := r.origin + pcm.MulDiv64(r.frames, masterclock.Numerator, clock)
			value = p.microphone(at)
		}
		// Use the same symmetric full scale as AY and the shared mix graph;
		// its peak normalization uses 32767 for both polarities.
		r.integrateSpan(span, pcmDACSample(value), p.soundOn())
		remaining -= span
	}
	r.last = now
}
