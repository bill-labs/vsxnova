package ymfm

/*
#include "opna_bridge.h"
*/
import "C"

import (
	"runtime"
	"unsafe"

	sn "go.one-one.info/sn-go"
)

var (
	_ [OPNASampleClocks - C.YMOPNA_SAMPLE_CLOCKS]struct{}
	_ [C.YMOPNA_SAMPLE_CLOCKS - OPNASampleClocks]struct{}
	_ [OPNARhythmROMSize - C.YMOPNA_RHYTHM_ROM_SIZE]struct{}
	_ [C.YMOPNA_RHYTHM_ROM_SIZE - OPNARhythmROMSize]struct{}
)

type nativeOPNA struct {
	ptr   *C.ymopna
	state C.ymopna_state
	cycle uint64
}

func NewOPNA(rhythmROM []byte) OPNAClocked {
	if len(rhythmROM) != 0 && len(rhythmROM) != OPNARhythmROMSize {
		panic("OPNA: invalid rhythm ROM size")
	}
	var data *C.uint8_t
	if len(rhythmROM) != 0 {
		data = (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(rhythmROM)))
	}
	chip := &nativeOPNA{ptr: C.ymopna_new(data)}
	chip.state.deadline = sn.MaxUint64
	runtime.AddCleanup(chip, freeOPNA, chip.ptr)
	return chip
}

func freeOPNA(ptr *C.ymopna) { C.ymopna_delete(ptr) }

func (c *nativeOPNA) Advance(cycle uint64, samples [][3]int32) int {
	frames := cycle/OPNASampleClocks - c.cycle/OPNASampleClocks
	if cycle < c.cycle || frames > uint64(len(samples)) {
		panic("OPNA: invalid sample interval")
	}
	c.state = C.ymopna_run(c.ptr, C.uint64_t(cycle), (*C.int32_t)(unsafe.Pointer(unsafe.SliceData(samples))))
	c.cycle = cycle
	runtime.KeepAlive(c)
	return int(frames)
}

func (c *nativeOPNA) Write(port, value byte) {
	c.state = C.ymopna_write(c.ptr, C.uint8_t(port&3), C.uint8_t(value))
	runtime.KeepAlive(c)
}

func (c *nativeOPNA) Read(port byte) byte {
	result := C.ymopna_read(c.ptr, C.uint8_t(port&3))
	c.state = result.state
	runtime.KeepAlive(c)
	return byte(result.value)
}

func (c *nativeOPNA) Deadline() uint64 { return uint64(c.state.deadline) }
func (c *nativeOPNA) IRQ() bool        { return bool(c.state.irq) }
