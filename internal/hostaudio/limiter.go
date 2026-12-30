// SPDX-License-Identifier: GPL-3.0-or-later

// Package hostaudio processes normalized stereo at the host playback rate.
package hostaudio

/*
#cgo CXXFLAGS: -std=c++17 -I${SRCDIR}/signalsmith
#include "limiter.h"
*/
import "C"

import (
	"go.one-one.info/vsxnova/internal/localize"
	"unsafe"
)

// Limiter is a stereo-linked lookahead limiter with a 4x oversampled signal path.
// Operate it on the machine lane and close it when the audio stream is released.
type Limiter struct {
	ptr *C.vsxnova_limiter
}

func NewLimiter(rate uint32) (*Limiter, error) {
	if rate == 0 || rate > 192000 {
		return nil, localize.Errorf("invalid limiter rate %d Hz", rate)
	}
	p := C.vsxnova_limiter_open(C.int(rate))
	if p == nil {
		return nil, localize.Errorf("could not initialize audio limiter at %d Hz", rate)
	}
	return &Limiter{ptr: p}, nil
}

// Process limits interleaved stereo in place. A partial frame is ignored.
func (l *Limiter) Process(stereo []float32) {
	for len(stereo) >= 2 {
		frames := min(len(stereo)/2, C.VSXNOVA_LIMITER_BLOCK)
		C.vsxnova_limiter_process(l.ptr, (*C.float)(unsafe.Pointer(&stereo[0])), C.int(frames))
		stereo = stereo[frames*2:]
	}
}

// LatencyFrames gives the limiter and resampling delay in output frames.
func (l *Limiter) LatencyFrames() float64 {
	return float64(C.vsxnova_limiter_latency(l.ptr))
}

func (l *Limiter) Close() {
	C.vsxnova_limiter_close(l.ptr)
	l.ptr = nil
}
