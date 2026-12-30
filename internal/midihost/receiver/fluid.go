// SPDX-License-Identifier: GPL-3.0-or-later
package receiver

import (
	"context"

	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
)

// FluidSynth adds SoundFont controls to the shared MIDI receiver.
type FluidSynth interface {
	Synth
	SetEffects(midihost.Effects) error
	SetReverb(midihost.ReverbSettings) error
	SetChorus(midihost.ChorusSettings) (midihost.ChorusSettings, error)
	SetQuality(midihost.QualitySettings) error
	QueueBankSelect(uint64, midihost.BankSelectMode) error
	BankSelectState() (midihost.BankSelectMode, bool)
	Diagnostics() (midihost.Diagnostics, error)
	SoundFontPresets() ([]midihost.SoundFontPreset, error)
	ReplaceSoundFonts(*midihost.Engine) error
}
type SoundFont struct {
	Path       string
	Data       []byte
	BankOffset int
}

type fluid struct {
	engine            *midihost.Engine
	stream            *midihost.Stream
	err               error
	ignoreUnsupported bool
}

func NewFluid(ctx context.Context, rate uint32, font []byte) (FluidSynth, error) {
	return newFluid(ctx, rate, []SoundFont{{Data: font}}, midihost.BankSelectGS, false)
}

// NewFluidReceiver renders a raw MIDI cable. Unsupported transport/vendor
// messages do not disconnect subsequent channel music. The BASIC compiler's
// strict NewFluid still reports unsupported authored commands.
func NewFluidReceiver(ctx context.Context, rate uint32, fonts []SoundFont, mode midihost.BankSelectMode) (FluidSynth, error) {
	return newFluid(ctx, rate, fonts, mode, true)
}

// PrepareSoundFonts loads a stack on an independent engine. The caller owns
// the prepared engine and closes it after activation or cancellation.
func PrepareSoundFonts(ctx context.Context, rate uint32, fonts []SoundFont) (*midihost.Engine, error) {
	return prepareSoundFonts(ctx, rate, fonts, midihost.BankSelectGS)
}

func prepareSoundFonts(ctx context.Context, rate uint32, fonts []SoundFont, mode midihost.BankSelectMode) (_ *midihost.Engine, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(fonts) == 0 {
		return nil, midihost.Status(0xa)
	}
	e, err := midihost.NewWithBankSelect(rate, uint32(midihost.DefaultQuality().Polyphony), mode)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = e.Close()
		}
	}()
	// The profile lists highest priority first. FluidSynth searches from the
	// last loaded SoundFont down through the stack.
	for i := len(fonts) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		font := fonts[i]
		var loadErr error
		if font.Data != nil {
			_, loadErr = e.LoadSoundFont(font.Data, font.BankOffset)
		} else {
			_, loadErr = e.LoadSoundFontFile(font.Path, font.BankOffset)
		}
		if loadErr != nil {
			err = loadErr
			if err == midihost.StatusInvalidFormat {
				err = localize.Errorf("invalid or unsupported file format: %w", err)
			}
			if font.Path != "" {
				err = localize.Errorf("SoundFont %q: %w", font.Path, err)
			}
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e, nil
}

func newFluid(ctx context.Context, rate uint32, fonts []SoundFont, mode midihost.BankSelectMode, ignoreUnsupported bool) (FluidSynth, error) {
	e, err := prepareSoundFonts(ctx, rate, fonts, mode)
	if err != nil {
		return nil, err
	}
	if err := e.ResetPrograms(); err != nil {
		_ = e.Close()
		return nil, localize.Errorf("select initial MIDI programs: %w", err)
	}
	f := &fluid{engine: e, ignoreUnsupported: ignoreUnsupported}
	f.stream = midihost.NewStream(f.SendMessage, f.SendSysEx, 4096)
	return f, nil
}
func (f *fluid) WriteMIDI(t uint64, b byte) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	if f.err != nil {
		return f.err
	}
	f.err = f.stream.Push(t, b)
	if f.ignoreUnsupported && f.err == midihost.Status(0x39) {
		// Stream currently reports MIDI System Reset as unrendered. Keep
		// its exact place in the queue and clear any interrupted message.
		f.stream.Reset()
		f.err = nil
		if b == 0xff {
			return f.Silence(t)
		}
	}
	return f.err
}
func (f *fluid) Render(p []float32) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	if f.err != nil {
		return f.err
	}
	status, err := f.engine.RenderWithEventStatus(p)
	f.err = err
	if err == nil && status != 0 && !(f.ignoreUnsupported && status == 0x39) {
		f.err = status
	}
	return f.err
}
func (f *fluid) Reset(kill bool) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	mode := uint32(0)
	if kill {
		mode = 1
	}
	err := f.engine.Reset(mode)
	f.stream.Reset()
	if err == nil {
		f.err = nil
	}
	return err
}

func (f *fluid) SetEffects(effects midihost.Effects) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	return f.engine.SetEffects(effects)
}

func (f *fluid) SetReverb(reverb midihost.ReverbSettings) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	return f.engine.SetReverb(reverb)
}

func (f *fluid) SetChorus(chorus midihost.ChorusSettings) (midihost.ChorusSettings, error) {
	if f.engine == nil {
		return midihost.ChorusSettings{}, midihost.Status(0x3d)
	}
	return f.engine.SetChorus(chorus)
}

func (f *fluid) SetQuality(quality midihost.QualitySettings) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	return f.engine.SetQuality(quality)
}

func (f *fluid) QueueBankSelect(time uint64, mode midihost.BankSelectMode) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	return f.engine.QueueBankSelect(time, mode)
}

func (f *fluid) BankSelectState() (midihost.BankSelectMode, bool) {
	if f.engine == nil {
		return midihost.BankSelectGS, false
	}
	return f.engine.BankSelectState()
}

func (f *fluid) Diagnostics() (midihost.Diagnostics, error) {
	if f.engine == nil {
		return midihost.Diagnostics{}, midihost.Status(0x3d)
	}
	return f.engine.Diagnostics()
}

func (f *fluid) ReplaceSoundFonts(prepared *midihost.Engine) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	return f.engine.ReplaceSoundFonts(prepared)
}

func (f *fluid) SoundFontPresets() ([]midihost.SoundFontPreset, error) {
	if f.engine == nil {
		return nil, midihost.Status(0x3d)
	}
	return f.engine.SoundFontPresets()
}

// Silence queues the halt after previously accepted bytes at the same frame.
// An immediate Reset would discard a final Program Change/SysEx before render.
func (f *fluid) Silence(time uint64) error {
	if f.engine == nil {
		return midihost.Status(0x3d)
	}
	if f.err != nil {
		return f.err
	}
	var events [16]midihost.Event
	for ch := range events {
		events[ch] = midihost.Event{Time: time, Message: uint32(0xb0|ch) | 120<<8}
	}
	f.err = f.engine.Send(events[:])
	return f.err
}
func (f *fluid) Err() error { return f.err }
func (f *fluid) Close() error {
	if f.engine == nil {
		return nil
	}
	err := f.engine.Close()
	f.engine = nil
	f.stream.Reset()
	return err
}

func (f *fluid) SendMessage(time uint64, message uint32) error {
	return f.engine.Send([]midihost.Event{{Time: time, Message: message}})
}

func (f *fluid) SendSysEx(time uint64, payload []byte) error {
	return f.engine.SysEx(time, payload)
}
