package msx

import sn "go.one-one.info/sn-go"

const mouseFixedOne int64 = 1 << 32

// Our virtual two-button device samples at up to 200Hz. This is an explicit
// device policy, not a measured timing specification for every vintage mouse.
// Native NEWPAD's immediate follow-up exchange must see reset counters, rather
// than consuming another chunk of a large queued host delta into its probe.
const MouseSampleTicks = (MasterClockNumerator + 200*MasterClockDenominator - 1) / (200 * MasterClockDenominator)

// Mouse is a plain MSX serial mouse. Host Q31.32 deltas are right/down positive;
// wire bytes are left/up positive and the BIOS negates them. Pin8 edges advance
// the protocol; reads never consume a nibble. Published BIOS state lives in RAM.
type Mouse struct {
	connected, clock, sampled bool
	phase, nibble             byte
	buttons                   portContacts
	x, y, packetX, packetY    int64
	lastSample, lastEdge      uint64
}

func saturatedAdd(a, b int64) int64 {
	if b > 0 && a > sn.MaxInt64-b {
		return sn.MaxInt64
	}
	if b < 0 && a < sn.MinInt64-b {
		return sn.MinInt64
	}
	return a + b
}

func (p *Mouse) Move(x, y int64) {
	if p.connected {
		p.x, p.y = saturatedAdd(p.x, x), saturatedAdd(p.y, y)
	}
}

func (p *Mouse) SetButton(button int, pressed bool) {
	if !p.connected || button < 0 || button > 1 {
		return
	}
	mask := byte(1 << (button + 4))
	closed := p.buttons.physical &^ mask
	if pressed {
		closed |= mask
	}
	p.buttons.feed(closed)
}

// Release retains attachment and the actual clock level, dropping host input
// and the in-flight packet on focus/reset/ownership handoff.
func (p *Mouse) Release() {
	connected, clock := p.connected, p.clock
	*p = Mouse{connected: connected, clock: clock}
}

func mouseChunk(fixed int64) int64 { return max(-127, min(127, fixed/mouseFixedOne)) }

func (p *Mouse) clockTo(high bool, tick uint64) {
	if !p.connected || high == p.clock {
		return
	}
	p.clock = high
	// Recover an interrupted exchange at the next high after one sampling
	// interval of idle. Already completed bytes stay consumed; the rest waits.
	if high && tick-p.lastEdge >= MouseSampleTicks {
		p.phase = 0
	}
	p.lastEdge = tick
	if high != (p.phase&1 == 0) {
		return
	}
	switch p.phase {
	case 0:
		p.packetX, p.packetY = 0, 0
		if !p.sampled || tick-p.lastSample >= MouseSampleTicks {
			p.packetX, p.packetY = mouseChunk(p.x), mouseChunk(p.y)
			p.lastSample, p.sampled = tick, true
		}
		p.nibble = byte(-p.packetX) >> 4
	case 1:
		p.nibble = byte(-p.packetX) & 15
		p.x = saturatedAdd(p.x, -p.packetX*mouseFixedOne)
	case 2:
		p.nibble = byte(-p.packetY) >> 4
	case 3:
		p.nibble = byte(-p.packetY) & 15
		p.y = saturatedAdd(p.y, -p.packetY*mouseFixedOne)
	}
	p.phase = (p.phase + 1) & 3
}

func (p *Mouse) lines() byte {
	if !p.connected {
		return 0x3f
	}
	return p.nibble | (0x30 &^ p.buttons.closed)
}

func (m *Machine) SetMouseConnected(port int, connected bool) {
	if port < 0 || port >= len(m.Mice) || m.Joysticks[port].Source() != JoystickMouse {
		return
	}
	clock := m.PSG.Pins(1)&(psgCommon1<<port) != 0
	m.Mice[port] = Mouse{connected: connected, clock: clock}
}

func (m *Machine) clockMice() {
	// R7 direction writes can change pins too; hidden R15 latch writes and
	// unrelated sound writes must not clock either mouse.
	pins := m.PSG.Pins(1)
	for port := range m.Mice {
		m.Mice[port].clockTo(pins&(psgCommon1<<port) != 0, m.MasterTicks())
	}
}

func (m *Machine) inputPortA() byte {
	pins := m.PSG.Pins(1)
	port := 0
	if pins&psgSelect != 0 {
		port = 1
	}
	lines := joystickPortA(&m.Joysticks, pins) & 0x3f
	if m.Joysticks[port].Source() == JoystickMouse {
		lines = m.Mice[port].lines()
	}
	// Pins6/7 are bidirectional open-collector board outputs: low driven by
	// the MSX wins over the attached device, independently of common.
	outputs := pins >> (2 * port)
	if outputs&1 == 0 {
		lines &^= JoystickTriggerA
	}
	if outputs&2 == 0 {
		lines &^= JoystickTriggerB
	}
	if m.Keyboard.layout != Keyboard50on {
		lines |= 0x40 // Japanese kana layout strap: JIS high, 50-on low.
	}
	if m.cassetteHigh() {
		lines |= 0x80
	}
	return lines
}
