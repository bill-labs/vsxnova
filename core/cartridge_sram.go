package msx

import (
	"bytes"
	"crypto/sha256"
	"go.one-one.info/vsxnova/internal/localize"
)

// SRAMSize describes the selected physical board, without constructing one.
// Zero means the board has no supported battery memory.
func (mapper CartridgeMapper) SRAMSize() int {
	switch mapper {
	case CartridgeASCII16SRAM2:
		return 2048
	case CartridgeASCII8SRAM8, CartridgeASCII8SRAM8Bit7, CartridgeASCII8SRAM8Bit7Upper, CartridgeFMPAC:
		return 8192
	}
	return 0
}

func (c *CartridgeImage) SRAMSize() int {
	if c != nil {
		return c.mapper.SRAMSize()
	}
	return 0
}

// SRAMROMDigest identifies the installed immutable image with battery RAM.
func (c *CartridgeImage) SRAMROMDigest() [32]byte {
	return sha256.Sum256(c.rom)
}

// CartridgeSRAM exports a copy on the machine lane, never writable storage.
func (m *Memory) CartridgeSRAM() []byte {
	if m.cartridge == nil {
		return nil
	}
	return bytes.Clone(m.cartridge.sram)
}

// LoadCartridgeSRAM imports a battery snapshot before CPU startup or reset.
// ROM image ownership and other machines remain independent.
func (m *Memory) LoadCartridgeSRAM(data []byte) error {
	if m.cartridge == nil || len(m.cartridge.sram) == 0 {
		return localize.Errorf("msx: no cartridge with SRAM installed")
	}
	if len(data) != len(m.cartridge.sram) {
		return localize.Errorf("msx: cartridge SRAM snapshot must match the installed %d-byte board", len(m.cartridge.sram))
	}
	copy(m.cartridge.sram, data)
	return nil
}
