// SPDX-License-Identifier: GPL-3.0-or-later
package msx

import "go.one-one.info/emulation/i8255"

// MSX board wiring uses the common 8255 mode-0 latch/direction implementation.
type PPI = i8255.PPI

const (
	PPIPortA = i8255.PPIPortA
	PPIPortB = i8255.PPIPortB
	PPIPortC = i8255.PPIPortC
)

func NewPPI() *PPI { return i8255.NewPPI() }

func (m *Machine) syncKeyClick() {
	// PC7 clamps the mixer input when low. As an input it releases the line.
	m.Sound.SetKeyClick(m.PPI.Read(PPIPortC, 0xff)&0x80 == 0, m.MasterTicks())
}
