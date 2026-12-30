//go:build msxqt

package main

import (
	"sync"
	"unsafe"

	"go.one-one.info/clock/mono"
)

// qtPlayback keeps the audio reader independent of the emulated machine lane.
type qtPlayback struct {
	mu            sync.Mutex
	rate          uint32
	prefill       int
	sinkFrames    int
	traceReadWait bool
	samples       []float32
	head, count   int
	started       bool
	stats         playbackStats
}

func newQtPlayback(rate uint32, opts playbackOptions) *qtPlayback {
	buffer := opts.buffer(rate, playbackBuffer{capacity: int(rate) / 8, prefill: playbackFrames(rate, 30)})
	sinkMS := opts.bufferMS
	if sinkMS == 0 {
		sinkMS = 100
	}
	p := &qtPlayback{
		rate: rate, prefill: buffer.prefill, sinkFrames: playbackFrames(rate, sinkMS),
		traceReadWait: opts.stats, samples: make([]float32, 2*buffer.capacity),
	}
	if opts.stats {
		p.stats.enable("Qt", rate, buffer, 0)
	}
	return p
}

func (p *qtPlayback) write(samples []float32) {
	if p == nil || len(samples) < 2 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.samples == nil {
		return
	}
	n := min(len(samples)&^1, len(p.samples)-p.count)
	if n != 0 {
		tail := (p.head + p.count) % len(p.samples)
		first := copy(p.samples[tail:], samples[:n])
		copy(p.samples, samples[first:n])
		p.count += n
	}
	p.stats.droppedFrames += uint64((len(samples) - n) / 2)
	p.stats.wrote(p.count / 2)
}

func (p *qtPlayback) queued() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count / 2
}

func (p *qtPlayback) ready() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.started = p.count != 0 && p.count/2 >= p.prefill
	return p.started
}

func (p *qtPlayback) idle() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started {
		p.stats.sinkIdleEvents++
	}
}

func (p *qtPlayback) sinkStarted(frames int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stats.trace != nil {
		p.stats.trace.deviceFrames = frames
	}
}

func (p *qtPlayback) read(dst unsafe.Pointer, frames int, signed16 bool) int {
	if p == nil {
		return 0
	}
	if p.traceReadWait {
		before := mono.Mark()
		p.mu.Lock()
		if t := p.stats.trace; t != nil {
			t.readWait = max(t.readWait, mono.Since(before))
		}
	} else {
		p.mu.Lock()
	}
	defer p.mu.Unlock()
	n := min(frames, p.count/2)
	if p.started && n < frames {
		p.stats.shortReads++
		p.stats.shortReadFrames += uint64(frames - n)
	}
	if n == 0 {
		return 0
	}
	first := p.samples[p.head:min(p.head+2*n, len(p.samples))]
	second := p.samples[:2*n-len(first)]
	if signed16 {
		out := unsafe.Slice((*int16)(dst), 2*n)
		for i, value := range first {
			out[i] = stereoSampleS16(value)
		}
		for i, value := range second {
			out[len(first)+i] = stereoSampleS16(value)
		}
	} else {
		out := unsafe.Slice((*float32)(dst), 2*n)
		copy(out, first)
		copy(out[len(first):], second)
	}
	p.head = (p.head + 2*n) % len(p.samples)
	p.count -= 2 * n
	return n
}

func (p *qtPlayback) reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.head, p.count, p.started = 0, 0, false
	p.stats.resetStream()
}

func (p *qtPlayback) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.samples == nil {
		p.mu.Unlock()
		return
	}
	p.samples, p.count, p.started = nil, 0, false
	stats := p.stats
	p.stats = playbackStats{}
	p.mu.Unlock()
	stats.close("Qt", p.rate)
}
