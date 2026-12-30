//go:build msxqt

package main

/*
#include <stdint.h>
#include <stdlib.h>
typedef struct {
    uint64_t instance, generation, update;
    int width, height;
    uint32_t aspect_width, aspect_height;
    int damage_x, damage_y, damage_width, damage_height;
    int v9990, test_card;
    unsigned int keyboard_indicators;
} MSXFrame;

enum {
    MSX_KEYBOARD_READY = 1 << 0,
    MSX_KEYBOARD_CAPS = 1 << 1,
    MSX_KEYBOARD_ALTERNATE = 1 << 2,
    MSX_KEYBOARD_RUS = 1 << 3,
    MSX_KEYBOARD_KANA = 1 << 4
};

enum {
    MSX_PAD_UP = 1 << 0, MSX_PAD_DOWN = 1 << 1, MSX_PAD_LEFT = 1 << 2, MSX_PAD_RIGHT = 1 << 3,
    MSX_PAD_A = 1 << 4, MSX_PAD_B = 1 << 5
};

enum {
    MSX_MIDI_UNSUPPORTED = -1, MSX_MIDI_INACTIVE = 0,
    MSX_MIDI_ACTIVE = 1, MSX_MIDI_NO_SOUNDFONT = 2, MSX_MIDI_MUNT = 3
};
enum { MSX_COMMAND_MEDIA_BUSY = 2 };
typedef struct {
    double gain_db;
    double room_size, damping, width, level;
    double chorus_depth, chorus_speed, chorus_level;
    int chorus_voices, chorus_triangle;
    int polyphony, interpolation;
    char bank_select[4], applied_bank_select[4];
    char rom_description[96];
    int muted, reverb, chorus, pending, synth_error;
} MSXMIDIMix;
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"runtime/cgo"
	"strings"
	"sync"
	"time"
	"unsafe"

	"go.one-one.info/clock/mono"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/vsxnova/audio"
	"go.one-one.info/vsxnova/cassette"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
	"go.one-one.info/vsxnova/internal/midihost/receiver"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/ukc"
)

func main()                     {}
func systemLanguages() []string { return nil }

const qtLateFieldTolerance = 4 * time.Millisecond

type qtGuest struct {
	frontendMachine
	saveMedia                 qtMediaPersistence
	saveV9990SquarePixels     func(bool) error
	mediaJob                  *qtMediaJob
	mediaGeneration           uint64
	mediaShutdownErr          error
	mu                        sync.Mutex
	cancel                    context.CancelFunc
	done                      chan struct{}
	wake                      chan struct{}
	err                       error
	paused, focused, captured bool
	rate                      uint32
	playback                  *qtPlayback
	frameHistory              qtFrameHistory
	videoTiming               qtVideoTiming
	recording                 *wavRecording
	recordingErr              error
	input                     qtInput
	keyboard                  shortcutInput
	keyboardShortcut          inputShortcut
	keyboardAlphabet          int
	keyboardSourceKnown       bool
	pendingMIDILevel          *midiMix
	pendingFluidMix           *fluidMix
	pendingMIDIBankSelect     bool
	midiSynthError            bool
	midiDiagnostics           *qtMIDIDiagnostics
	midiDiagnosticsRequested  bool
	midiMetering              bool
	midiLevels                midiLevels
	soundFontsLoading         bool
	soundFontsError           string
	preparedSoundFonts        *qtSoundFontUpdate
	soundFontsRevision        uint32
	presetCatalog             qtPresetCatalog
	midiKeyboard              *qtMIDIKeyboardPort
	midiPreview               qtMIDIPreview
}

type qtSoundFontUpdate struct {
	specs   []soundFontSpec
	engine  *midihost.Engine
	err     error
	catalog qtPresetCatalog
}

type midiLevels struct {
	FluidSynth stereoPeak `json:"fluidSynth"`
	Output     stereoPeak `json:"output"`
}

type qtMIDIDiagnostics struct {
	midihost.Diagnostics
	Levels *midiLevels `json:"levels,omitempty"`
}

func (g *qtGuest) notify() {
	select {
	case g.wake <- struct{}{}:
	default:
	}
}

// WriteStereo is called on the machine lane while mu is held.
func (g *qtGuest) WriteStereo(samples []float32) {
	if g.midiMetering {
		g.midiLevels.Output.add(samples)
	}
	if g.recording != nil {
		if err := g.recording.writeStereo(samples); err != nil {
			g.recordingErr = errors.Join(err, g.stopRecording())
		}
	}
	g.playback.write(samples)
}

func (g *qtGuest) SampleRate() uint32 {
	return g.rate
}

// The machine lane and the bridge serialize access with mu.
func (g *qtGuest) startRecording(path string) error {
	if g.recording != nil {
		return localize.New("a WAV recording is already in progress")
	}
	if g.session == nil {
		return localize.New("the machine has stopped")
	}
	if g.rate == 0 {
		return localize.New("WAV recording requires an audio output")
	}
	r, err := openWAV(path, g.SampleRate())
	if err == nil {
		g.recording = r
	}
	return err
}

func (g *qtGuest) stopRecording() error {
	err := g.recordingErr
	g.recordingErr = nil
	if g.recording != nil {
		err = errors.Join(err, g.recording.close())
		g.recording = nil
	}
	return err
}

func (g *qtGuest) resetHardware() error {
	g.mediaGeneration++
	g.keyboard = shortcutInput{}
	g.keyboardAlphabet = 0
	g.keyboardShortcut, _ = parseInputShortcut(g.session.opts.qtKeyboardShortcut)
	g.captured = false
	var sound stereoOutput
	if g.rate != 0 {
		sound = g
	}
	if err := g.session.reset(g.input.reset, sound, g.playback.reset); err != nil {
		return err
	}
	s := g.session
	g.midiKeyboard = nil
	if s.machine.MIDI != nil || len(s.roms.SFGROM) != 0 {
		keyboard := &qtMIDIKeyboardPort{output: s.midi}
		connect := s.machine.SetMIDIPort
		if s.machine.MIDI == nil {
			connect = s.machine.SetSFGMIDIPort
		}
		if err := connect(keyboard); err != nil {
			return err
		}
		g.midiKeyboard = keyboard
	}
	g.presetCatalog = qtPresetCatalog{}
	if synth := s.fluidSynth(); synth != nil {
		g.presetCatalog = newQTPresetCatalog(synth.SoundFontPresets())
	} else if s.midi != nil {
		if programs, ok := s.midi.synth.(receiver.ProgramCatalog); ok {
			// Snapshot the ROM programs before the guest can edit patch memory.
			g.presetCatalog = newQTProgramCatalog(programs.Programs())
		}
	}
	g.setMIDIMetering(g.midiMetering)
	return nil
}

func (g *qtGuest) play(ctx context.Context, ready chan<- struct{}, opts options, roms msx.ROMSet, tape *cassette.CAS, disks *imageDisks, files *dosfs.Files, cpmROM []byte, storage *vsxStorage, store *nvramStore) (err error) {
	s := newMachineSession(ctx, opts, roms, tape, disks, files, cpmROM, storage, store)
	defer func() {
		g.mu.Lock()
		g.mediaShutdownErr = g.drainMediaCommit()
		g.recordingErr = g.stopRecording()
		g.midiPreview.stop()
		g.session = nil
		media := g.mediaJob
		g.mediaJob = nil
		pending := g.preparedSoundFonts
		g.preparedSoundFonts = nil
		g.mu.Unlock()
		if pending != nil && pending.engine != nil {
			_ = pending.engine.Close()
		}
		err = errors.Join(err, media.close(), s.close())
	}()
	g.frontendMachine = frontendMachine{session: s, resetHardware: g.resetHardware, showStartup: true}
	if err := g.reset(); err != nil {
		return err
	}
	close(ready)
	timer := mono.NewTimer(0)
	defer timer.Stop()
	<-timer.C
	var hostReady bool
	for ctx.Err() == nil {
		g.mu.Lock()
		if g.err != nil {
			err := g.err
			g.mu.Unlock()
			return err
		}
		g.applyMIDIMix(s)
		g.applySoundFonts(s)
		g.installPreparedMedia()
		if g.err != nil {
			err := g.err
			g.mu.Unlock()
			return err
		}
		g.refreshMIDIDiagnostics(s)
		if g.paused {
			g.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-g.wake:
			}
			continue
		}
		machine := s.machine
		field, end := machine.FieldCount(), machine.NextFieldTick()
		frameReady, deadline, err := g.advance(hostReady)
		if err == nil && frameReady {
			display, frameErr := s.frame()
			err = frameErr
			if err == nil {
				g.videoTiming.observe(display.Frame())
				if s.machine == machine && machine.FieldCount() > field {
					if due, timingErr := g.pacing.clock.Deadline(end); timingErr == nil &&
						mono.Passed(due.Add(qtLateFieldTolerance)) {
						g.videoTiming.lateFields++
					}
				}
			}
		}
		g.mu.Unlock()
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				return nil
			}
			return err
		}
		hostReady = g.wait(ctx, timer, deadline, g.wake)
	}
	return nil
}

func newQtGuest(opts options, ports qtPorts, rate uint32, saveMedia qtMediaPersistence) (*qtGuest, error) {
	ctx, cancel := context.WithCancel(context.Background())
	if opts.mute {
		rate = 0
	}
	g := &qtGuest{saveMedia: saveMedia, cancel: cancel, done: make(chan struct{}), wake: make(chan struct{}, 1),
		rate: rate, input: qtInput{ports: ports}}
	if rate != 0 {
		g.playback = newQtPlayback(rate, opts.playback)
	}
	ready := make(chan struct{})
	go func() {
		defer close(g.done)
		err := runWithFrontend(ctx, opts, func(ctx context.Context, opts options, roms msx.ROMSet, tape *cassette.CAS, disks *imageDisks, files *dosfs.Files, cpmROM []byte, storage *vsxStorage, store *nvramStore) error {
			return g.play(ctx, ready, opts, roms, tape, disks, files, cpmROM, storage, store)
		})
		g.mu.Lock()
		if g.err == nil {
			g.err = err
		}
		g.mu.Unlock()
	}()
	select {
	case <-ready:
		return g, nil
	case <-g.done:
		cancel()
		g.playback.close()
		if g.err == nil {
			return nil, localize.New("The machine stopped during startup.")
		}
		return nil, g.err
	}
}

func bridgeGuest(handle C.uintptr_t) *qtGuest { return cgo.Handle(handle).Value().(*qtGuest) }

func qtError(err error) *C.char {
	if err != nil {
		return C.CString(qtErrorText(err))
	}
	return nil
}

//export msxWAVRecordingAvailable
func msxWAVRecordingAvailable() C.int {
	if qtWAVRecordingEnabled {
		return 1
	}
	return 0
}

//export msxStartRecording
func msxStartRecording(handle C.uintptr_t, path *C.char) *C.char {
	if !qtWAVRecordingEnabled {
		return qtError(localize.New("WAV recording is disabled"))
	}
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	return qtError(g.startRecording(C.GoString(path)))
}

//export msxStopRecording
func msxStopRecording(handle C.uintptr_t) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	return qtError(g.stopRecording())
}

//export msxRecordingError
func msxRecordingError(handle C.uintptr_t) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	err := g.recordingErr
	g.recordingErr = nil
	return qtError(err)
}

//export msxClose
func msxClose(handle C.uintptr_t, mediaError **C.char) *C.char {
	g := bridgeGuest(handle)
	g.cancel()
	<-g.done
	g.playback.close()
	cgo.Handle(handle).Delete()
	*mediaError = qtError(g.mediaShutdownErr)
	return qtError(g.recordingErr)
}

//export msxDone
func msxDone(handle C.uintptr_t) C.int {
	g := bridgeGuest(handle)
	select {
	case <-g.done:
		if g.err != nil {
			return 2
		}
		return 1
	default:
		return 0
	}
}

//export msxGuestError
func msxGuestError(handle C.uintptr_t) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	return qtError(g.err)
}

func qtKeyboardIndicators(m *msx.Machine, layout msx.KeyboardLayout, locale msxtext.Locale) C.uint {
	if _, ready := m.NationalLayout(); !ready {
		return 0
	}
	flags := C.uint(C.MSX_KEYBOARD_READY)
	caps, language, code := m.KeyboardIndicators()
	if caps {
		flags |= C.MSX_KEYBOARD_CAPS
	}
	switch {
	case layout.Japanese():
		flags |= C.MSX_KEYBOARD_KANA
	case layout == msx.KeyboardYamaha || locale == msxtext.Russian || locale == msxtext.Ukrainian || locale == msxtext.Belarusian:
		flags |= C.MSX_KEYBOARD_RUS
	default:
		language = code
	}
	if language {
		flags |= C.MSX_KEYBOARD_ALTERNATE
	}
	return flags
}

//export msxKeyboardLayoutName
func msxKeyboardLayoutName(handle C.uintptr_t) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil {
		for _, choice := range qtKeyboardLayouts {
			if choice.Value == string(g.session.roms.KeyboardLayout) {
				return C.CString(choice.Label)
			}
		}
	}
	return nil
}

//export msxSetTestCardViewport
func msxSetTestCardViewport(handle C.uintptr_t, width, height C.int) {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if s := g.session; s != nil {
		s.card.viewport = image.Pt(int(width), int(height))
		if g.paused && s.card.drawer != nil {
			s.escape.draw(s.machine.RTC.TimeZone())
		}
	}
}

//export msxReadFrame
func msxReadFrame(handle C.uintptr_t, meta *C.MSXFrame, pixels *C.uchar, capacity C.size_t, bufferInstance, bufferGeneration C.uint64_t) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil {
		return 0
	}
	s := g.session
	if s.roms.Language != nil {
		meta.keyboard_indicators = qtKeyboardIndicators(s.machine, s.roms.KeyboardLayout, s.roms.Language.Codec.Locale())
	}
	display := g.session.video
	frame := display.Frame()
	update := g.videoTiming.observe(frame)
	if frame.Width == 0 || frame.Height == 0 ||
		uint64(meta.instance) == frame.SourceID && uint64(meta.generation) == frame.Generation {
		return 0
	}
	n := frame.Width * frame.Height * 4
	if pixels == nil || int(meta.width) != frame.Width || int(meta.height) != frame.Height || capacity < C.size_t(n) {
		meta.width, meta.height = C.int(frame.Width), C.int(frame.Height)
		return -1
	}
	previous := qtFrameRevision{uint64(meta.instance), uint64(meta.generation)}
	buffer := qtFrameRevision{uint64(bufferInstance), uint64(bufferGeneration)}
	damage, err := g.frameHistory.copy(unsafe.Slice((*byte)(unsafe.Pointer(pixels)), n), frame, previous, buffer)
	if err != nil {
		return 0
	}
	meta.aspect_width, meta.aspect_height = C.uint32_t(frame.DisplayAspect.X), C.uint32_t(frame.DisplayAspect.Y)
	meta.damage_x, meta.damage_y = C.int(damage.Min.X), C.int(damage.Min.Y)
	meta.damage_width, meta.damage_height = C.int(damage.Dx()), C.int(damage.Dy())
	meta.instance, meta.generation = C.uint64_t(frame.SourceID), C.uint64_t(frame.Generation)
	meta.update = C.uint64_t(update)
	meta.v9990 = 0
	if g.session.gfxSelected {
		meta.v9990 = 1
	}
	meta.test_card = 0
	if s.card.program != nil && s.escape.visibleProgram() == s.card.program {
		meta.test_card = 1
	}
	g.frameHistory = qtFrameHistory{
		prior: previous, current: qtFrameRevision{frame.SourceID, frame.Generation},
		bounds: frame.Bounds(), damage: damage,
	}
	display.Acknowledge(frame.Generation)
	return 1
}

//export msxLateVideoFields
func msxLateVideoFields(handle C.uintptr_t) C.uint64_t {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	return C.uint64_t(g.videoTiming.lateFields)
}

//export msxHasV9990
func msxHasV9990(handle C.uintptr_t) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil && g.session.machine.GFX9000 != nil {
		return 1
	}
	return 0
}

//export msxSelectVideoSource
func msxSelectVideoSource(handle C.uintptr_t, v9990 C.int) {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil && g.session.machine.GFX9000 != nil {
		g.session.selectVideoSource(v9990 != 0)
	}
}

//export msxSetVideoAutomatic
func msxSetVideoAutomatic(handle C.uintptr_t, automatic C.int) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || g.session.machine.GFX9000 == nil {
		return 0
	}
	g.session.setVideoAutomatic(automatic != 0)
	return 1
}

//export msxV9990SquarePixels
func msxV9990SquarePixels(handle C.uintptr_t) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil && g.session.opts.v9990SquarePixels {
		return 1
	}
	return 0
}

//export msxSetV9990SquarePixels
func msxSetV9990SquarePixels(handle C.uintptr_t, enabled, persist C.int) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil {
		return qtError(localize.New("The machine is no longer running."))
	}
	if persist != 0 && g.saveV9990SquarePixels != nil {
		if err := g.saveV9990SquarePixels(enabled != 0); err != nil {
			return qtError(err)
		}
	}
	g.session.setV9990SquarePixels(enabled != 0)
	return nil
}

//export msxAudioRate
func msxAudioRate(index C.int) C.int {
	rates := audio.OutputRates()
	if index < 0 || int(index) >= len(rates) {
		return 0
	}
	return C.int(rates[index])
}

//export msxAudioReady
func msxAudioReady(handle C.uintptr_t) C.int {
	if bridgeGuest(handle).playback.ready() {
		return 1
	}
	return 0
}

//export msxDisableAudio
func msxDisableAudio(handle C.uintptr_t) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || g.rate == 0 {
		return nil
	}
	g.playback.close()
	g.rate = 0
	g.pendingMIDILevel, g.pendingFluidMix = nil, nil
	g.pendingMIDIBankSelect = false
	g.setMIDIMetering(false)
	err := errors.Join(g.stopRecording(), g.session.disablePlayback())
	if g.midiKeyboard != nil {
		g.midiKeyboard.output = nil
		if g.session.machine.MIDI != nil {
			err = errors.Join(err, g.session.machine.SetMIDIPort(g.midiKeyboard))
		} else {
			err = errors.Join(err, g.session.machine.SetSFGMIDIPort(g.midiKeyboard))
		}
	}
	return qtError(err)
}

//export msxAudioQueued
func msxAudioQueued(handle C.uintptr_t) C.int {
	return C.int(bridgeGuest(handle).playback.queued())
}

//export msxAudioIdle
func msxAudioIdle(handle C.uintptr_t) {
	bridgeGuest(handle).playback.idle()
}

//export msxAudioSinkStarted
func msxAudioSinkStarted(handle C.uintptr_t, frames C.int) {
	bridgeGuest(handle).playback.sinkStarted(int(frames))
}

//export msxAudio
func msxAudio(handle C.uintptr_t, samples unsafe.Pointer, frames, signed16 C.int) C.int {
	if samples == nil || frames <= 0 {
		return 0
	}
	return C.int(bridgeGuest(handle).playback.read(samples, int(frames), signed16 != 0))
}

//export msxMIDIMix
func msxMIDIMix(handle C.uintptr_t, state *C.MSXMIDIMix, change C.int) C.int {
	if state == nil {
		return C.MSX_MIDI_INACTIVE
	}
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || g.err != nil || g.midiKeyboard == nil {
		return C.MSX_MIDI_INACTIVE
	}
	s := g.session
	if s.midi == nil {
		if !midihost.Available {
			return C.MSX_MIDI_UNSUPPORTED
		}
		return C.MSX_MIDI_NO_SOUNDFONT
	}
	synth := s.fluidSynth()
	if synth == nil {
		mix := s.opts.midiMix()
		if g.pendingMIDILevel != nil {
			mix = *g.pendingMIDILevel
		}
		if change != 0 {
			if !validMIDIGain(float64(state.gain_db)) {
				return C.MSX_MIDI_INACTIVE
			}
			mix = midiMix{float64(state.gain_db), state.muted != 0}
			g.pendingMIDILevel = &mix
			g.notify()
		}
		*state = C.MSXMIDIMix{gain_db: C.double(mix.gainDB)}
		if rom, ok := s.midi.synth.(interface{ ROMDescription() string }); ok {
			description := rom.ROMDescription()
			for i := range min(len(description), len(state.rom_description)-1) {
				state.rom_description[i] = C.char(description[i])
			}
		}
		if mix.muted {
			state.muted = 1
		}
		if g.pendingMIDILevel != nil {
			state.pending = 1
		}
		return C.MSX_MIDI_MUNT
	}
	applied, synthPending := synth.BankSelectState()
	bankPending := s.midi.controlsQueued != 0 || synthPending
	mix := s.opts.fluidMix()
	if pending := g.pendingFluidMix; pending != nil {
		mix = *pending
	}
	if !bankPending && !g.pendingMIDIBankSelect {
		mix.bankSelect = applied
	}
	if change != 0 {
		r := midihost.ReverbSettings{
			RoomSize: float64(state.room_size), Damping: float64(state.damping),
			Width: float64(state.width), Level: float64(state.level),
		}
		c := midihost.ChorusSettings{
			DepthMS: float64(state.chorus_depth), SpeedHz: float64(state.chorus_speed),
			Level: float64(state.chorus_level), Voices: int(state.chorus_voices), Triangle: state.chorus_triangle != 0,
		}
		q := midihost.QualitySettings{
			Polyphony: int(state.polyphony), Interpolation: midihost.Interpolation(state.interpolation),
		}
		if !validMIDIGain(float64(state.gain_db)) || !r.Valid() || !c.Valid() || !q.Valid() {
			return C.MSX_MIDI_INACTIVE
		}
		mode := mix.bankSelect
		if key := strings.TrimRight(C.GoStringN(&state.bank_select[0], C.int(len(state.bank_select))), "\x00"); key != "" {
			var valid bool
			mode, valid = midihost.ParseBankSelectMode(key)
			if !valid {
				return C.MSX_MIDI_INACTIVE
			}
			g.pendingMIDIBankSelect = true
		}
		mix = fluidMix{midiMix: midiMix{float64(state.gain_db), state.muted != 0}, reverb: r, chorus: c, quality: q, bankSelect: mode}
		if state.reverb != 0 {
			mix.effects |= midihost.Reverb
		}
		if state.chorus != 0 {
			mix.effects |= midihost.Chorus
		}
		g.pendingMIDILevel, g.pendingFluidMix = &mix.midiMix, &mix
		g.midiSynthError = false
		g.notify()
	}
	*state = C.MSXMIDIMix{}
	mode := mix.bankSelect.Key()
	for i := range mode {
		state.bank_select[i] = C.char(mode[i])
	}
	activeKey := applied.Key()
	for i := range activeKey {
		state.applied_bank_select[i] = C.char(activeKey[i])
	}
	if g.pendingFluidMix != nil || bankPending {
		state.pending = 1
	}
	state.gain_db = C.double(mix.gainDB)
	state.room_size, state.damping = C.double(mix.reverb.RoomSize), C.double(mix.reverb.Damping)
	state.width, state.level = C.double(mix.reverb.Width), C.double(mix.reverb.Level)
	state.chorus_depth, state.chorus_speed = C.double(mix.chorus.DepthMS), C.double(mix.chorus.SpeedHz)
	state.chorus_level, state.chorus_voices = C.double(mix.chorus.Level), C.int(mix.chorus.Voices)
	state.polyphony, state.interpolation = C.int(mix.quality.Polyphony), C.int(mix.quality.Interpolation)
	if mix.chorus.Triangle {
		state.chorus_triangle = 1
	}
	if mix.muted {
		state.muted = 1
	}
	if mix.effects&midihost.Reverb != 0 {
		state.reverb = 1
	}
	if mix.effects&midihost.Chorus != 0 {
		state.chorus = 1
	}
	if g.midiSynthError {
		state.synth_error = 1
	}
	return C.MSX_MIDI_ACTIVE
}

func (g *qtGuest) applyMIDIMix(s *machineSession) {
	if level := g.pendingMIDILevel; level != nil {
		s.opts.midiGainDB, s.opts.midiMuted = level.gainDB, level.muted
		s.midi.setMix(*level)
		g.pendingMIDILevel = nil
	}
	mix := g.pendingFluidMix
	if mix == nil {
		return
	}
	g.pendingFluidMix = nil
	synth := s.fluidSynth()
	previous := s.opts.fluidMix()
	err := configureFluidSynth(synth, previous, mix)
	if err == nil && g.pendingMIDIBankSelect {
		mode := mix.bankSelect
		err = s.midi.queueSynthControl(s.machine.MasterTicks(), func(time uint64) error {
			return synth.QueueBankSelect(time, mode)
		})
	}
	if err != nil {
		_ = configureFluidSynth(synth, *mix, &previous)
		g.midiSynthError = true
	} else {
		if g.pendingMIDIBankSelect {
			s.opts.midiBankSelect = mix.bankSelect
			s.opts.midiBankSelectOverride = true
		}
		s.opts.midiEffectsOff = midihost.DefaultEffects &^ mix.effects
		if mix.reverb != previous.reverb {
			s.opts.midiReverb = &mix.reverb
		}
		if mix.chorus != previous.chorus {
			s.opts.midiChorus = &mix.chorus
		}
		if mix.quality != previous.quality {
			s.opts.midiQuality = &mix.quality
		}
		g.midiPreview.updateMix(*mix)
	}
	g.pendingMIDIBankSelect = false
}

func (g *qtGuest) refreshMIDIDiagnostics(s *machineSession) {
	if !g.midiDiagnosticsRequested {
		return
	}
	g.midiDiagnosticsRequested = false
	g.midiDiagnostics = nil
	if synth := s.fluidSynth(); synth != nil {
		if d, err := synth.Diagnostics(); err == nil {
			snapshot := qtMIDIDiagnostics{Diagnostics: d}
			if g.midiMetering {
				levels := g.midiLevels
				snapshot.Levels = &levels
				g.midiLevels = midiLevels{}
			}
			g.midiDiagnostics = &snapshot
		}
	}
}

func (g *qtGuest) setMIDIMetering(enabled bool) {
	g.midiMetering = enabled && g.rate != 0 && g.session.midi != nil
	g.midiLevels = midiLevels{}
	g.midiDiagnostics = nil
	if midi := g.session.midi; midi != nil {
		midi.peak = nil
		if g.midiMetering {
			midi.peak = &g.midiLevels.FluidSynth
		}
	}
}

//export msxSetMIDIMetering
func msxSetMIDIMetering(handle C.uintptr_t, enabled C.int) {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil && g.err == nil {
		g.setMIDIMetering(enabled != 0)
	}
}

//export msxMIDIDiagnostics
func msxMIDIDiagnostics(handle C.uintptr_t) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	var snapshot *qtMIDIDiagnostics
	if g.session != nil && g.session.fluidSynth() != nil && g.err == nil {
		snapshot = g.midiDiagnostics
		g.midiDiagnosticsRequested = true
		if g.paused {
			g.notify()
		}
	}
	g.mu.Unlock()
	return jsonResponse(map[string]any{"Diagnostics": snapshot}, nil)
}

func (g *qtGuest) prepareSoundFonts(ctx context.Context, rate uint32, specs []soundFontSpec) {
	update := &qtSoundFontUpdate{specs: specs}
	update.engine, update.err = receiver.PrepareSoundFonts(ctx, rate, fluidSoundFonts(specs))
	if update.err == nil {
		update.catalog = newQTPresetCatalog(update.engine.SoundFontPresets())
	}
	g.mu.Lock()
	if g.session != nil && ctx.Err() == nil {
		g.preparedSoundFonts = update
		if g.paused {
			g.notify()
		}
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()
	if update.engine != nil {
		_ = update.engine.Close()
	}
}

// applySoundFonts runs between machine advances, with MIDI and rendering idle.
func (g *qtGuest) applySoundFonts(s *machineSession) {
	update := g.preparedSoundFonts
	if update == nil {
		return
	}
	g.preparedSoundFonts = nil
	g.soundFontsLoading = false
	err := update.err
	if update.engine != nil {
		if synth := s.fluidSynth(); synth == nil {
			err = errPreviewUnavailable
		} else if err = synth.ReplaceSoundFonts(update.engine); err != nil {
			err = localize.Errorf("apply SoundFonts: %w", err)
		}
		_ = update.engine.Close()
	}
	if err != nil {
		g.soundFontsError = qtErrorText(err)
		return
	}
	s.opts.soundFonts = update.specs
	g.midiPreview.stop()
	g.presetCatalog = update.catalog
	g.soundFontsRevision++
	g.midiDiagnostics = nil
}

//export msxMIDISoundFonts
func msxMIDISoundFonts(handle C.uintptr_t, changes *C.char) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.session
	if s == nil || g.err != nil || s.fluidSynth() == nil {
		return jsonResponse(nil, localize.New("The machine has no active FluidSynth receiver."))
	}
	if changes != nil {
		if g.soundFontsLoading {
			return jsonResponse(nil, localize.New("A SoundFont stack is already loading."))
		}
		var specs []soundFontSpec
		if err := json.Unmarshal([]byte(C.GoString(changes)), &specs); err != nil {
			return jsonResponse(nil, err)
		}
		if len(specs) == 0 {
			return jsonResponse(nil, localize.New("Choose at least one SoundFont."))
		}
		if err := validateSoundFonts(specs); err != nil {
			return jsonResponse(nil, err)
		}
		g.soundFontsLoading, g.soundFontsError = true, ""
		go g.prepareSoundFonts(s.ctx, s.midi.rate, specs)
	}
	return jsonResponse(map[string]any{
		"Fonts": s.opts.soundFonts, "Loading": g.soundFontsLoading, "StatusError": g.soundFontsError,
		"MaxSoundFonts": midihost.MaxSoundFonts, "MaxBankOffset": midihost.MaxBankOffset, "Revision": g.soundFontsRevision,
	}, nil)
}

//export msxMIDIPresets
func msxMIDIPresets(handle C.uintptr_t, query *C.char, font C.int) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	s := g.session
	if s == nil || s.midi == nil || g.err != nil {
		g.mu.Unlock()
		return jsonResponse(nil, localize.New("The machine has no active MIDI receiver."))
	}
	catalog, specs := g.presetCatalog, s.opts.soundFonts
	g.mu.Unlock()
	if catalog.err != nil {
		return jsonResponse(nil, catalog.err)
	}

	return jsonResponse(catalog.describe(specs, C.GoString(query), int(font)), nil)
}

//export msxSelectMIDIPreview
func msxSelectMIDIPreview(handle C.uintptr_t, rate, font, bank, program C.int) *C.char {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.session
	if s == nil || s.midi == nil || g.err != nil {
		return qtError(errPreviewUnavailable)
	}
	return qtError(g.midiPreview.selectFrom(s.ctx, s.opts, int(rate), int(font), int(bank), int(program)))
}

func midiPreviewHandle(handle C.uintptr_t) *qtMIDIPreview {
	switch owner := cgo.Handle(handle).Value().(type) {
	case *qtDesktop:
		return &owner.draftMIDI.preview
	case *qtGuest:
		return &owner.midiPreview
	default:
		panic("invalid MIDI preview owner")
	}
}

//export msxMIDIPreviewStatus
func msxMIDIPreviewStatus(handle C.uintptr_t) *C.char {
	ready, loading, err := midiPreviewHandle(handle).status()
	return jsonResponse(map[string]any{"Ready": ready, "Loading": loading}, err)
}

//export msxMIDIPreviewNote
func msxMIDIPreviewNote(handle C.uintptr_t, note, velocity C.int) C.int {
	if note >= 0 && note <= 127 && velocity >= 0 && velocity <= 127 &&
		midiPreviewHandle(handle).note(byte(note), byte(velocity)) {
		return 1
	}
	return 0
}

//export msxReadMIDIPreview
func msxReadMIDIPreview(handle C.uintptr_t, output unsafe.Pointer, frames, signed16 C.int) {
	if output != nil && frames > 0 {
		midiPreviewHandle(handle).read(output, int(frames), signed16 != 0)
	}
}

//export msxStopMIDIPreview
func msxStopMIDIPreview(handle C.uintptr_t) {
	midiPreviewHandle(handle).stop()
}

//export msxReleaseMIDIPreview
func msxReleaseMIDIPreview(handle C.uintptr_t) {
	midiPreviewHandle(handle).release()
}

//export msxMIDIKeyboardNote
func msxMIDIKeyboardNote(handle C.uintptr_t, channel, note, velocity C.int) C.int {
	if channel < 0 || channel >= 16 || note < 0 || note > 127 || velocity < 0 || velocity > 127 {
		return 0
	}
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || g.err != nil || g.midiKeyboard == nil || (g.paused && velocity != 0) {
		return 0
	}
	if !g.midiKeyboard.note(byte(channel), byte(note), byte(velocity)) {
		return 0
	}
	g.notify()
	return 1
}

//export msxMIDIPianoKey
func msxMIDIPianoKey(scan C.int) C.int {
	key := physicalKey(int(scan))
	if key > 127 {
		return -1
	}
	return C.int(strings.IndexByte("zsxdcvgbhnjmq2w3er5t6y7u", byte(key)))
}

//export msxReleaseMIDIKeyboard
func msxReleaseMIDIKeyboard(handle C.uintptr_t) {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.midiKeyboard != nil {
		g.midiKeyboard.release()
		g.notify()
	}
	g.midiPreview.release()
}

//export msxMachineCommand
func msxMachineCommand(handle C.uintptr_t, command *C.char) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || g.err != nil {
		return 0
	}
	action := C.GoString(command)
	switch action {
	case "pause":
		g.releaseInput()
		if g.midiKeyboard != nil {
			g.midiKeyboard.release()
		}
		g.playback.reset()
		g.midiLevels = midiLevels{}
		g.midiDiagnostics = nil
		g.paused = true
	case "resume":
		if g.paused {
			g.rebaseClock()
			g.paused = false
		}
	case "midi-silence":
		s := g.session
		if g.paused || s.midi == nil || !s.midi.queueSilence(s.machine.MasterTicks()) {
			return 0
		}
	case "reset", "reset-basic":
		if g.mediaJob.committing() {
			return C.MSX_COMMAND_MEDIA_BUSY
		}
		g.session.resetToBASIC = action == "reset-basic" && g.session.canResetToBASIC()
		if err := g.reset(); err != nil {
			g.err = err
			g.notify()
			return 0
		}
		g.paused = false
	default:
		return 0
	}
	g.notify()
	return 1
}

//export msxFocus
func msxFocus(handle C.uintptr_t, focused C.int) {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.focused = focused != 0
	if !g.focused && g.session != nil {
		g.releaseInput()
	}
}

func (g *qtGuest) releaseInput() {
	g.session.escape.resetInput()
	g.session.machine.ReleaseInput()
	g.keyboard = shortcutInput{}
	g.captured = false
	clear(g.input.switches[:])
}

//export msxKey
func msxKey(handle C.uintptr_t, scan, pressed C.int, symbol C.uint32_t) {
	key := physicalKey(int(scan))
	if key == 0 {
		return
	}
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || !g.focused || g.paused {
		return
	}
	event := ukc.Release(key)
	if pressed != 0 {
		event = ukc.Press(key)
	}
	if g.session.escape.input(event) {
		return
	}
	machine := g.session.machine
	switch g.session.opts.qtKeyboardMode {
	case "physical":
		machine.FeedPhysicalInput(event)
	case "shortcut":
		g.keyboard.feed(machine, event, g.keyboardShortcut)
	case "system":
		character := rune(symbol)
		if pressed != 0 && !g.keyboardSourceKnown {
			g.syncKeyboardAlphabet(inputAlphabet(character))
		}
		machine.FeedKeyboardCharacter(event, character)
	default:
		machine.FeedInput(event)
	}
}

//export msxMousePort
func msxMousePort(handle C.uintptr_t) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil {
		return -1
	}
	return C.int(g.input.mousePort())
}

//export msxSetMousePort
func msxSetMousePort(handle C.uintptr_t, port C.int) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || !g.input.setMousePort(g.session.machine, int(port)) {
		return 0
	}
	g.captured = false
	return 1
}

//export msxMouseCapture
func msxMouseCapture(handle C.uintptr_t, capture C.int) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	port := g.input.mousePort()
	if g.session == nil || port < 0 {
		return 0
	}
	if capture != 0 && (!g.focused || g.paused) {
		return 0
	}
	g.captured = capture != 0
	if !g.captured {
		g.session.machine.Mice[port].Release()
	}
	return 1
}

//export msxMouseMotion
func msxMouseMotion(handle C.uintptr_t, dx, dy C.double) {
	g := bridgeGuest(handle)
	x, validX := fixedDelta(float64(dx))
	y, validY := fixedDelta(float64(dy))
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil && g.captured && validX && validY {
		g.session.machine.Mice[g.input.mousePort()].Move(x, y)
	}
}

//export msxMouseButton
func msxMouseButton(handle C.uintptr_t, button, pressed C.int) {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil && g.captured && (button == 1 || button == 2) {
		g.session.machine.Mice[g.input.mousePort()].SetButton(int(button-1), pressed != 0)
	}
}

//export msxInputPorts
func msxInputPorts(handle C.uintptr_t) *C.char {
	g := bridgeGuest(handle)
	return jsonResponse(map[string]any{"Ports": g.input.ports}, nil)
}

//export msxGamepadAssign
func msxGamepadAssign(handle C.uintptr_t, port C.uint, connected C.int) {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil && port < C.uint(len(g.input.ports)) {
		g.input.assignGamepad(g.session.machine, int(port), connected != 0)
	}
}

//export msxGamepadState
func msxGamepadState(handle C.uintptr_t, port C.uint, state C.uint8_t, resync C.int) {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil && g.focused && !g.paused && port < C.uint(len(g.input.ports)) {
		g.input.gamepadState(g.session.machine, int(port), byte(state), resync != 0)
	}
}

//export msxGamepadAxisDirection
func msxGamepadAxisDirection(previous C.int8_t, position C.int16_t) C.int8_t {
	return C.int8_t(digitalAxis(int8(previous), int16(position)))
}
