package msx

const (
	mmmAddressAccess = 0x80
	mmmSoundAccess   = 0x40
	mmmIndependent   = 0x20
	mmmProtectPage3  = 0x08
)

// musicalMemoryMapper models the 1 MiB board with the v1.3 mapper read
// jumper open. FC–FF writes are shared with the internal mapper.
type musicalMemoryMapper struct {
	*mapperRAM
	banks   [WindowCount]byte
	control byte
}

func newMusicalMemoryMapper() *musicalMemoryMapper {
	return &musicalMemoryMapper{
		mapperRAM: &mapperRAM{ram: make([][]byte, 64)},
		banks:     [WindowCount]byte{3, 2, 1, 0},
	}
}

func (m *musicalMemoryMapper) writeControlPort(value byte) {
	if m.control&mmmIndependent == 0 {
		m.control = m.control&^mmmAddressAccess | value&mmmAddressAccess
	}
}

func (m *musicalMemoryMapper) setBank(window int, value byte) {
	m.banks[window] = value & 0x3f
}

func (m *musicalMemoryMapper) hasRegisters(address uint16) bool {
	if m.control&mmmAddressAccess == 0 {
		return false
	}
	page := uint16(2)
	if m.control&mmmProtectPage3 != 0 {
		page = 1
	}
	return address>>14 == page
}

func (m *musicalMemoryMapper) read(address uint16) byte {
	if m.hasRegisters(address) {
		switch low := byte(address); low {
		case 0x3c:
			return m.control
		case 0xfc, 0xfd, 0xfe, 0xff:
			return 0xc0 | m.banks[low-0xfc]
		}
	}
	return m.readRAM(m.banks[address>>14], address)
}

func (m *musicalMemoryMapper) write(address uint16, value byte) {
	if m.hasRegisters(address) {
		switch low := byte(address); low {
		case 0x3c:
			m.control = value & 0xef
			if m.control&mmmIndependent != 0 {
				m.control |= mmmAddressAccess
			}
			return
		case 0xfc, 0xfd, 0xfe, 0xff:
			m.setBank(int(low-0xfc), value)
			return
		}
	}
	window := address >> 14
	if m.control&(1<<window) == 0 {
		m.ramPage(m.banks[window])[address&(PageSize-1)] = value
	}
}
