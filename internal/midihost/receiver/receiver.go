// SPDX-License-Identifier: GPL-3.0-or-later

// Package receiver adapts software synthesizers to the machine's MIDI cable.
package receiver

// Synth consumes MIDI bytes timestamped in 100 ns units on its render clock.
// Render fills interleaved stereo PCM on that same clock. The machine lane
// serializes MIDI, rendering and teardown after preparation.
type Synth interface {
	WriteMIDI(uint64, byte) error
	Render([]float32) error
	Reset(bool) error
	Silence(uint64) error
	Err() error
	Close() error
}

type Program struct {
	Number int
	Name   string
}

// ProgramCatalog exposes the current program table of a receiver without MIDI banks.
type ProgramCatalog interface {
	Programs() []Program
}

type MuntROMs struct {
	Control string
	PCM     string
}

// PacketSynth accepts complete messages from Escape without disturbing the
// UART's MIDI parser or creating another synthesizer.
type PacketSynth interface {
	SendMessage(time uint64, message uint32) error
	SendSysEx(time uint64, payload []byte) error
}
