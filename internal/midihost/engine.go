package midihost

/*
#cgo linux LDFLAGS: -lfluidsynth
#cgo !linux pkg-config: fluidsynth
#cgo CFLAGS: -I${SRCDIR}
#include <stdlib.h>
#include "midi_host.h"
*/
import "C"

import (
	"go.one-one.info/vsxnova/internal/localize"
	"os"
	"sync"
	"unsafe"
)

const Available = true

var ExtendedInterpolation = C.mmd_host_extended_interpolation() != 0

// Disable FluidSynth device probing before creating its first settings object.
// The emulator sends its synthesized samples through the shared output mix.
var hostInitError = result(C.mmd_host_init())

type Engine struct {
	ptr    *C.mmd_synth_t
	events [C.MMD_QUEUE_CAPACITY]C.mmd_event_t
}

func result(code C.retcode_t) error {
	if code != 0 {
		return Status(code)
	}
	return nil
}
func New(rate, polyphony uint32) (*Engine, error) {
	return NewWithBankSelect(rate, polyphony, BankSelectGS)
}

func NewWithBankSelect(rate, polyphony uint32, mode BankSelectMode) (*Engine, error) {
	if hostInitError != nil {
		return nil, hostInitError
	}
	key := mode.Key()
	if key == "" {
		return nil, Status(0xa)
	}
	bankSelect := C.CString(key)
	defer C.free(unsafe.Pointer(bankSelect))
	e := &Engine{}
	if err := result(C.mmd_host_open(&e.ptr, C.u32(rate), C.u32(polyphony), bankSelect)); err != nil {
		return nil, err
	}
	return e, nil
}
func (e *Engine) Close() error { err := result(C.mmd_close(e.ptr)); e.ptr = nil; return err }
func (e *Engine) LoadBank(data []byte) (uint32, error) {
	if len(data) > MaxSoundFontBytes {
		return 0, Status(0x21)
	}
	var id C.u32
	err := result(C.mmd_load_bank_memory(e.ptr, unsafe.Pointer(unsafe.SliceData(data)), C.u32(len(data)), &id))
	return uint32(id), err
}

// LoadSoundFont adds a bank to the top of the stack and keeps current programs.
func (e *Engine) LoadSoundFont(data []byte, offset int) (uint32, error) {
	if len(data) > MaxSoundFontBytes {
		return 0, Status(0x21)
	}
	if offset < -MaxBankOffset || offset > MaxBankOffset {
		return 0, Status(0xa)
	}
	var id C.u32
	err := result(C.mmd_host_load_soundfont(e.ptr, unsafe.Pointer(unsafe.SliceData(data)), C.u32(len(data)), C.int(offset), &id))
	return uint32(id), err
}

// LoadSoundFontFile reads the bank through FluidSynth's loader without
// buffering the original file in the application.
func (e *Engine) LoadSoundFontFile(path string, offset int) (uint32, error) {
	if offset < -MaxBankOffset || offset > MaxBankOffset {
		return 0, Status(0xa)
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, localize.New("expected a regular SoundFont file")
	}
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	var id C.u32
	err = result(C.mmd_host_load_soundfont_file(e.ptr, name, C.int(offset), &id))
	return uint32(id), err
}

func (e *Engine) ResetPrograms() error { return result(C.mmd_host_reset_programs(e.ptr)) }

// ReplaceSoundFonts transfers banks from a prepared engine with no voices or
// selected presets. Rendering and MIDI input stay on the receiving engine.
func (e *Engine) ReplaceSoundFonts(prepared *Engine) error {
	if e == nil || prepared == nil {
		return Status(0xa)
	}
	return result(C.mmd_host_replace_soundfonts(e.ptr, prepared.ptr))
}

func (e *Engine) UnloadBank(id uint32) error { return result(C.mmd_unload_bank(e.ptr, C.u32(id))) }
func (e *Engine) SelectProgram(ch, id, bank, program uint32) error {
	return result(C.mmd_select_program(e.ptr, C.u32(ch), C.u32(id), C.u32(bank), C.u32(program)))
}
func (e *Engine) Send(events []Event) error {
	if len(events) > len(e.events) {
		return Status(0xa)
	}
	v := e.events[:len(events)]
	for i, x := range events {
		v[i].time = C.u64(x.Time)
		v[i].message = C.u32(x.Message)
		v[i].reserved = C.u32(x.Reserved)
	}
	return result(C.mmd_send(e.ptr, unsafe.SliceData(v), C.u32(len(v))))
}
func (e *Engine) SysEx(time uint64, data []byte) error {
	if len(data) > 4096 {
		return Status(0xa)
	}
	return result(C.mmd_sysex(e.ptr, C.u64(time), (*C.u8)(unsafe.Pointer(unsafe.SliceData(data))), C.u32(len(data))))
}
func (e *Engine) Reset(mode uint32) error   { return result(C.mmd_reset(e.ptr, C.u32(mode))) }
func (e *Engine) SetGain(gain uint32) error { return result(C.mmd_set_gain(e.ptr, C.u32(gain))) }
func (e *Engine) SetEffects(flags Effects) error {
	return result(C.mmd_set_effects(e.ptr, C.u32(flags)))
}

