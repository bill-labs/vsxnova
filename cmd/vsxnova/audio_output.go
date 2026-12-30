package main

import (
	"fmt"
	"os"
	"time"

	"go.one-one.info/clock/mono"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

const s16ToFloat = 1.0 / 32768

func floatStereoOutput(write func([]float32)) func([]float64) {
	var buffer [1024]float32
	return func(samples []float64) {
		for len(samples) >= 2 {
			n := min(len(samples)&^1, len(buffer))
			for i, sample := range samples[:n] {
				buffer[i] = float32(sample * s16ToFloat)
			}
			write(buffer[:n])
			samples = samples[n:]
		}
	}
}

// stereoSampleS16 is only for sinks that require signed 16-bit PCM.
func stereoSampleS16(sample float32) int16 {
	scaled := sn.FloatRound(float64(sample) * 32768)
	return int16(min(max(scaled, -32768), 32767))
}

const maxPlaybackBufferMS = 2000

type playbackOptions struct {
	bufferMS, prefillMS int
	stats               bool
}

func (o playbackOptions) validate() error {
	if o.bufferMS < 0 || o.bufferMS > maxPlaybackBufferMS {
		return localize.Errorf("-audio-buffer-ms must be between 0 and %d", maxPlaybackBufferMS)
	}
	if o.prefillMS < 0 || o.prefillMS > maxPlaybackBufferMS {
		return localize.Errorf("-audio-prefill-ms must be between 0 and %d", maxPlaybackBufferMS)
	}
	if o.bufferMS != 0 && o.prefillMS > o.bufferMS {
		return localize.Errorf("-audio-prefill-ms cannot exceed -audio-buffer-ms")
	}
	return nil
}

type playbackBuffer struct{ capacity, prefill int }

func playbackFrames(rate uint32, ms int) int { return int(int64(rate) * int64(ms) / 1000) }

func (o playbackOptions) buffer(rate uint32, defaults playbackBuffer) playbackBuffer {
	buffer := defaults
	if o.prefillMS != 0 {
		buffer.prefill = playbackFrames(rate, o.prefillMS)
		buffer.capacity = max(buffer.capacity, min(2*buffer.prefill, playbackFrames(rate, maxPlaybackBufferMS)))
	}
	if o.bufferMS != 0 {
		buffer.capacity = playbackFrames(rate, o.bufferMS)
	}
	buffer.prefill = min(buffer.prefill, buffer.capacity)
	return buffer
}

type playbackCounters struct {
	droppedFrames    uint64
	emptyQueueEvents uint64
	sinkIdleEvents   uint64
	shortReads       uint64
	shortReadFrames  uint64
	maxQueuedFrames  int
}

type playbackStats struct {
	playbackCounters
	trace *playbackTrace
}

type playbackTrace struct {
	reports               chan playbackReport
	done                  chan struct{}
	lastWrite, nextReport time.Time
	producerGap, readWait time.Duration
	deviceFrames          int
}

type playbackReport struct {
	playbackCounters
	queued, deviceFrames  int
	producerGap, readWait time.Duration
}

func (s *playbackStats) enable(backend string, rate uint32, buffer playbackBuffer, deviceFrames int) {
	t := &playbackTrace{
		reports: make(chan playbackReport, 1), done: make(chan struct{}),
		nextReport: mono.Mark().Add(time.Second), deviceFrames: deviceFrames,
	}
	s.trace = t
	go func() {
		defer close(t.done)
		ms := func(frames int) float64 { return 1000 * float64(frames) / float64(rate) }
		fmt.Fprintf(os.Stderr, "vsxnova: %s audio %d Hz: buffer=%.1f ms prefill=%.1f ms\n", backend, rate,
			ms(buffer.capacity), ms(buffer.prefill))
		for r := range t.reports {
			fmt.Fprintf(os.Stderr, "vsxnova: %s audio: queue=%.1f ms peak=%.1f ms device_buffer=%.1f ms empty_queue_events=%d sink_idle_events=%d short_reads=%d short_read_frames=%d dropped_frames=%d max_producer_gap=%s max_read_wait=%s\n",
				backend, ms(r.queued), ms(r.maxQueuedFrames), ms(r.deviceFrames), r.emptyQueueEvents, r.sinkIdleEvents,
				r.shortReads, r.shortReadFrames, r.droppedFrames, r.producerGap.Round(time.Microsecond), r.readWait.Round(time.Microsecond))
		}
	}()
}

func (s *playbackStats) wrote(queued int) {
	s.maxQueuedFrames = max(s.maxQueuedFrames, queued)
	t := s.trace
	if t == nil {
		return
	}
	now := mono.Mark()
	if !t.lastWrite.IsZero() {
		t.producerGap = max(t.producerGap, now.Sub(t.lastWrite))
	}
	t.lastWrite = now
	if now.Before(t.nextReport) {
		return
	}
	report := playbackReport{
		playbackCounters: s.playbackCounters, queued: queued, deviceFrames: t.deviceFrames,
		producerGap: t.producerGap, readWait: t.readWait,
	}
	select {
	case t.reports <- report:
		t.producerGap, t.readWait = 0, 0
	default:
	}
	t.nextReport = now.Add(time.Second)
}

func (s *playbackStats) resetStream() {
	if t := s.trace; t != nil {
		t.lastWrite = time.Time{}
	}
}

func (s *playbackStats) close(backend string, rate uint32) {
	if t := s.trace; t != nil {
		close(t.reports)
		<-t.done
		s.trace = nil
	} else if os.Getenv("VSXNOVA_AUDIO_STATS") == "" {
		return
	}
	fmt.Fprintf(os.Stderr, "vsxnova: %s audio %d Hz final: peak_frames=%d empty_queue_events=%d sink_idle_events=%d short_reads=%d short_read_frames=%d dropped_frames=%d\n",
		backend, rate, s.maxQueuedFrames, s.emptyQueueEvents, s.sinkIdleEvents, s.shortReads, s.shortReadFrames, s.droppedFrames)
}
