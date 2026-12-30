package vsx

import msx "go.one-one.info/vsxnova/core"

// guestMemory implements the VBDOS guest binding. The Disk ROM occupies
// page 1 during entry but MSX-DOS copies transfers to the RAM underneath.
type guestMemory struct{ machine *msx.Machine }

func (g guestMemory) LoadByte(address uint16) byte {
	if address >= 0x4000 && address < 0x8000 {
		return g.machine.DOSRAMBank(address).Read(g.machine.Memory, address)
	}
	return g.machine.Read(address)
}

func (g guestMemory) StoreByte(address uint16, value byte) {
	if address >= 0x4000 && address < 0x8000 {
		g.machine.DOSRAMBank(address).Write(g.machine.Memory, address, value)
		return
	}
	g.machine.Write(address, value)
}

func (g guestMemory) ReadBlock(address uint16, size int) ([]byte, bool) {
	if size < 0 || size > 65536 {
		return nil, false
	}
	data := make([]byte, size)
	for i := range data {
		data[i] = g.LoadByte(address + uint16(i))
	}
	return data, true
}

func (g guestMemory) WriteBlock(address uint16, data []byte) bool {
	if len(data) > 65536 {
		return false
	}
	for i, value := range data {
		g.StoreByte(address+uint16(i), value)
	}
	return true
}

func (g guestMemory) DMA() uint16 {
	return word(g.machine.Read(diskDMA), g.machine.Read(diskDMA+1))
}

func (g guestMemory) DefaultDrive() byte { return g.machine.Read(diskDefault) }
