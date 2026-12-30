package msx

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
)

// DOSRAMBank resolves a transfer in page 0 or 1. When ROM occupies the
// window, RAMAD0/RAMAD1 identify the RAM hidden underneath it.
func (m *Machine) DOSRAMBank(address uint16) RAMBank {
	slot := m.Memory.SelectedSlot(address)
	if segment, ok := m.Memory.MapperSegmentForSlot(slot, address); ok {
		return RAMBank{Slot: slot, Segment: segment}
	}
	slot = m.Read(0xf341 + address/PageSize)
	if segment, ok := m.Memory.MapperSegmentForSlot(slot, address); ok {
		return RAMBank{Slot: slot, Segment: segment}
	}
	// During boot the disk firmware may not have published RAMAD yet.
	return RAMBank{Slot: internalMapperSlot, Segment: m.Memory.rammap[address/PageSize]}
}

// Block driver calls have no host file/DOS semantics. The application binds
// these to its borrowed sector devices. Entry identities are physical ROMs.
const (
	BlockInit uint32 = 0x200 + iota
	BlockDrives
	BlockReadWrite
	BlockChange
	BlockFormat
	BlockMotorOff
	BlockNextorQuery
	BlockNextorDevice
	BlockNextorReadWrite
	BlockSunriseQuery
	BlockSunriseDevice
	BlockSunriseReadWrite
)

func (m *Machine) installBlockDiskTraps(roms ROMSet) {
	bind := func(rom ROMPage, address uint16, function uint32) {
		code := uint16(function)
		m.Memory.ArmROMTrap(rom, address&(PageSize-1), code)
		m.Traps.RegisterFetch(code, func(m *Machine, call TrapCall) TrapDisposition {
			call.Category, call.Function = 1, function
			if m.Traps.disk == nil {
				return TrapUnhandled
			}
			return m.Traps.disk(m, call)
		})
	}
	if SunriseNextor(roms.Nextor) {
		bind(ROMNextor0+7, sunriseQueryEntry, BlockSunriseQuery)
		bind(ROMNextor0+7, sunriseDeviceEntry, BlockSunriseDevice)
		bind(ROMNextor0+7, sunriseRWEntry, BlockSunriseReadWrite)
		return
	}
	if len(roms.Nextor) == 8*PageSize &&
		bytes.Equal(roms.Nextor[7*PageSize+0x100:7*PageSize+0x110], []byte("NEXTORv3_DRIVER\x00")) &&
		bytes.Equal(roms.Nextor[7*PageSize+0x150:7*PageSize+0x160], []byte("VSXNOVA_BLOCKV1\x00")) {
		bind(ROMNextor0+7, 0x4300, BlockNextorQuery)
		bind(ROMNextor0+7, 0x4310, BlockNextorDevice)
		bind(ROMNextor0+7, 0x4320, BlockNextorReadWrite)
		return
	}
	if !SupportsOriginalFloppyROM(roms.Disk) {
		return
	}
	// Keep INIENV native: its H.TIMI chain is observable by guest software,
	// even without an FDC. The block callbacks never arm the motor counters.
	for _, entry := range []struct {
		address  uint16
		function uint32
	}{
		{0x77a4, BlockInit}, {0x77d5, BlockDrives},
		{0x4010, BlockReadWrite}, {0x4013, BlockChange},
		{0x401c, BlockFormat}, {0x401f, BlockMotorOff},
	} {
		bind(ROMDisk, entry.address, entry.function)
	}
	// GETDPB/CHOICE, boot-sector entry, FAT, BDOS and Disk BASIC remain ROM code.
}

// SupportsOriginalFloppyROM identifies the ROM revision with known device entry points.
func SupportsOriginalFloppyROM(data []byte) bool {
	digest := sha256.Sum256(data)
	return len(data) == PageSize && hex.EncodeToString(digest[:]) == "ba037df34fef08514866a05422bc40811ef1e08ec7664908671557e5257cbfbe"
}
