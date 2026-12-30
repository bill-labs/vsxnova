package fv1

/*
#cgo CFLAGS: -I${SRCDIR}/include
#cgo CXXFLAGS: -std=c++20 -I${SRCDIR}/include
#cgo noescape fv1_sdk_engine_process_interleaved_f32
#cgo nocallback fv1_sdk_engine_process_interleaved_f32
#include <fv1/sdk.h>
*/
import "C"

import (
	"fmt"
	"runtime"
	"unsafe"
)

const Available = true

var (
	_ [C.FV1_SDK_PROGRAM_BYTES - ProgramBytes]struct{}
	_ [ProgramBytes - C.FV1_SDK_PROGRAM_BYTES]struct{}
)

type Engine struct {
	ptr     *C.fv1_sdk_engine
	cleanup runtime.Cleanup
	loaded  bool
}

func New() (*Engine, error) {
	var config C.fv1_sdk_engine_config_v1
	C.fv1_sdk_engine_config_v1_init(&config)
	config.virtual_sample_rate = SampleRate
	config.delay_model = C.FV1_SDK_DELAY_FLOAT_14
	var ptr *C.fv1_sdk_engine
	if result := C.fv1_sdk_engine_create_v1(&config, &ptr); result != C.FV1_SDK_OK {
		return nil, sdkError(result)
	}
	engine := &Engine{ptr: ptr}
	engine.cleanup = runtime.AddCleanup(engine, closeSDK, ptr)
	return engine, nil
}

func closeSDK(ptr *C.fv1_sdk_engine) { C.fv1_sdk_engine_destroy(ptr) }

func (e *Engine) Close() {
	if e.ptr != nil {
		e.cleanup.Stop()
		closeSDK(e.ptr)
		e.ptr = nil
		e.loaded = false
	}
}

// Load selects an entire EEPROM program and resets the DSP and its delay RAM.
// The SDK can partially decode an invalid image, so a failed load disables
// processing until a complete program has been loaded successfully.
func (e *Engine) Load(program *[ProgramBytes]byte) error {
	e.loaded = false
	result := C.fv1_sdk_engine_load_program(e.ptr, (*C.uint8_t)(unsafe.Pointer(program)), ProgramBytes)
	runtime.KeepAlive(e)
	if result != C.FV1_SDK_OK {
		return sdkError(result)
	}
	e.loaded = true
	return nil
}

func (e *Engine) SetPots(pots [3]float32) error {
	result := C.fv1_sdk_engine_set_pots(e.ptr, C.float(pots[0]), C.float(pots[1]), C.float(pots[2]))
	runtime.KeepAlive(e)
	if result != C.FV1_SDK_OK {
		return sdkError(result)
	}
	return nil
}

// AdvancePots clocks only the control input ADCs during native sample
// periods when the program is suspended.
func (e *Engine) AdvancePots(frames int) error {
	if frames < 0 {
		return fmt.Errorf("invalid FV-1 control frame count %d", frames)
	}
	result := C.fv1_sdk_engine_advance_pots(e.ptr, C.size_t(frames))
	runtime.KeepAlive(e)
	if result != C.FV1_SDK_OK {
		return sdkError(result)
	}
	return nil
}

// Process replaces normalized stereo input with DSP output in place. The SDK
// consumes the borrowed buffer during this call, without allocations or callbacks.
func (e *Engine) Process(frames [][2]float32) error {
	if !e.loaded {
		return errNoProgram
	}
	if len(frames) == 0 {
		return nil
	}
	data := (*C.float)(unsafe.Pointer(unsafe.SliceData(frames)))
	result := C.fv1_sdk_engine_process_interleaved_f32(e.ptr, data, data, C.size_t(len(frames)))
	runtime.KeepAlive(e)
	if result != C.FV1_SDK_OK {
		e.loaded = false
		return sdkError(result)
	}
	return nil
}

func sdkError(result C.fv1_sdk_result) error {
	return fmt.Errorf("FV1SDK: %s (%d)", C.GoString(C.fv1_sdk_result_string(result)), result)
}
