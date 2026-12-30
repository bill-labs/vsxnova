package main

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/serialstream"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost/receiver"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

const midiAudioChunk = 512

// stereoPeak holds the largest absolute PCM sample on each channel.
type stereoPeak [2]float32

func (p *stereoPeak) add(samples []float32) {
	for i, sample := range samples {
		if sample < 0 {
			sample = -sample
		}
		ch := i % 2
		if sample > p[ch] && sample <= sn.MaxFloat32 {
			p[ch] = sample
		}
	}
}

type midiInputKind uint8

const (
	midiUARTByte midiInputKind = iota
	midiSilence
	midiSynthControl
)

type midiInput struct {
	tick    uint64
	word    byteport.Word
	kind    midiInputKind
	control func(uint64) error
}

type midiMix struct {
	gainDB float64
	muted  bool
}

func (o options) midiMix() midiMix {
	return midiMix{o.midiGainDB, o.midiMuted}
}

func validMIDIGain(gainDB float64) bool { return gainDB >= -24 && gainDB <= 24 }

func (m midiMix) amplitude() float32 {
	if m.muted {
		return 0
	}
	return float32(sn.FloatPow(10, m.gainDB/20))
}

// midiAudio is a virtual external MIDI receiver. It joins the wide stereo
// mix after the hardware's analog MUTE stage.
type midiAudio struct {
	synth                     receiver.Synth
	escape                    *escapeAudio
	packets                   receiver.PacketSynth
	rate                      uint32
	trim, targetTrim          float32
	trimFrames                int
	peak                      *stereoPeak
	output                    func([]float32)
	pcm                       [midiAudioChunk * 2]float32
	queue                     [4096]midiInput
	head, count               int
	controlsQueued            int
	origin, baseFrame, frames uint64
	err                       error
}

func newMIDIAudio(synth receiver.Synth, rate uint32) *midiAudio {
	return &midiAudio{synth: synth, rate: rate}
}

func (n *midiAudio) Receive() (byteport.Word, bool)           { return byteport.Word{}, false }
func (n *midiAudio) ReceiveFrame() (serialstream.Frame, bool) { return serialstream.Frame{}, false }
func (n *midiAudio) Send(w byteport.Word) bool                { return n.SendAt(w, n.origin, 0) }
func (n *midiAudio) ResetOutput() {
	if n.controlsQueued != 0 {
		clear(n.queue[:])
	}
	n.head, n.count, n.controlsQueued = 0, 0, 0
}
func (n *midiAudio) SendAt(w byteport.Word, end, _ uint64) bool {
	if n.output == nil || n.err != nil {
		return false
	}
	if !n.enqueue(midiInput{tick: end, word: w}) {
		n.err = localize.Errorf("msx: MIDI output queue overflow")
		_ = n.synth.Reset(true)
		n.ResetOutput()
		return false
	}
	return true
}

func (n *midiAudio) enqueue(input midiInput) bool {
	if n.count == len(n.queue) {
		return false
	}
	n.queue[(n.head+n.count)%len(n.queue)] = input
	n.count++
	if input.kind == midiSynthControl {
		n.controlsQueued++
	}
	return true
}

func (n *midiAudio) queueSilence(tick uint64) bool {
	return n.enqueueControl(midiInput{tick: tick, kind: midiSilence})
}

func (n *midiAudio) enqueueControl(input midiInput) bool {
	if n.output == nil || n.err != nil {
		return false
	}
	// Host controls follow every byte already accepted from the guest.
	if n.count != 0 {
		last := n.queue[(n.head+n.count-1)%len(n.queue)]
		if last.kind == midiSilence && input.kind == midiSilence {
			return true
		}
		input.tick = max(input.tick, last.tick)
	}
	return n.enqueue(input)
}

