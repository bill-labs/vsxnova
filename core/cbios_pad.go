package msx

// pad implements C-BIOS mouse reads using the same port transitions as guest I/O.
func (m *Machine) pad(function byte) byte {
	switch function {
	case 12, 16:
		m.sampleMouse(int((function - 12) / 4))
		return 0xff
	case 13, 17:
		return m.Read(0xfafe)
	case 14, 18:
		return m.Read(0xfb00)
	default:
		return 0
	}
}

func (m *Machine) sampleMouse(port int) {
	// Preserve the other port and Kana LED. This is our accelerated BIOS
	// service, not a reproduction of proprietary BIOS code or delay loops.
	base := m.PSG.Pins(1) &^ byte(psgSelect|psgCommon1<<port)
	base |= byte(3 << (2 * port))
	if port == 1 {
		base |= psgSelect
	}
	write := func(value byte) { m.Out(0xa0, 15); m.Out(0xa1, value) }
	read := func() byte { m.Out(0xa0, 14); return m.In(0xa2) & 15 }
	write(base)
	var axes [2]byte
	for axis := range axes {
		write(base | byte(psgCommon1<<port))
		hi := read()
		write(base)
		axes[axis] = -(hi<<4 | read())
	}
	m.Write(0xfafe, axes[0])
	m.Write(0xfb00, axes[1])
}
