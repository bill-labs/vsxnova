package vsx

import (
	"go.one-one.info/emulation/diskfs/vbdos"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
)

const (
	basicBDOSEntry   = 0xf331 // BDOSCALL, the inter-slot entry in Disk BASIC's workspace
	basicBreakVector = 0xf325
	invalidBasicBDOS = dos2.Status(0xdc)
	biosCallF        = 0x0030
	basicBDOSFetch   = 0x18b
)

var basicBDOSJump = [3]byte{0xc3, byte(basicBDOSEntry & 0xff), basicBDOSEntry >> 8}

type basicCallGateway struct {
	entry  [5]byte
	invoke func() msx.TrapDisposition
}

func basicSlotCall(target uint16) [5]byte {
	return [5]byte{0xf7, standaloneSlot, byte(target), byte(target >> 8), 0xc9}
}

// CALLF receives the slot and target inline after RST 30h. Dispatch only
// owned hook bytes, while caller registers and the BASIC stack are intact.
func (s *Service) bindBasicCallGateway(address uint16, entry [5]byte, invoke func() msx.TrapDisposition) func() {
	m := s.machine
	gateways := s.nativeDisk.gateways
	if gateways == nil {
		code, ok := m.Memory.ROMTrap(msx.ROMBIOS, biosCallF)
		if !ok || code != 0 || !m.Memory.ArmROMTrap(msx.ROMBIOS, biosCallF, basicBDOSFetch) {
			return nil
		}
		gateways = make(map[uint16]basicCallGateway)
		s.nativeDisk.gateways = gateways
		m.Traps.RegisterFetch(basicBDOSFetch, func(m *msx.Machine, _ msx.TrapCall) msx.TrapDisposition {
			c := &m.CPU
			address := word(m.Read(c.SP), m.Read(c.SP+1)) - 1
			if gateway, ok := gateways[address]; ok {
				bank, ram := m.Memory.MappedRAM(address)
				var current [5]byte
				m.Memory.ReadBlock(address, current[:])
				if ram && bank == s.nativeDisk.bank && current == gateway.entry {
					c.SP += 2
					return gateway.invoke()
				}
			}
			return m.ContinueROMInstruction(msx.ROMBIOS, basicBDOSFetch)
		})
	}
	if _, exists := gateways[address]; exists {
		return nil
	}
	gateways[address] = basicCallGateway{entry, invoke}
	return func() {
		delete(gateways, address)
		if len(gateways) == 0 {
			m.Memory.ClearROMTrap(msx.ROMBIOS, biosCallF)
			m.Traps.RegisterFetch(basicBDOSFetch, nil)
			s.nativeDisk.gateways = nil
		}
	}
}

func (s *Service) standaloneBasicBDOS(fn byte) msx.TrapDisposition {
	if disposition, handled := s.basicDOS2(fn); handled {
		return disposition
	}
	return s.dos.bdos(fn)
}

func (s *Service) installStandaloneBDOS(bank msx.RAMBank) bool {
	m := s.machine
	var vector [3]byte
	var entry [5]byte
	m.Memory.ReadBlock(basicBDOS, vector[:])
	m.Memory.ReadBlock(basicBDOSEntry, entry[:])
	if vector[0] != 0 && vector[0] != 0xc9 || entry != [5]byte{} && entry != emptyBASICHook {
		return false
	}
	gateway := basicSlotCall(standaloneBDOS)
	release := s.bindBasicCallGateway(basicBDOSEntry, gateway, func() msx.TrapDisposition {
		return s.standaloneBasicBDOS(m.CPU.C)
	})
	if release == nil {
		return false
	}
	m.Memory.WriteBlock(basicBDOSEntry, gateway[:])
	m.Memory.WriteBlock(basicBDOS, basicBDOSJump[:])
	s.nativeDisk.releaseBDOS = func() {
		release()
		restore := func(address uint16, installed, before []byte) {
			for i, value := range installed {
				if bank.Read(m.Memory, address+uint16(i)) != value {
					return
				}
			}
			for i, value := range before {
				bank.Write(m.Memory, address+uint16(i), value)
			}
		}
		restore(basicBDOS, basicBDOSJump[:], vector[:])
		restore(basicBDOSEntry, gateway[:], entry[:])
	}
	return true
}

func (s *Service) basicDOS2Available() bool {
	return s.standaloneROM && s.dos.defaultDOS2 && !s.dos.active && hasDOS2Mapper(s.machine.Memory)
}

func (s *Service) basicDOS2(fn byte) (msx.TrapDisposition, bool) {
	if !s.basicDOS2Available() {
		return msx.TrapUnhandled, false
	}
	c := &s.machine.CPU
	d := s.residentDOS2
	if d == nil {
		d = &dosSession{service: s, files: s.files, dos2Drives: s.files.WithDriveAssignments(8), engine: s.engine, dma: 0x80,
			consoleIO: consoleIO{machine: s.machine}}
		files, err := dos2.New(d.DriveFiles(), d.kernelMemory(), fileState, d.engine)
		if err == nil {
			err = files.BindEnvironment(environmentState, environmentSize)
		}
		if err == nil {
			err = d.inheritMachineEnvironment(s.dos)
		}
		var fcb *vbdos.Engine
		if err == nil {
			fcb, err = d.newDOS2FCB()
		}
		if err != nil {
			status := dos2.FileStatus(err)
			c.A, c.F = byte(status), status.ResultFlags()
			return msx.TrapReturn, true
		}
		d.dos2 = &dos2Program{dos2Process: dos2Process{files: files}, fcb: fcb}
		s.residentDOS2 = d
	}
	d.drive = s.basicDrive()

	switch {
	case fn == 0 || fn == 0x62:
		primary := c.B
		if fn == 0 {
			primary = 0
		}
		vector := word(s.machine.Read(basicBreakVector), s.machine.Read(basicBreakVector+1))
		if vector == 0 {
			return d.dos2Result(invalidBasicBDOS), true
		}
		target := word(s.machine.Read(vector), s.machine.Read(vector+1))
		if target == 0 {
			return d.dos2Result(invalidBasicBDOS), true
		}
		// A terminating call unwinds past the BDOS return address.
		c.SP += 2
		c.A, c.B, c.PC = primary, 0, target
		return msx.TrapContinue, true
	case fn == 0x1a:
		d.dma = c.DE()
		return d.dos2Result(0), true
	case fn == 0x2e:
		d.setVerify(c.E)
		return d.dos2Result(0), true
	case fn >= 0x0f && fn <= 0x17, fn >= 0x21 && fn <= 0x24, fn >= 0x26 && fn <= 0x28:
		if fn != 0x12 && isDeviceFCB(guestMemory{s.machine}, c.DE()) {
			break // original device FCBs
		}
		return d.fileCall(fn), true
	case fn == 0x31:
		return d.dos2Call(fn), true
	case fn < 0x40:
	case fn >= 0x40 && fn <= 0x5e, fn == 0x65 || fn == 0x66, fn >= 0x6a && fn <= 0x6d, fn == 0x76:
		return d.dos2Call(fn), true
	case fn == 0x6f:
		// DOS2 kernel 2.20, with no loaded DOS2 system file in Disk BASIC.
		c.B, c.C, c.D, c.E = 2, 0x20, 0, 0
		return d.dos2Result(0), true
	default:
		return d.dos2Result(invalidBasicBDOS), true
	}
	d.dos2.error = 0
	return msx.TrapUnhandled, false
}