func (n *midiAudio) queueSynthControl(tick uint64, control func(uint64) error) error {
	if n.output == nil {
		if err := control(0); err != nil {
			return err
		}
		return n.synth.Render(nil)
	}
	if !n.enqueueControl(midiInput{tick: tick, kind: midiSynthControl, control: control}) {
		return localize.Errorf("MIDI control queue is unavailable")
	}
	return nil
}

func (n *midiAudio) attach(output func([]float32), now uint64, mix midiMix) {
	n.trim = mix.amplitude()
	n.targetTrim, n.trimFrames = n.trim, 0
	n.origin, n.output = now, output
	n.baseFrame = n.frames
	n.ResetOutput()
}

func (n *midiAudio) setMix(mix midiMix) {
	target := mix.amplitude()
	if target != n.targetTrim {
		n.targetTrim = target
		n.trimFrames = max(1, int(n.rate/100)) // 10 ms on the stereo frame grid.
	}
}

func (n *midiAudio) eventFrame(v midiInput) uint64 {
	var delta uint64
	if v.tick > n.origin {
		delta = v.tick - n.origin
	}
	// Choose the causal sample before converting to the synth clock.
	clock := uint64(n.rate) * msx.MasterClockDenominator
	frame := pcm.MulDiv64(delta, clock, msx.MasterClockNumerator)
	if delta%msx.MasterClockNumerator*clock%msx.MasterClockNumerator != 0 {
		frame++
	}
	return frame + n.baseFrame
}

func (n *midiAudio) render(samples []float32) {
	if n.err != nil {
		clear(samples)
		return
	}
	end := n.frames + uint64(len(samples)/2)
	a := n.escape
	if a != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.prepareMIDI(n.packets, n.frames)
	}
	for {
		var v midiInput
		frame := end
		hardware := n.count != 0
		if hardware {
			v = n.queue[n.head]
			frame = n.eventFrame(v)
			hardware = frame <= end
		}
		if a != nil {
			if p := a.nextMIDI(end); p != nil && (!hardware || p.queue[p.head].frame < frame) {
				p.play(n.packets, n.frames)
				continue
			}
		}
		if !hardware {
			break
		}
		time := midiFrameTime(frame, n.rate)
		n.head = (n.head + 1) % len(n.queue)
		n.count--
		switch v.kind {
		case midiSilence:
			n.err = n.synth.Silence(time)
		case midiSynthControl:
			n.queue[(n.head+len(n.queue)-1)%len(n.queue)] = midiInput{}
			n.controlsQueued--
			n.err = v.control(time)
		case midiUARTByte:
			if v.word.Faults != 0 {
				n.err = n.synth.Reset(true)
			} else if v.word.Valid {
				n.err = n.synth.WriteMIDI(time, v.word.Data)
			}
		}
		if n.err != nil {
			break
		}
	}
	if n.err == nil {
		n.err = n.synth.Render(samples)
	}
	if n.err == nil {
		n.err = n.synth.Err()
	}
	if n.err != nil {
		_ = n.synth.Reset(true)
		clear(samples)
	}
	if a != nil {
		a.rendered = end
		if n.err != nil {
			a.midiAvailable = false
			for _, port := range a.midi {
				port.grant.cancel()
			}
			a.midi = nil
		}
	}
	n.frames = end
}

func (n *midiAudio) writeMixStereo(samples []float64) {
	for len(samples) >= 2 {
		count := min(len(samples)/2, midiAudioChunk) * 2
		music := n.pcm[:count]
		n.render(music)
		if n.peak != nil {
			n.peak.add(music)
		}
		for i := 0; i < count; i += 2 {
			if n.trimFrames > 0 {
				n.trim += (n.targetTrim - n.trim) / float32(n.trimFrames)
				n.trimFrames--
			}
			music[i] = music[i]*n.trim + float32(samples[i]*s16ToFloat)
			music[i+1] = music[i+1]*n.trim + float32(samples[i+1]*s16ToFloat)
		}
		if n.output != nil {
			n.output(music)
		}
		samples = samples[count:]
	}
}
