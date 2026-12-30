package receiver

/*
#cgo pkg-config: mt32emu
#define MT32EMU_API_TYPE 1
#include <mt32emu/mt32emu.h>
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"strings"
	"unsafe"

	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
)

const (
	muntTicksPerSecond = 10_000_000
	muntSynthRate      = 32_000
	muntSysExCapacity  = 32_768
)

type muntSynth struct {
	native         C.mt32emu_context
	stream         *midihost.Stream
	rate           uint64
	frames         uint64
	baseFrame      uint64
	baseNative     uint32
	sysexMessage   [muntSysExCapacity]byte
	romDescription string
	err            error
}

func CheckMuntAvailable() error { return nil }

func NewMunt(ctx context.Context, rate uint32, roms MuntROMs) (_ Synth, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rate == 0 {
		return nil, localize.New("Munt requires a positive sample rate")
	}
	m := &muntSynth{native: C.mt32emu_create_context(C.mt32emu_report_handler_i{}, nil), rate: uint64(rate)}
	defer func() {
		if err != nil {
			_ = m.Close()
		}
	}()
	for _, rom := range []struct {
		kind, path string
		added      C.mt32emu_return_code
	}{{"Control", roms.Control, C.MT32EMU_RC_ADDED_CONTROL_ROM}, {"PCM", roms.PCM, C.MT32EMU_RC_ADDED_PCM_ROM}} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if rom.path == "" {
			return nil, localize.Errorf("Munt requires a %s ROM", rom.kind)
		}
		path := C.CString(rom.path)
		result := C.mt32emu_add_rom_file(m.native, path)
		C.free(unsafe.Pointer(path))
		if result != rom.added {
			return nil, localize.Errorf("Munt %s ROM %q: %w", rom.kind, rom.path, muntROMError(result))
		}
	}
	C.mt32emu_set_stereo_output_samplerate(m.native, C.double(rate))
	// The virtual UART has already accounted for MIDI wire time.
	C.mt32emu_set_midi_delay_mode(m.native, C.MT32EMU_MDM_IMMEDIATE)
	m.stream = midihost.NewStream(m.SendMessage, m.SendSysEx, muntSysExCapacity-2)
	if err := m.open(); err != nil {
		return nil, err
	}
	var info C.mt32emu_rom_info
	C.mt32emu_get_rom_info(m.native, &info)
	m.romDescription = C.GoString(info.control_rom_description)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return m, nil
}

func muntROMError(result C.mt32emu_return_code) error {
	switch result {
	case C.MT32EMU_RC_FILE_NOT_FOUND:
		return localize.New("could not open the file")
	case C.MT32EMU_RC_FILE_NOT_LOADED:
		return localize.New("could not read the file")
	case C.MT32EMU_RC_ROM_NOT_IDENTIFIED:
		return localize.New("unrecognized Roland ROM")
	default:
		return localize.Errorf("expected a complete ROM of this type (libmt32emu status %d)", result)
	}
}

func (m *muntSynth) open() error {
	if result := C.mt32emu_open_synth(m.native); result != C.MT32EMU_RC_OK {
		return localize.Errorf("Munt could not open the synthesizer with the selected ROM pair (libmt32emu status %d)", result)
	}
	m.baseFrame = m.frames
	m.baseNative = uint32(C.mt32emu_get_internal_rendered_sample_count(m.native))
	return nil
}

func (m *muntSynth) timestamp(t uint64) C.mt32emu_bit32u {
	frame := (t/muntTicksPerSecond)*m.rate + (t%muntTicksPerSecond*m.rate+muntTicksPerSecond-1)/muntTicksPerSecond
	delta := max(frame, m.frames) - m.baseFrame
	offset := (delta/m.rate)*muntSynthRate + (delta%m.rate*muntSynthRate+m.rate-1)/m.rate
	stamp := m.baseNative + uint32(offset)
	// The resampler can already have asked the LA synth for this sample.
	now := uint32(C.mt32emu_get_internal_rendered_sample_count(m.native))
	if int32(stamp-now) < 0 {
		stamp = now
	}
	return C.mt32emu_bit32u(stamp)
}

func (m *muntSynth) WriteMIDI(t uint64, b byte) error {
	if m.err != nil {
		return m.err
	}
	if b == 0xff {
		m.stream.Reset()
		return m.Silence(t)
	}
	m.err = m.stream.Push(t, b)
	return m.err
}

func (m *muntSynth) Render(samples []float32) error {
	if m.err != nil || len(samples) == 0 {
		return m.err
	}
	frames := len(samples) / 2
	C.mt32emu_render_float(m.native, (*C.float)(unsafe.Pointer(&samples[0])), C.mt32emu_bit32u(frames))
	m.frames += uint64(frames)
	return nil
}

func (m *muntSynth) Reset(kill bool) error {
	m.stream.Reset()
	m.err = nil
	if !kill {
		return m.Silence(0)
	}
	// Reopening discards pending native MIDI and clears the resampler tail.
	C.mt32emu_close_synth(m.native)
	m.err = m.open()
	return m.err
}

func (m *muntSynth) Silence(t uint64) error {
	for channel := range uint32(16) {
		// On the LA modules, Omni Off releases both held and sustained notes.
		if err := m.SendMessage(t, 0xb0|channel|0x7c<<8); err != nil {
			m.err = err
			return err
		}
	}
	return nil
}

func (m *muntSynth) Err() error { return m.err }

func (m *muntSynth) ROMDescription() string { return m.romDescription }

func (m *muntSynth) Programs() []Program {
	const (
		patchMemory = 0x05 << 14 // Packed address for Roland SysEx address 05 00 00.
		patchSize   = 8
		patchCount  = 128
	)
	var patches [patchCount * patchSize]C.mt32emu_bit8u
	C.mt32emu_read_memory(m.native, patchMemory, C.mt32emu_bit32u(len(patches)), &patches[0])
	programs := make([]Program, patchCount)
	for i := range programs {
		programs[i].Number = i
		patch := patches[i*patchSize:]
		var name [11]C.char
		if C.mt32emu_get_sound_name(m.native, &name[0], patch[0], patch[1]) == C.MT32EMU_BOOL_TRUE {
			programs[i].Name = strings.TrimSpace(C.GoString(&name[0]))
		}
	}
	return programs
}

func (m *muntSynth) Close() error {
	if m.native != nil {
		C.mt32emu_free_context(m.native)
		m.native = nil
	}
	return nil
}

func (m *muntSynth) SendMessage(time uint64, message uint32) error {
	switch result := C.mt32emu_play_msg_at(m.native, C.mt32emu_bit32u(message), m.timestamp(time)); result {
	case C.MT32EMU_RC_OK:
		return nil
	case C.MT32EMU_RC_QUEUE_FULL:
		return midihost.StatusTryAgain
	default:
		return localize.Errorf("Munt MIDI message: libmt32emu status %d", result)
	}
}

func (m *muntSynth) SendSysEx(time uint64, payload []byte) error {
	if len(payload) > len(m.sysexMessage)-2 {
		return localize.Errorf("Munt SysEx payload exceeds %d bytes", len(m.sysexMessage)-2)
	}
	message := m.sysexMessage[:len(payload)+2]
	message[0], message[len(message)-1] = 0xf0, 0xf7
	copy(message[1:], payload)
	switch result := C.mt32emu_play_sysex_at(m.native, (*C.mt32emu_bit8u)(unsafe.Pointer(&message[0])), C.mt32emu_bit32u(len(message)), m.timestamp(time)); result {
	case C.MT32EMU_RC_OK:
		return nil
	case C.MT32EMU_RC_QUEUE_FULL:
		return midihost.StatusTryAgain
	default:
		return localize.Errorf("Munt SysEx: libmt32emu status %d", result)
	}
}
