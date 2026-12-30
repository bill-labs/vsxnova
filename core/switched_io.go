package msx

const darkyPortID = 0xaa

// SwitchedIO is an optional service selected on port 40h. The core supplies
// the identification byte at 40h and dispatches 41h through 4Fh.
type SwitchedIO interface {
	ReadSwitched(*Machine, byte) byte
	WriteSwitched(*Machine, byte, byte)
}

func (m *Machine) SetSwitchedIO(id byte, device SwitchedIO) bool {
	if id == blockBufferedID || id == darkyPortID {
		return false
	}
	if device == nil {
		delete(m.switchedExtensions, id)
		return true
	}
	if m.switchedExtensions[id] != nil {
		return false
	}
	if m.switchedExtensions == nil {
		m.switchedExtensions = make(map[byte]SwitchedIO)
	}
	m.switchedExtensions[id] = device
	return true
}

func (m *Machine) readSwitchedIO(port byte) byte {
	switch m.switchedDevice {
	case blockBufferedID:
		if m.blockBuffered != nil {
			if port == 0x40 {
				return ^byte(blockBufferedID)
			}
			return m.blockBuffered.ReadSwitched(m, port)
		}
	case darkyPortID:
		if m.Sound.HasDarky() {
			if port == 0x40 {
				return ^byte(darkyPortID)
			}
			return m.Sound.ReadDarky(port, m.MasterTicks())
		}
	}
	if extension := m.switchedExtensions[m.switchedDevice]; extension != nil {
		if port == 0x40 {
			return ^m.switchedDevice
		}
		return extension.ReadSwitched(m, port)
	}
	return 0xff
}

func (m *Machine) writeSwitchedIO(port, value byte) {
	if port == 0x40 {
		m.switchedDevice = value
		return
	}
	switch m.switchedDevice {
	case blockBufferedID:
		if m.blockBuffered != nil {
			m.blockBuffered.WriteSwitched(m, port, value)
		}
	case darkyPortID:
		if m.Sound.HasDarky() {
			m.Sound.WriteDarky(port, value, m.MasterTicks())
		}
	default:
		if extension := m.switchedExtensions[m.switchedDevice]; extension != nil {
			extension.WriteSwitched(m, port, value)
		}
	}
}
