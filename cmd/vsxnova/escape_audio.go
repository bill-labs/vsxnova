package main

import (
	"context"
	"slices"
	"sync"

	"go.one-one.info/vsxnova/audio"
	"go.one-one.info/vsxnova/internal/hostaudio"
	"go.one-one.info/pcm"
)

const escapePCMFrames = audio.OutputRate / 10
const escapeVoiceLimit = 32

// escapeAudio mixes into the machine's float stereo stream before the limiter.
// The machine owns the playback route. Each run borrows its own voices.
type escapeAudio struct {
	mu            sync.Mutex
	rate          uint32
	closed        bool
	pcm           []*escapePCMVoice
	midi          []*escapeMIDIPort
	midiAvailable bool
	rendered      uint64
	buf           [2048]int16
}

type escapeAudioGrant struct {
	route  *escapeAudio
	cancel context.CancelFunc
}

func (a *escapeAudio) mix(samples []float32) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for len(samples) >= 2 {
		n := min(len(samples)/2, len(a.buf)/2)
		block := samples[:n*2]
		for _, v := range a.pcm {
			got := v.output.Receive(a.buf[:len(block)], n)
			for i, sample := range a.buf[:got*2] {
				block[i] += float32(sample) * s16ToFloat
			}
			v.finished = v.closed && v.queued == 0 && got < n
		}
		a.pcm = slices.DeleteFunc(a.pcm, func(v *escapePCMVoice) bool { return v.finished })
		samples = samples[len(block):]
	}
}

func (a *escapeAudio) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	for _, v := range a.pcm {
		v.grant.cancel()
	}
	for _, port := range a.midi {
		port.grant.cancel()
	}
	a.pcm, a.midi = nil, nil
}

func (g *escapeAudioGrant) discardPCM() {
	a := g.route
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pcm = slices.DeleteFunc(a.pcm, func(v *escapePCMVoice) bool { return v.grant == g })
}

type escapePCM struct {
	grant *escapeAudioGrant
	voice *escapePCMVoice // owned by the Escape program
}

func (p *escapePCM) Open(ctx context.Context) (uint32, uint32, error) {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	if a.closed {
		return 0, 0, hostaudio.ErrUnavailable
	}
	if p.voice != nil || len(a.pcm) >= escapeVoiceLimit {
		return 0, 0, hostaudio.ErrVoiceLimit
	}
	v := &escapePCMVoice{grant: p.grant, buffer: make([]int16, escapePCMFrames*2)}
	v.output = pcm.NewResampler(v, a.rate)
	a.pcm = append(a.pcm, v)
	p.voice = v
	return audio.OutputRate, escapePCMFrames, nil
}

func (p *escapePCM) Writable() (uint32, error) {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || p.voice == nil {
		return 0, hostaudio.ErrUnavailable
	}
	return uint32(escapePCMFrames - p.voice.queued), nil
}

func (p *escapePCM) Write(samples []int16) error {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || p.voice == nil {
		return hostaudio.ErrUnavailable
	}
	v := p.voice
	frames := len(samples) / 2
	if frames > escapePCMFrames-v.queued {
		return hostaudio.ErrFull
	}
	start := ((v.head + v.queued) % escapePCMFrames) * 2
	copied := copy(v.buffer[start:], samples)
	copy(v.buffer, samples[copied:])
	v.queued += frames
	return nil
}

func (p *escapePCM) Close() error {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.voice != nil {
		p.voice.closed = true
		p.voice = nil
	}
	return nil
}

// The resampler uses the source only while the playback route holds its lock.
type escapePCMVoice struct {
	grant            *escapeAudioGrant
	buffer           []int16
	output           pcm.Source
	head, queued     int
	timestamp        uint64
	closed, finished bool
}

var escapeStereo = []pcm.Channel{pcm.ChannelFrontLeft, pcm.ChannelFrontRight}

func (*escapePCMVoice) Rate() uint32          { return audio.OutputRate }
func (*escapePCMVoice) Layout() []pcm.Channel { return escapeStereo }
func (v *escapePCMVoice) Timestamp() uint64   { return v.timestamp }
func (v *escapePCMVoice) EOF() bool           { return v.closed }
func (v *escapePCMVoice) Available(n int) int { return min(n, v.queued) }

func (v *escapePCMVoice) Receive(dst []int16, n int) int {
	n = min(n, len(dst)/2, v.queued)
	samples := dst[:n*2]
	copied := copy(samples, v.buffer[v.head*2:])
	copy(samples[copied:], v.buffer)
	v.head = (v.head + n) % escapePCMFrames
	v.queued -= n
	v.timestamp += uint64(n)
	return n
}
