package audio

import (
	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/pcm"
)

const (
	mp3ResamplePhases = 1024
	mp3HostFrame      = masterclock.Numerator * mp3PlaybackRate
)

// The FIFO and SCI playback time retain their 48 kHz board clock. The output
// takes each decoded PCM sample once and converts it directly to the mix rate.
type mp3Output struct {
	stereoPCMQueue
	history              pcmHistory
	tone                 mp3Tone
	kernels              [][pcmFIRTaps]int32
	inputRate, rate      uint32
	channels             int
	needsSample, playing bool
	tailPhase            uint32

	origin, produced uint64

	// Output phase uses mp3HostFrame units per mix sample. Each board
	// interval advances by masterclock.Numerator * rate in those units.
	interval, skip, phase uint64
	nativeInterval        uint64
	phaseScale            float64
}

func newMP3Output(now uint64, rate uint32, capacity int) *mp3Output {
	// Master ticks generally attach partway through an interval. Discard
	// that prefix and prequeue enough silence to cover the board interval
	// still in progress when the mixer requests its next block.
	skip := now % masterclock.Numerator * (mp3PlaybackRate * masterclock.Denominator) % masterclock.Numerator
	o := &mp3Output{
		stereoPCMQueue: newStereoPCMQueue(capacity),
		origin:         now, rate: rate,
		interval: masterclock.Numerator * uint64(rate), skip: skip * uint64(rate),
	}
	o.nativeInterval = o.interval * mp3PlaybackRate
	o.phaseScale = mp3ResamplePhases / float64(o.nativeInterval)
	o.queueSilence((uint64(rate) + mp3PlaybackRate - 1) / mp3PlaybackRate)
	return o
}

func (o *mp3Output) play(p *MP3MSX) {
	frame := p.current
	if o.inputRate != frame.rate || o.channels != frame.channels {
		o.inputRate, o.channels = frame.rate, frame.channels
		o.kernels = nil
		if frame.rate != o.rate {
			o.kernels = pcmResampleKernels(frame.rate, o.rate, mp3ResamplePhases)
		}
		o.playing = false
	}
	if !o.playing {
		o.history = pcmHistory{}
		o.needsSample, o.playing = true, true
	}
	if o.needsSample {
		o.history.push([2]int16{frame.samples[p.at], frame.samples[p.at+frame.channels-1]})
		o.needsSample = false
	}
	o.render(p.phase, p)
}

func (o *mp3Output) render(boardPhase uint32, p *MP3MSX) {
	elapsed := o.interval - o.skip
	next := mp3HostFrame - o.phase
	for next <= elapsed {
		position := uint64(boardPhase)*o.interval + (o.skip+next)*uint64(o.inputRate)
		// Use one extra native sample of delay so the window stays within
		// the decoded samples even at an edge in this board interval.
		offset := 1
		if position >= o.nativeInterval {
			offset = 0
			position -= o.nativeInterval
		}
		var sample [2]float32
		if o.kernels == nil {
			sample = o.history.hold(offset)
		} else if o.history.active != 0 {
			phase := int(float64(position)*o.phaseScale + 0.5)
			sample = o.history.interpolate(offset, &o.kernels[phase])
		}
		sample[0], sample[1] = p.i2c.sample(
			sample[0]*float32(p.decoderGain[0]), sample[1]*float32(p.decoderGain[1]),
		)
		if o.tone.active() {
			sample = o.tone.process(sample)
		}
		o.push(sample)
		o.produced++
		next += mp3HostFrame
	}
	o.phase = elapsed + mp3HostFrame - next
	o.skip = 0
}

func (o *mp3Output) silence(boardFrames uint64, p *MP3MSX) {
	if o.playing {
		o.playing = false
		o.tailPhase = p.phase
		o.needsSample = true
	}
	// Drain the FIR and tone response across a natural end of stream.
	// An idle cartridge can advance in bulk.
	for boardFrames != 0 && (o.history.active != 0 || o.tone.pending()) {
		if o.needsSample {
			o.history.push([2]int16{})
		}
		o.render(o.tailPhase, p)
		o.tailPhase += o.inputRate
		o.needsSample = o.tailPhase >= mp3PlaybackRate
		if o.needsSample {
			o.tailPhase -= mp3PlaybackRate
		}
		boardFrames--
	}
	if boardFrames == 0 {
		return
	}
	// Keep the fractional remainder without multiplying an arbitrarily
	// long idle interval by both the rate and the master-clock constant.
	count := pcm.MulDiv64(boardFrames, uint64(o.rate), mp3PlaybackRate)
	remainder := boardFrames % mp3PlaybackRate * uint64(o.rate) % mp3PlaybackRate
	phase := o.phase + remainder*masterclock.Numerator
	if phase < o.skip {
		// The skipped prefix can span more than one mix frame.
		borrow := (o.skip - phase + mp3HostFrame - 1) / mp3HostFrame
		count -= borrow
		phase += borrow * mp3HostFrame
	}
	phase -= o.skip
	o.queueSilence(count + phase/mp3HostFrame)
	o.phase, o.skip = phase%mp3HostFrame, 0
}

func (o *mp3Output) queueSilence(count uint64) {
	o.produced += count
	if count >= uint64(len(o.samples)) {
		clear(o.samples)
		o.head, o.tail, o.count = 0, 0, len(o.samples)
		return
	}
	for range count {
		o.push([2]float32{})
	}
}

func (o *mp3Output) reset(now uint64) {
	o.playing = false
	o.history = pcmHistory{}
	o.tone.bass.state = [2]float64{}
	o.tone.treble.state = [2]float64{}
	// Advance can enqueue a short look-ahead to cover an incomplete board
	// interval. Flush those samples while retaining audio before the reset.
	due := pcm.MulDiv64(now-o.origin, uint64(o.rate)*masterclock.Denominator, masterclock.Numerator)
	for i := due; i < o.produced && i-due < uint64(o.count); i++ {
		at := (o.tail - 1 - int(i-due) + len(o.samples)) % len(o.samples)
		o.samples[at] = [2]float32{}
	}
}
