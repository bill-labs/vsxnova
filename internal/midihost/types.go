// Package midihost hosts the shared Microlib FluidSynth engine. It opens no
// devices and starts no threads; its owner serializes control and rendering.
package midihost

import (
	"fmt"
	"strings"
)

const (
	MaxSoundFonts     = 8
	MaxSoundFontBytes = 256 << 20
	MaxMIDIBank       = 16383
	MaxBankOffset     = MaxMIDIBank
)

type Effects uint32

const (
	Reverb Effects = 1 << iota
	Chorus
	DefaultEffects = Reverb | Chorus
)

type ReverbSettings struct {
	RoomSize, Damping, Width, Level float64
}

func (r ReverbSettings) Valid() bool {
	return r.RoomSize >= 0 && r.RoomSize <= 1 &&
		r.Damping >= 0 && r.Damping <= 1 &&
		r.Width >= 0 && r.Width <= 100 &&
		r.Level >= 0 && r.Level <= 1
}

// Used for profile editing when FluidSynth is unavailable.
func fallbackReverb() ReverbSettings {
	return ReverbSettings{RoomSize: 0.5, Damping: 0.3, Width: 0.8, Level: 0.7}
}

type ChorusSettings struct {
	DepthMS, SpeedHz, Level float64
	Voices                  int
	Triangle                bool
}

func (c ChorusSettings) Valid() bool {
	return c.DepthMS >= 0 && c.DepthMS <= 256 &&
		c.SpeedHz >= 0.1 && c.SpeedHz <= 5 &&
		c.Level >= 0 && c.Level <= 10 &&
		c.Voices >= 0 && c.Voices <= 99
}

func fallbackChorus() ChorusSettings {
	return ChorusSettings{DepthMS: 4.25, SpeedHz: 0.2, Level: 0.6, Voices: 3}
}

// Interpolation values match FluidSynth's fluid_interp enumeration.
type Interpolation int

const (
	InterpNone     Interpolation = 0
	InterpLinear   Interpolation = 1
	InterpFourth   Interpolation = 4
	InterpSincMid  Interpolation = 5
	InterpSincHigh Interpolation = 6
	InterpHighest  Interpolation = 7
	MaxPolyphony                 = 1024
)

func (i Interpolation) Supported() bool {
	switch i {
	case InterpNone, InterpLinear, InterpFourth, InterpHighest:
		return true
	case InterpSincMid, InterpSincHigh:
		return ExtendedInterpolation
	default:
		return false
	}
}

type QualitySettings struct {
	Polyphony     int
	Interpolation Interpolation
}

func DefaultQuality() QualitySettings {
	return QualitySettings{Polyphony: 128, Interpolation: InterpFourth}
}

func (q QualitySettings) Valid() bool {
	return q.Polyphony >= 1 && q.Polyphony <= MaxPolyphony && q.Interpolation.Supported()
}

type BankSelectMode uint8

const (
	BankSelectGS BankSelectMode = iota
	BankSelectGM
	BankSelectXG
	BankSelectMMA
	BankSelectGM2 // Reported after a guest GM2 System On message.
)

var bankSelectKeys = [...]string{"gs", "gm", "xg", "mma"}

func (m BankSelectMode) Key() string {
	if m == BankSelectGM2 {
		return "gm2"
	}
	if int(m) >= len(bankSelectKeys) {
		return ""
	}
	return bankSelectKeys[m]
}

func ParseBankSelectMode(key string) (BankSelectMode, bool) {
	for i, name := range bankSelectKeys {
		if strings.EqualFold(key, name) {
			return BankSelectMode(i), true
		}
	}
	return BankSelectGS, false
}

type Status uint32

const (
	StatusTryAgain      Status = 0x23
	StatusInvalidFormat Status = 0x3a
	Now                        = ^uint64(0)
)

func (s Status) Error() string { return fmt.Sprintf("MIDI status %#x", uint32(s)) }

type Event struct {
	Time              uint64
	Message, Reserved uint32
}
type Info struct {
	Time                                            uint64
	Rate, Polyphony, Queued, Capacity, Error, Banks uint32
}

type SoundFontPreset struct {
	Font    int    `json:"font"`
	Bank    int    `json:"bank"`
	Program int    `json:"program"`
	Name    string `json:"name"`
}

type ChannelDiagnostics struct {
	Voices  int    `json:"voices"`
	Bank    int    `json:"bank"`
	Program int    `json:"program"`
	Preset  string `json:"preset"`
}

type Diagnostics struct {
	Rate      uint32                 `json:"rate"`
	Voices    int                    `json:"voices"`
	Polyphony int                    `json:"polyphony"`
	Channels  [16]ChannelDiagnostics `json:"channels"`
}
