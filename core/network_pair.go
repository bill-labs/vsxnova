// SPDX-License-Identifier: GPL-3.0-or-later
package msx

import (
	"go.one-one.info/emulation/z80"
	"go.one-one.info/vsxnova/internal/localize"
)

// NetworkPair owns a local, full-duplex serial connection between two Yamaha
// boards. It is deliberately a two-station development harness, not a model of
// the classroom's electrical multidrop wiring. Drive both CPUs through RunTo;
// independently running one CPU ahead invalidates the shared time contract.
// CPU interleaving is at instruction boundaries (not Z80 bus-cycle lockstep).
type NetworkPair struct {
	machines   [2]*Machine
	chips      [2]*YM3802
	closed     bool
	lateFrames uint64
}

func NewNetworkPair(first, second *Machine) (*NetworkPair, error) {
	if first == nil || second == nil || first == second || first.Network == nil || second.Network == nil {
		return nil, localize.Errorf("msx: a network pair requires two distinct Yamaha boards")
	}
	if first.MasterTicks() != second.MasterTicks() {
		return nil, localize.Errorf("msx: network pair requires aligned machine clocks")
	}
	a, b := first.Network.Chip, second.Network.Chip
	if a.pins&15 == b.pins&15 {
		return nil, localize.Errorf("msx: network stations must have distinct DIP numbers")
	}
	if a.Transmit != nil || b.Transmit != nil || a.TransmitBreak != nil || b.TransmitBreak != nil || a.Output != nil || b.Output != nil {
		return nil, localize.Errorf("msx: network board already connected")
	}
	p := &NetworkPair{machines: [2]*Machine{first, second}, chips: [2]*YM3802{a, b}}
	for i, c := range p.chips {
		other := p.chips[1-i]
		c.TransmitBreak = other.receiveBreakLine
		if c.transmittingBreak() {
			other.receiveBreakLine(c.now, true)
		}
		c.Transmit = func(f YM3802Frame) {
			if f.Start >= other.now || other.receiveAt(f) > other.now {
				other.Receive(f)
			} else {
				p.lateFrames++
			}
		}
	}
	return p, nil
}
func (p *NetworkPair) Close() {
	if p == nil || p.closed {
		return
	}
	p.closed = true
	for i, c := range p.chips {
		if c.transmittingBreak() {
			p.chips[1-i].receiveBreakLine(c.now, false)
		}
		c.Transmit = nil
		c.TransmitBreak = nil
	}
}

// LateFrames reports scheduler misuse: a character reached an already advanced
// receiver. No packet is silently synthesized or delivered backwards in time.
func (p *NetworkPair) LateFrames() uint64 { return p.lateFrames }
func (p *NetworkPair) RunTo(target uint64) (int, z80.Trap, error) {
	if p == nil || p.closed {
		return 0, z80.Trap{}, localize.Errorf("msx: network pair is closed")
	}
	for {
		a, b := p.machines[0], p.machines[1]
		if a.Network.Chip != p.chips[0] || b.Network.Chip != p.chips[1] {
			return 0, z80.Trap{}, localize.Errorf("msx: network pair contains a reset board")
		}
		i := 0
		if b.MasterTicks() < a.MasterTicks() {
			i = 1
		}
		m := p.machines[i]
		if m.MasterTicks() >= target {
			return 0, z80.Trap{}, nil
		}
		if tr := m.Step(); tr.Active() {
			return i, tr, nil
		}
		if p.lateFrames != 0 {
			return i, z80.Trap{}, localize.Errorf("msx: network receiver ran ahead of serial delivery")
		}
	}
}
