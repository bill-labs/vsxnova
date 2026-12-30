package msx

import "go.one-one.info/emulation/byteport"

// NetworkCartridge is the Yamaha side connector at slot 3-3. Its SRAM is
// external to the YM3802 and is the only backing store for the guest workspace.
// Immutable ROM bytes may be shared; neither SRAM nor the chip may be shared.
type NetworkCartridge struct {
	rom    []byte
	ram    [0x800]byte
	Chip   *YM3802
	port   byteport.Port
	buffer *networkBuffer
	// Earliest next byte-bridge completion in this chip's own clock domain.
	rxReadyAt uint64
}

func newNetworkCartridge(rom []byte) *NetworkCartridge {
	if len(rom) != 2*PageSize {
		panic("msx: network ROM must be 32768 bytes")
	}
	n := &NetworkCartridge{rom: rom, Chip: NewYM3802()}
	n.SetStation(0)
	return n
}

func (n *NetworkCartridge) Read(address uint16) byte {
	if networkSRAMAddress(address) {
		return n.ram[address&0x7ff]
	}
	if address >= 0x4000 && address < 0xc000 {
		return n.rom[address-0x4000]
	}
	return 0xff
}

func (n *NetworkCartridge) Write(address uint16, value byte) {
	if networkSRAMAddress(address) {
		n.ram[address&0x7ff] = value
	}
}

// The same physical 2K SRAM is decoded at the end of both 16K windows.
// Native NET-BIOS uses BD61..BD63 while its lower window is mapped out for
// DOS/TPA accesses (its slot-save helpers at 8950 and 8992). The duplicated
// SRAM snapshot in the ROM dump is never backing memory for either alias.
func networkSRAMAddress(address uint16) bool {
	return address >= 0x4000 && address < 0xc000 && address&0x3800 == 0x3800
}

// SetStation drives the four DIP inputs and the board's fast serial preset.
// NET-BIOS reads P4 during initialization: high selects its 38400 preset,
// low its 4800 preset. RA1 pulls the XC466 selector P7 high when the
// YM3802 pin is an input. An output-configured P7 overrides the pull-up.
func (n *NetworkCartridge) SetStation(station byte) {
	n.Chip.SetInputs(0x90 | station&15)
}
