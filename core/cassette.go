// SPDX-License-Identifier: GPL-3.0-or-later
package msx

// CassetteInput supplies the playback level at a tape position measured in
// master ticks. Position advances only while the cassette motor is on.
type CassetteInput interface {
	HighAt(position uint64) bool
}

type cassetteTransport struct {
	input    CassetteInput
	position uint64
	started  uint64
	running  bool
}

func (t *cassetteTransport) positionAt(now uint64) uint64 {
	if t.running {
		return t.position + now - t.started
	}
	return t.position
}

// SetCassetteInput inserts a tape at its beginning or ejects it with nil.
func (m *Machine) SetCassetteInput(input CassetteInput) {
	m.cassette = cassetteTransport{input: input}
	m.syncCassetteMotor()
}

// RewindCassette resets the tape position without reopening its source.
func (m *Machine) RewindCassette() {
	m.SetCassetteInput(m.cassette.input)
}

func (m *Machine) syncCassetteMotor() {
	t := &m.cassette
	if t.input == nil {
		return
	}
	// PC4 drives the active-low relay. An input leaves the pin pulled high.
	running := m.PPI.Read(PPIPortC, 0xff)&0x10 == 0
	if running != t.running {
		now := m.MasterTicks()
		t.position = t.positionAt(now)
		t.started, t.running = now, running
	}
}

func (m *Machine) cassetteHigh() bool {
	t := &m.cassette
	return !t.running || t.input.HighAt(t.positionAt(m.MasterTicks()))
}
