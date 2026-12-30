package msx

// fmPAC holds the Panasonic SW-M004 cartridge latches. The PAC unlock
// sequence changes the memory aperture independently of the OPLL I/O gate.
type fmPAC struct {
	bank, control byte
	sramKey       [2]byte
	writeOPLL     func(port, value byte)
}

func (p *fmPAC) sramEnabled() bool {
	return p.sramKey == [2]byte{0x4d, 0x69}
}

func (p *fmPAC) read(address uint16, rom, sram []byte) byte {
	switch address {
	case 0x7ff6:
		return p.control
	case 0x7ff7:
		return p.bank
	}
	if p.sramEnabled() {
		switch {
		case address >= 0x6000:
			return 0xff
		case address >= 0x5ffe:
			return p.sramKey[address-0x5ffe]
		default:
			return sram[address-0x4000]
		}
	}
	return rom[int(p.bank)*PageSize+int(address-0x4000)]
}

func (p *fmPAC) write(address uint16, value byte, sram []byte) {
	switch address {
	case 0x5ffe, 0x5fff:
		p.sramKey[address-0x5ffe] = value
	case 0x7ff4, 0x7ff5:
		if p.writeOPLL != nil {
			p.writeOPLL(byte(address-0x7ff4+0x7c), value)
		}
	case 0x7ff6:
		p.control = value & 0x11
	case 0x7ff7:
		p.bank = value & 3
	default:
		if address < 0x5ffe && p.sramEnabled() {
			sram[address-0x4000] = value
		}
	}
}
