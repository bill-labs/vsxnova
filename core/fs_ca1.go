package msx

const (
	fsCA1BankSize = 2 * PageSize
	FSCA1ROMSize  = 4 * fsCA1BankSize
	fsCA1WorkRAM  = 0x1000
)

type fsCA1 struct {
	rom   []byte
	ram   [fsCA1WorkRAM]byte
	bank  byte
	ports byte
}

func (c *fsCA1) read(address uint16) byte {
	offset := int(address) & (fsCA1BankSize - 1)
	if offset := offset & (PageSize - 1); c.bank == 0 && offset >= PageSize-fsCA1WorkRAM {
		return c.ram[offset&(fsCA1WorkRAM-1)]
	}
	return c.rom[int(c.bank)*fsCA1BankSize+offset]
}

func (c *fsCA1) write(address uint16, value byte) {
	// The production FS-CA1 latches decode 7FFE/7FFF and their upper
	// mirrors. FFFF is intercepted by the host's expanded-slot register.
	switch address & (fsCA1BankSize - 1) {
	case 0x7ffe:
		c.bank = value & 3
	case 0x7fff:
		c.ports = value & 3
	}
	if offset := int(address) & (PageSize - 1); c.bank == 0 && offset >= PageSize-fsCA1WorkRAM {
		c.ram[offset&(fsCA1WorkRAM-1)] = value
	}
}

func (m *Machine) decodesMSXAudio(port byte) bool {
	if cartridge := m.Memory.fsCA1; cartridge != nil {
		return cartridge.ports&(1<<(port>>1&1)) != 0
	}
	return port < 0xc2
}