var defaultReverb = sync.OnceValue(func() ReverbSettings {
	var r C.mmd_reverb_t
	if hostInitError != nil || C.mmd_host_default_reverb(&r) != 0 {
		return fallbackReverb()
	}
	return ReverbSettings{float64(r.room_size), float64(r.damping), float64(r.width), float64(r.level)}
})

func DefaultReverb() ReverbSettings { return defaultReverb() }

func (e *Engine) SetReverb(r ReverbSettings) error {
	if !r.Valid() {
		return Status(0xa)
	}
	params := C.mmd_reverb_t{room_size: C.double(r.RoomSize), damping: C.double(r.Damping),
		width: C.double(r.Width), level: C.double(r.Level)}
	return result(C.mmd_host_set_reverb(e.ptr, &params))
}

var defaultChorus = sync.OnceValue(func() ChorusSettings {
	var c C.mmd_chorus_t
	if hostInitError != nil || C.mmd_host_default_chorus(&c) != 0 {
		return fallbackChorus()
	}
	return chorusSettings(c)
})

func DefaultChorus() ChorusSettings { return defaultChorus() }

func chorusSettings(c C.mmd_chorus_t) ChorusSettings {
	return ChorusSettings{DepthMS: float64(c.depth_ms), SpeedHz: float64(c.speed_hz), Level: float64(c.level),
		Voices: int(c.voices), Triangle: c.triangle != 0}
}

func (e *Engine) SetChorus(c ChorusSettings) (ChorusSettings, error) {
	if !c.Valid() {
		return ChorusSettings{}, Status(0xa)
	}
	params := C.mmd_chorus_t{depth_ms: C.double(c.DepthMS), speed_hz: C.double(c.SpeedHz),
		level: C.double(c.Level), voices: C.int(c.Voices)}
	if c.Triangle {
		params.triangle = 1
	}
	if err := result(C.mmd_host_set_chorus(e.ptr, &params)); err != nil {
		return ChorusSettings{}, err
	}
	return chorusSettings(params), nil
}

func (e *Engine) SetQuality(q QualitySettings) error {
	if !q.Valid() {
		return Status(0xa)
	}
	return result(C.mmd_host_set_quality(e.ptr, C.u32(q.Polyphony), C.int(q.Interpolation)))
}

func (e *Engine) QueueBankSelect(time uint64, mode BankSelectMode) error {
	return result(C.mmd_host_queue_bank_select(e.ptr, C.u64(time), C.int(mode)))
}

func (e *Engine) BankSelectState() (BankSelectMode, bool) {
	state := C.mmd_host_bank_select_state(e.ptr)
	return BankSelectMode(state.mode), state.pending != 0
}

func (e *Engine) Info() (Info, error) {
	var i C.mmd_info_t
	err := result(C.mmd_get_info(e.ptr, &i))
	return Info{uint64(i.time), uint32(i.rate), uint32(i.polyphony), uint32(i.queued), uint32(i.capacity), uint32(i.error), uint32(i.banks)}, err
}

// SoundFontPresets returns the presets in stack order, highest priority
// first. Bank numbers include each SoundFont's configured offset.
func (e *Engine) SoundFontPresets() ([]SoundFontPreset, error) {
	info, err := e.Info()
	if err != nil {
		return nil, err
	}
	var entries []SoundFontPreset
	var batch [64]C.mmd_preset_entry_t
	for font := range info.Banks {
		for restart := C.int(1); ; restart = 0 {
			n := int(C.mmd_host_read_presets(e.ptr, C.u32(font), restart, &batch[0], C.u32(len(batch))))
			for i := range n {
				entry := &batch[i]
				entries = append(entries, SoundFontPreset{
					Font: int(font), Bank: int(entry.bank), Program: int(entry.program), Name: C.GoString(&entry.name[0]),
				})
			}
			if n < len(batch) {
				break
			}
		}
	}
	return entries, nil
}

func (e *Engine) Diagnostics() (Diagnostics, error) {
	var raw C.mmd_diagnostics_t
	if err := result(C.mmd_host_diagnostics(e.ptr, &raw)); err != nil {
		return Diagnostics{}, err
	}
	d := Diagnostics{Rate: uint32(raw.rate), Voices: int(raw.voices), Polyphony: int(raw.polyphony)}
	for i := range d.Channels {
		ch := &raw.channels[i]
		d.Channels[i] = ChannelDiagnostics{
			Voices: int(ch.voices), Bank: int(ch.bank), Program: int(ch.program), Preset: C.GoString(&ch.preset[0]),
		}
	}
	return d, nil
}

func (e *Engine) Render(pcm []float32) error {
	if len(pcm)%2 != 0 || len(pcm)/2 > 1048576 {
		return Status(0xa)
	}
	return result(C.mmd_host_render(e.ptr, (*C.float)(unsafe.Pointer(unsafe.SliceData(pcm))), C.u32(len(pcm)/2)))
}

// RenderWithEventStatus also returns the synth's latched event status.
func (e *Engine) RenderWithEventStatus(pcm []float32) (Status, error) {
	if len(pcm)%2 != 0 || len(pcm)/2 > 1048576 {
		return 0, Status(0xa)
	}
	render := C.mmd_host_render_status(e.ptr, (*C.float)(unsafe.Pointer(unsafe.SliceData(pcm))), C.u32(len(pcm)/2))
	return Status(render.event_status), result(render.status)
}
