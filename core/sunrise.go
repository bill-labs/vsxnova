package msx

import (
	"bytes"

	"go.one-one.info/vsxnova/core/internal/ata"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

const (
	SunriseDevices    = ata.IDEDevices
	SunriseMaxSectors = ata.IDEMaxSectors
	SunriseROMSize    = 4 * PageSize

	// These ROM trampolines enter the original Sunrise driver routines.
	SunriseDeviceQuery = 0x7060
	SunriseReadWrite   = 0x7063
)

const (
	sunriseQueryEntry  = 0x7040
	sunriseDeviceEntry = 0x7041
	sunriseRWEntry     = 0x7042
	sunriseMarker      = 7*PageSize + 0x3050
)

// SunriseNextor identifies the combined Nextor bank. The application verifies
// the complete ROM hash before constructing a machine.
func SunriseNextor(rom []byte) bool {
	return len(rom) == 8*PageSize &&
		bytes.Equal(rom[sunriseMarker:sunriseMarker+16], []byte("VSXNOVA_SUNRIS1\x00"))
}

// sunriseIDE maps a word-wide ATA task file onto the byte-wide Sunrise window.
type sunriseIDE struct {
	firmware     []byte
	bank         byte
	device       *ata.ATADevice
	enabled      bool
	readHigh     byte
	writeLow     byte
	writePending bool
	generation   uint64
}

func (s *sunriseIDE) romPage() []byte {
	start := int(s.bank) * PageSize
	return s.firmware[start : start+PageSize]
}

func newSunriseIDE() *sunriseIDE {
	s := &sunriseIDE{device: ata.NewATADevice()}
	s.resetLatches()
	return s
}

func (s *sunriseIDE) resetLatches() {
	s.readHigh = 0xff
	s.writePending = false
	s.generation = s.device.DataGeneration()
}

func (s *sunriseIDE) syncLatches() {
	if s.generation != s.device.DataGeneration() {
		s.resetLatches()
	}
}

func (s *sunriseIDE) read(address uint16) (byte, bool) {
	if !s.enabled {
		return 0, false
	}
	if sunriseDataAddress(address) {
		s.syncLatches()
		if address&1 != 0 {
			return s.readHigh, true
		}
		word := s.device.ReadData()
		// The last low byte can end a transfer. The paired high byte is
		// still readable from the Sunrise latch.
		s.generation = s.device.DataGeneration()
		s.readHigh = byte(word >> 8)
		return byte(word), true
	}
	reg, ok := sunriseRegister(address)
	if ok {
		return s.device.ReadRegister(reg), true
	}
	return 0, false
}

func (s *sunriseIDE) write(m *Memory, address uint16, value byte) bool {
	if address == 0x4104 {
		enabled := value&1 != 0
		if enabled != s.enabled {
			s.resetLatches()
			s.enabled = enabled
		}
		bank := sn.Reverse8(value)
		if len(s.firmware) != 0 {
			bank &= SunriseROMSize/PageSize - 1
			if bank != s.bank {
				s.bank = bank
				m.updateMap()
			}
		} else {
			m.SetNextorBank(bank)
		}
		return true
	}
	if !s.enabled {
		return false
	}
	if sunriseDataAddress(address) {
		s.syncLatches()
		if address&1 == 0 {
			s.writeLow, s.writePending = value, true
		} else if s.writePending {
			s.writePending = false
			s.device.WriteData(uint16(s.writeLow) | uint16(value)<<8)
		}
		return true
	}
	if reg, ok := sunriseRegister(address); ok {
		s.device.WriteRegister(reg, value)
		return true
	}
	return false
}

func (s *sunriseIDE) overlaysROM(address uint16) bool {
	_, register := sunriseRegister(address)
	return s.enabled && (sunriseDataAddress(address) || register)
}

func sunriseDataAddress(address uint16) bool {
	return address >= 0x7c00 && address < 0x7e00
}

func sunriseRegister(address uint16) (byte, bool) {
	switch {
	case address >= 0x7e01 && address <= 0x7e07:
		return byte(address & 7), true
	case address == 0x7e0e:
		return ata.ATAAlternateControl, true
	default:
		return 0, false
	}
}

type sunriseMedium struct {
	backend BlockBackend
	unit    byte
}

func (m sunriseMedium) ReadAt(data []byte, offset int64) (int, error) {
	return m.transfer(data, offset, false)
}

func (m sunriseMedium) WriteAt(data []byte, offset int64) (int, error) {
	return m.transfer(data, offset, true)
}

func (m sunriseMedium) transfer(data []byte, offset int64, write bool) (int, error) {
	if len(data) != ata.IDESectorSize || offset < 0 || offset%ata.IDESectorSize != 0 || offset/ata.IDESectorSize > SunriseMaxSectors {
		return 0, localize.Errorf("sunrise: invalid sector transfer at %d", offset)
	}
	status := m.backend.BlockSector(m.unit, uint32(offset/ata.IDESectorSize), (*[512]byte)(data), write)
	if status != BlockOK {
		return 0, localize.Errorf("sunrise: sector transfer status %d", status)
	}
	return len(data), nil
}

func (m sunriseMedium) Sync() error {
	if syncer, ok := m.backend.(interface{ BlockSync(byte) error }); ok {
		return syncer.BlockSync(m.unit)
	}
	return nil
}

// AttachDiskROMSunrise enables the Sunrise register window in the Disk ROM
// slot. The guest opens that window by writing its enable latch; the ROM
// remains mapped for all other accesses.
func (m *Machine) AttachDiskROMSunrise() error {
	mem := m.Memory
	if !mem.romPresent[ROMDisk] || mem.sunrise != nil {
		return localize.Errorf("Sunrise requires an available Disk ROM slot")
	}
	mem.sunrise, mem.sunriseROM = newSunriseIDE(), ROMDisk
	mem.sunrise.device.SetIOQueue(m.QueueHostIO)
	for unit := range SunriseDevices {
		if err := m.RefreshSunriseMedium(byte(unit)); err != nil {
			m.DetachDiskROMSunrise()
			return err
		}
	}
	mem.updateMap()
	return nil
}

func (m *Machine) DetachDiskROMSunrise() {
	mem := m.Memory
	if mem.sunriseROM == ROMDisk {
		mem.sunrise, mem.sunriseROM = nil, 0
		mem.updateMap()
	}
}

// RefreshSunriseMedium updates a position after its borrowed backend changes.
// The app remains the owner of mounted media and serializes all access.
func (m *Machine) RefreshSunriseMedium(unit byte) error {
	s := m.Memory.sunrise
	if s == nil {
		return nil
	}
	if unit >= SunriseDevices || m.blockBackend == nil {
		return localize.Errorf("sunrise: invalid media position %d", unit)
	}
	sectors, readOnly, status := m.blockBackend.BlockInfo(unit)
	if status == BlockAbsent {
		s.device.Eject(int(unit))
		return nil
	}
	if status != BlockOK {
		return localize.Errorf("sunrise: media status %d", status)
	}
	return s.device.Attach(int(unit), sunriseMedium{m.blockBackend, unit}, int64(sectors)*ata.IDESectorSize, !readOnly, "VDrive")
}
