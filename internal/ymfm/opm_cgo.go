package ymfm

/*
#cgo CXXFLAGS: -std=c++17
#include "opm_bridge.h"
*/
import "C"

import (
	"runtime"
	"unsafe"

	sn "go.one-one.info/sn-go"
)

const Available = true

var (
	_ [OPMSampleTicks - C.YMOPM_SAMPLE_TICKS]struct{}
	_ [C.YMOPM_SAMPLE_TICKS - OPMSampleTicks]struct{}
)

type nativeOPM struct {
	ptr   *C.ymopm
	state C.ymopm_state
	tick  uint64
}

func NewOPM(opp bool) OPM {
	chip := &nativeOPM{ptr: C.ymopm_new(C.bool(opp))}
	chip.state.deadline = sn.MaxUint64
	runtime.AddCleanup(chip, freeOPM, chip.ptr)
	return chip
}

func freeOPM(ptr *C.ymopm) { C.ymopm_delete(ptr) }

func (c *nativeOPM) Advance(tick uint64, samples [][2]int16) int {
	frames := tick/OPMSampleTicks - c.tick/OPMSampleTicks
	if tick < c.tick || frames > uint64(len(samples)) {
		panic("OPM: invalid sample interval")
	}
	c.state = C.ymopm_run(c.ptr, C.uint64_t(tick), (*C.int16_t)(unsafe.Pointer(unsafe.SliceData(samples))))
	c.tick = tick
	runtime.KeepAlive(c)
	return int(frames)
}

func (c *nativeOPM) Write(address, value byte) {
	c.state = C.ymopm_write(c.ptr, C.uint8_t(address), C.uint8_t(value))
	runtime.KeepAlive(c)
}

func (c *nativeOPM) Status() byte {
	status := C.ymopm_status(c.ptr)
	runtime.KeepAlive(c)
	return byte(status)
}

func (c *nativeOPM) Deadline() uint64 { return uint64(c.state.deadline) }
func (c *nativeOPM) IRQ() bool        { return bool(c.state.irq) }
