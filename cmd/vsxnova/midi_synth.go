package main

import (
	"errors"

	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
	"go.one-one.info/vsxnova/internal/midihost/receiver"
)

func (o options) hasMIDI() bool {
	return len(o.soundFonts) != 0 || o.muntROMs.Control != ""
}

func (o options) checkMIDI() error {
	if o.muntROMs.Control != "" {
		return receiver.CheckMuntAvailable()
	}
	if len(o.soundFonts) != 0 && !midihost.Available {
		return localize.New("MSX-MIDI SoundFont needs CGO and FluidSynth")
	}
	return nil
}

func (s *machineSession) openMIDI(rate uint32) (receiver.Synth, error) {
	if s.opts.muntROMs.Control != "" {
		return receiver.NewMunt(s.ctx, rate, s.opts.muntROMs)
	}
	return s.openFluidSynth(rate)
}

func (s *machineSession) fluidSynth() receiver.FluidSynth {
	if s.midi == nil {
		return nil
	}
	synth, _ := s.midi.synth.(receiver.FluidSynth)
	return synth
}

func (s *machineSession) openFluidSynth(rate uint32) (_ receiver.FluidSynth, err error) {
	opts := s.opts
	synth, err := receiver.NewFluidReceiver(s.ctx, rate, fluidSoundFonts(opts.soundFonts), opts.midiBankSelect)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, synth.Close())
		}
	}()
	if opts.midiBankSelectOverride {
		if err := synth.QueueBankSelect(0, opts.midiBankSelect); err != nil {
			return nil, localize.Errorf("MSX-MIDI Bank Select: %w", err)
		}
		if err := synth.Render(nil); err != nil {
			return nil, localize.Errorf("MSX-MIDI Bank Select: %w", err)
		}
	}
	if err := synth.SetEffects(opts.fluidMix().effects); err != nil {
		return nil, localize.Errorf("MSX-MIDI effects: %w", err)
	}
	if opts.midiReverb != nil {
		if err := synth.SetReverb(*opts.midiReverb); err != nil {
			return nil, localize.Errorf("MSX-MIDI reverb: %w", err)
		}
	}
	if opts.midiChorus != nil {
		applied, err := synth.SetChorus(*opts.midiChorus)
		if err != nil {
			return nil, localize.Errorf("MSX-MIDI chorus: %w", err)
		}
		s.opts.midiChorus = &applied
	}
	if opts.midiQuality != nil {
		if err := synth.SetQuality(*opts.midiQuality); err != nil {
			return nil, localize.Errorf("MSX-MIDI synthesis quality: %w", err)
		}
	}
	return synth, nil
}

type fluidMixTarget interface {
	SetEffects(midihost.Effects) error
	SetReverb(midihost.ReverbSettings) error
	SetChorus(midihost.ChorusSettings) (midihost.ChorusSettings, error)
	SetQuality(midihost.QualitySettings) error
}

func configureFluidSynth(synth fluidMixTarget, previous fluidMix, next *fluidMix) error {
	if previous.reverb != next.reverb {
		if err := synth.SetReverb(next.reverb); err != nil {
			return err
		}
	}
	if previous.chorus != next.chorus {
		applied, err := synth.SetChorus(next.chorus)
		if err != nil {
			return err
		}
		next.chorus = applied
	}
	if previous.effects != next.effects {
		if err := synth.SetEffects(next.effects); err != nil {
			return err
		}
	}
	if previous.quality != next.quality {
		return synth.SetQuality(next.quality)
	}
	return nil
}

func fluidSoundFonts(specs []soundFontSpec) []receiver.SoundFont {
	fonts := make([]receiver.SoundFont, len(specs))
	for i, spec := range specs {
		fonts[i] = receiver.SoundFont{Path: spec.Path, BankOffset: spec.BankOffset}
	}
	return fonts
}

type fluidMix struct {
	midiMix
	effects    midihost.Effects
	reverb     midihost.ReverbSettings
	chorus     midihost.ChorusSettings
	quality    midihost.QualitySettings
	bankSelect midihost.BankSelectMode
}

var midiReverbKeys = [...]string{"reverb-room-size", "reverb-damp", "reverb-width", "reverb-level"}
var midiChorusKeys = [...]string{"chorus-depth", "chorus-speed", "chorus-level", "chorus-voices", "chorus-waveform"}

var midiInterpolationModes = [...]struct {
	key, label string
	method     midihost.Interpolation
}{
	{"none", "None", midihost.InterpNone},
	{"linear", "Linear", midihost.InterpLinear},
	{"fourth-order", "Fourth-order", midihost.InterpFourth},
	{"sinc-mid", "Sinc (medium)", midihost.InterpSincMid},
	{"sinc-high", "Sinc (high)", midihost.InterpSincHigh},
	{"highest", "Sinc (highest)", midihost.InterpHighest},
}

func (o options) fluidMix() fluidMix {
	reverb := midihost.DefaultReverb()
	if o.midiReverb != nil {
		reverb = *o.midiReverb
	}
	chorus := midihost.DefaultChorus()
	if o.midiChorus != nil {
		chorus = *o.midiChorus
	}
	quality := midihost.DefaultQuality()
	if o.midiQuality != nil {
		quality = *o.midiQuality
	}
	return fluidMix{o.midiMix(), midihost.DefaultEffects &^ o.midiEffectsOff, reverb, chorus, quality, o.midiBankSelect}
}
