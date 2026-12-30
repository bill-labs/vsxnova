package msx

// digitalContact stretches short changes in virtual time. A contact owns only
// its own deadline. A neutral interval lets a guest distinguish repeated taps.
type digitalContact struct {
	down  bool
	until uint64
}

func (c *digitalContact) change(down bool, now, period uint64) bool {
	if c.down == down {
		return true
	}
	if now < c.until {
		return false
	}
	c.down, c.until = down, now+period
	return true
}

// portContacts queues transitions independently on the six PSG port lines.
// A snapshot can change multiple lines; one line's pulse cannot stall another.
type portContacts struct {
	physical, closed byte
	superseded       byte
	pending          [6]uint8
	lines            [6]digitalContact
	next             uint64
	dirty            bool
}

func (p *portContacts) reset(closed byte) {
	*p = portContacts{physical: closed, closed: closed}
	for line := range p.lines {
		p.lines[line].down = closed&(1<<line) != 0
	}
}

func (p *portContacts) feed(closed byte) {
	closed &= 0x3f
	changed := p.physical ^ closed
	if changed == 0 {
		return
	}
	// Drop the old direction's pulse if the host has already changed to
	// its opposite, even if both taps arrived before a CPU budget.
	rising := changed & closed
	opposite := ((rising & (JoystickUp | JoystickLeft)) << 1) | ((rising & (JoystickDown | JoystickRight)) >> 1)
	superseded := opposite &^ closed
	p.superseded |= superseded
	changed &^= superseded
	p.physical = closed
	p.dirty = true
	for line := range p.lines {
		mask := byte(1 << line)
		if superseded&mask != 0 {
			p.pending[line] = 0
		}
		if changed&mask != 0 {
			if p.pending[line] == 255 {
				// History is saturated. Catch this line up to the live level.
				p.pending[line] = 0
				level := p.lines[line].down && p.superseded&mask == 0
				if level != (closed&mask != 0) {
					p.pending[line] = 1
				}
			} else {
				p.pending[line]++
			}
		}
	}
}

func (p *portContacts) advance(now, period uint64) {
	if !p.dirty && (p.next == 0 || now < p.next) {
		return
	}
	p.dirty, p.next = false, 0
	for line := range p.lines {
		contact := &p.lines[line]
		mask := byte(1 << line)
		if p.superseded&mask != 0 {
			*contact = digitalContact{}
			p.closed &^= mask
		}
		// A move to the opposite direction supersedes a released direction,
		// but directions that are physically held together remain visible.
		if line < 4 && p.physical&(mask|1<<(line^1)) == 1<<(line^1) {
			*contact = digitalContact{}
			p.pending[line] = 0
			p.closed &^= mask
			continue
		}
		if p.pending[line] == 0 {
			continue
		}
		if contact.change(!contact.down, now, period) {
			p.closed ^= mask
			p.pending[line]--
		}
		if p.pending[line] != 0 {
			p.next = earlierInputDeadline(p.next, contact.until)
		}
	}
	p.superseded = 0
}

func earlierInputDeadline(first, second uint64) uint64 {
	if first == 0 {
		return second
	}
	if second == 0 {
		return first
	}
	return min(first, second)
}
