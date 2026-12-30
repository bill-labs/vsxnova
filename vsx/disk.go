// Package vsx binds the MSX firmware ABI to a DOS file service. The caller
// owns the drive roots, the machine and any presentation capabilities.
package vsx

import (
	"context"
	"errors"
	"slices"

	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/vbdos"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/firmware"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
)

const (
	diskFetch      = 0x180
	diskDMA        = 0xf23d
	diskDefault    = 0xf247
	diskVerifyFlag = 0xf30d
	diskDPBTable   = 0xf355
)

type Options struct {
	Files        *dosfs.Files
	Codec        *msxtext.Codec
	DOS2         bool // default for CALL SHELL and standalone VSX
	CPM22        bool // default for standalone VSX
	CBIOS        *msx.CBIOS
	BootROMEntry uint16 // optional BIOS fallback entry for booting directly into DOS
	// CPMROM optionally supplies Yamaha's CP/M NET-SHELL for CALL CPM.
	CPMROM []byte
	// FallbackShell supplies the command processor for a native CALL SYSTEM
	// when its boot drive lacks the original DOS1 system files.
	FallbackShell func(DOSConsole) DOSShell
	// StartConsole opens a host session for each DOS shell instance.
	StartConsole func() ConsoleSession
	// BasicCommand runs a VSX built-in with the live Disk BASIC context.
	BasicCommand BASICCommand
	// AttachFallbackDevices connects devices for the lifetime of the shell.
	AttachFallbackDevices func() (func() error, error)
	// RequestReset schedules a machine reset after the current guest field.
	RequestReset func()
	// Position is the navigation state saved before the previous machine closed.
	Position *Position
	// SkipDOS1Boot leaves the machine in Disk BASIC on this boot.
	SkipDOS1Boot    bool
	ReportBootError func(error)
	Roots           DirectoryRoots
	// Machine settings are loaded by the frontend and published in the DOS environment.
	GuestEnvironment        map[string]string
	DefaultTimeZone         string
	SaveEnvironmentVariable func(name, value string) error
	// ShowTestCard borrows the display until dismissal or Close. Its
	// callbacks run on the machine lane, like the ROM traps.
	ShowTestCard func(index int, dismiss func()) func()
}

type Service struct {
	diskVerify           byte // shared across BASIC, Shell and transient programs
	ctx                  context.Context
	machine              *msx.Machine
	files                *dosfs.Files
	engine               *vbdos.Engine
	codec                *msxtext.Codec
	show                 func(int, func()) func()
	basicCommand         BASICCommand
	statement            *statement
	statementAddress     uint16
	entries              []uint16
	standaloneROM        bool
	dos                  *dosSession
	residentDOS2         *dosSession
	nativeDisk           basicDiskHooks
	roots                DirectoryRoots
	previousDirectory    [8]directoryPosition
	replacedVolume       [8]bool
	nativeDiskFiles      map[uint16]*nativeBASICFile
	nativeDiskOpens      *dosfs.OpenSet
	nativeDiskRecordSize uint16
	dos1                 dos1Boot
	diskDPBs             [8]uint16
	nativeSearch         bool
	bootPosition         Position
	diskChanged          [8]bool
	cpmImage             []byte
	cpm                  *netshell
}

// Attach installs fetch services on the validated original Disk ROM. Its
// INIT and Disk BASIC supply the public firmware interface.
func Attach(ctx context.Context, machine *msx.Machine, diskROM []byte, opts Options) (*Service, error) {
	if !msx.SupportsOriginalFloppyROM(diskROM) {
		return nil, localize.Errorf("VSX requires the supported original Disk ROM")
	}
	if machine == nil || machine.MasterTicks() != 0 || opts.Files == nil || opts.Codec == nil {
		return nil, localize.Errorf("VSX requires a fresh machine, file backings and a character codec")
	}
	if opts.Files.Drives() > 8 {
		return nil, localize.Errorf("VSX supports up to eight directory drives")
	}
	if len(opts.CPMROM) != 0 && !firmware.SupportsNetshell(opts.CPMROM) {
		return nil, localize.Errorf("VSX requires the supported Yamaha CP/M NET-SHELL revision")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s := &Service{ctx: ctx, machine: machine, files: opts.Files, codec: opts.Codec, show: opts.ShowTestCard,
		basicCommand: opts.BasicCommand, cpmImage: slices.Clone(opts.CPMROM), roots: opts.Roots}
	s.statementAddress = word(diskROM[4], diskROM[5])
	// The original INIENV initializes slot work and chains the timer hook.
	// The intercepted controller calls leave the physical motor timers idle.
	s.entries = []uint16{
		0x77a4, 0x77d5, 0x4010, 0x4013, 0x4016, 0x4019, 0x401c, 0x401f, 0x4029,
		diskBasicEntry,
		dos1ColdBoot, dos1System, dos1BootMedia, dos1StartSystem, dos1ReturnToBASIC,
		0x5947, 0x504e, 0x505d, 0x509f, 0x50a9, s.statementAddress,
	}
	for address := range fileEntries {
		s.entries = append(s.entries, address)
	}
	for _, address := range s.entries {
		if code, ok := machine.Memory.ROMTrap(msx.ROMDisk, address&(msx.PageSize-1)); !ok || code != 0 {
			return nil, localize.Errorf("VSX Disk ROM entry %04X is unavailable", address)
		}
	}
	engine, err := vbdos.NewFCB(opts.Files, guestMemory{machine}, vbdos.FCBOptions{
		Context: ctx, MSXDOS1: true, DirectoryFormat: vbdos.DirectoryMSXDOS1,
	})
	if err != nil {
		return nil, err
	}
	s.engine = engine
	var exact bool
	s.bootPosition, exact = s.restorePosition(opts.Position)
	if exact && !opts.SkipDOS1Boot {
		s.dos1, err = s.loadDOS1Boot(byte(s.bootPosition.Drive), s.bootPosition.Directory)
		if err != nil && opts.ReportBootError != nil {
			opts.ReportBootError(err)
		}
	}
	if opts.FallbackShell != nil {
		s.dos, err = newDOSSession(s, opts, opts.FallbackShell)
		if err != nil {
			return nil, errors.Join(err, engine.Close())
		}
	}
	machine.Traps.RegisterFetch(diskFetch, s.handleDisk)
	for _, address := range s.entries {
		machine.Memory.ArmROMTrap(msx.ROMDisk, address&(msx.PageSize-1), diskFetch)
	}
	return s, nil
}

// VolumeChanged resets the current directory of a physical drive. File
// references remain owned by their callers and are checked by the backing.
func (s *Service) VolumeChanged(drive int) {
	s.engine.ResetDirectory(drive)
	if s.dos != nil && s.dos.engine != s.engine {
		s.dos.engine.ResetDirectory(drive)
	}
	if drive >= 0 && drive < len(s.previousDirectory) {
		s.previousDirectory[drive] = directoryPosition{}
		s.diskChanged[drive] = true
	}
}

// VolumeReplaced drops the previous position even when the same letter now
// refers to a different disk with an identically named directory.
func (s *Service) VolumeReplaced(drive int) {
	s.VolumeChanged(drive)
	if drive >= 0 && drive < len(s.replacedVolume) {
		s.replacedVolume[drive] = true
		mask := uint16(1) << drive
		if s.dos != nil && s.dos.cpm != nil {
			s.dos.cpm.disk.Reset(mask)
		}
		if s.cpm != nil {
			s.cpm.disk.Reset(mask)
		}
	}
}

// HasOpenFiles reports open FCBs, including CP/M OPEN calls that have not
// acquired a host handle yet. The drive is a physical VSX position.
func (s *Service) HasOpenFiles(drive int) bool {
	return s.hasOpenFCBs(drive) ||
		s.dos != nil && s.dos.cpm != nil && s.dos.cpm.disk.HasOpenFiles(drive) ||
		s.cpm != nil && s.cpm.disk.HasOpenFiles(drive)
}

func (s *Service) Close() error {
	if s.engine == nil {
		return nil
	}
	if s.statement != nil {
		s.statement.finish()
	}
	var err error
	if s.dos != nil {
		err = errors.Join(s.dos.closeErr, s.dos.leave())
		if s.dos.engine != s.engine {
			err = errors.Join(err, s.dos.engine.Close())
		}
	}
	if s.residentDOS2 != nil {
		err = errors.Join(err, s.residentDOS2.closeDOS2())
		s.residentDOS2 = nil
	}
	if s.standaloneROM {
		err = errors.Join(err, s.closeNativeDiskFiles())
		for _, entry := range standaloneEntries {
			s.machine.Memory.ClearROMTrap(msx.ROMVSX, entry&0x3fff)
		}
		if boot := s.dos.bootROMEntry; boot != 0 {
			s.machine.Memory.ClearROMTrap(msx.ROMBIOS, boot)
		}
		s.machine.Traps.RegisterFetch(standaloneFetch, nil)
	}
	s.removeNativeDisk()
	for _, address := range s.entries {
		offset := address & (msx.PageSize - 1)
		if code, _ := s.machine.Memory.ROMTrap(msx.ROMDisk, offset); code == diskFetch {
			s.machine.Memory.ClearROMTrap(msx.ROMDisk, offset)
		}
	}
	s.machine.Traps.RegisterFetch(diskFetch, nil)
	err = errors.Join(err, s.engine.Close())
	if s.cpm != nil {
		err = errors.Join(err, s.cpm.close())
		s.cpm = nil
	}
	s.engine = nil
	return err
}

// These native entry addresses come from the original BIOS contract table.
// Non-file DOS calls are handled by the Disk ROM itself.
var fileEntries = map[uint16]byte{
	0x4462: 0x0f, 0x456f: 0x10,
	0x4fb8: 0x11, 0x5006: 0x12, 0x436c: 0x13,
	0x4775: 0x14, 0x477d: 0x15, 0x461d: 0x16, 0x4392: 0x17,
	0x4788: 0x21, 0x4793: 0x22, 0x501e: 0x23, 0x50c8: 0x24,
	0x47be: 0x26, 0x47b2: 0x27, 0x47d1: 0x28, 0x46ba: 0x2f, 0x4720: 0x30,
}

func (s *Service) handleDisk(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	address := call.Address&(msx.PageSize-1) | 0x4000
	if address == s.statementAddress {
		return s.handleStatement()
	}
	cpu := &m.CPU
	switch address {
	case 0x77a4, 0x401f:
	case 0x77d5:
		cpu.L = byte(s.files.Drives())
	case dos1ColdBoot, dos1System, dos1BootMedia, dos1StartSystem, dos1ReturnToBASIC:
		return s.handleDOS1Boot(address)
	case 0x504e:
		cpu.A = 0
		for drive := range s.files.Drives() {
			if s.files.Available(drive) {
				cpu.A |= 1 << drive
			}
		}
		cpu.B = 0
	case 0x505d:
		return s.dos1Allocation()
	case 0x509f:
		return m.AwaitHostIO(s.engine.ResetAll, func() msx.TrapDisposition {
			s.nativeSearch = false
			writeWord(m, diskDMA, 0x80)
			m.Write(diskDefault, 0)
			cpu.A, cpu.B = 0, 0
			return msx.TrapReturn
		})
	case 0x50a9:
		var err error
		engine := s.engine
		return m.AwaitHostIO(func() { err = engine.Flush() }, func() msx.TrapDisposition {
			cpu.A, cpu.B = 0, 0
			if err != nil {
				cpu.A = 0xff
			}
			return msx.TrapReturn
		})
	case 0x4010:
		if s.dos != nil && s.dos.active && s.dos.dos2Mode {
			return s.dos.diskBIOSIO(diskBIOSReturn)
		} else {
			return s.transferYamahaSectors(cpu.A, cpu.B, cpu.DE(), cpu.HL(), cpu.F&z80.FlagC != 0)
		}
	case 0x4013, 0x4016:
		return s.yamahaDiskParameters(address == 0x4013)
	case 0x401c, 0x4029:
		cpu.A, cpu.B = 2, 0
		cpu.F |= z80.FlagC
	case 0x4019:
		cpu.H, cpu.L = 0, 0 // no physical format choices
	case diskBasicEntry:
		if s.dos != nil && s.dos.active && s.dos.dos2Mode {
			return s.dos.diskEnterBASIC(nil)
		}
		return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
	case 0x5947:
		// Preserve the two native floppy workspaces for software that copies
		// DOS RAM to another machine, including when B: is backed by a folder.
		// Additional logical drives use only the invalid-cache marker.
		drive := m.Read(cpu.IX) // drive number written by native INIT
		if int(drive) < len(s.diskDPBs) {
			s.diskDPBs[drive] = cpu.IX
		}
		if drive == 0 || drive == 1 && s.files.Available(1) {
			return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
		}
		cpu.H, cpu.L, cpu.PC = 0, 1, call.Address+3
		return msx.TrapContinue
	default:
		fn, ok := fileEntries[address]
		if !ok {
			return msx.TrapUnhandled
		}
		return s.fileOperation(fn)
	}
	return msx.TrapReturn
}

func (s *Service) guestDiskDriver(drive byte) bool {
	if int(drive) >= len(s.diskDPBs) || s.diskDPBs[drive] == 0 {
		return false
	}
	// A resident DOS driver can replace a logical drive's DPB without
	// changing the corresponding physical volume or its sector backend.
	return s.machine.ReadWord(diskDPBTable+2*uint16(drive)) != s.diskDPBs[drive]
}

func (s *Service) fileOperation(fn byte) msx.TrapDisposition {
	m := s.machine
	cpu := &m.CPU
	fcb, count := cpu.DE(), cpu.HL()
	if fn == 0x2f || fn == 0x30 {
		drive := cpu.L
		if drive == 0xff {
			drive = m.Read(diskDefault)
		}
		if s.guestDiskDriver(drive) {
			return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
		}
		return s.transferYamahaSectors(drive, cpu.H, cpu.DE(), readWord(m, diskDMA), fn == 0x30)
	}
	guest := guestMemory{m}
	if fn == 0x12 {
		if s.nativeSearch {
			return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
		}
	} else {
		drive := guest.LoadByte(fcb + vbdos.FCBDrive)
		if drive == '?' {
			drive = 0
		}
		drive &= 0x0f
		if drive == 0 {
			drive = m.Read(diskDefault) + 1
		}
		native := s.guestDiskDriver(drive-1) || isDeviceFCB(guest, fcb)
		if fn == 0x11 {
			s.nativeSearch = native
		}
		if native {
			return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
		}
	}
	request, engine := fcbRequest{fn, fcb, count}, s.engine
	return request.run(m, nativeFCBMemory(m), func(guest vbdos.Guest) vbdos.FCBResult {
		if fn == 0x13 {
			// Disk BASIC's KILL fills only the drive and 8.3 pattern.
			address := fcb + vbdos.FCBExtent
			extent := guest.LoadByte(address)
			guest.StoreByte(address, 0)
			defer guest.StoreByte(address, extent)
		}
		return engine.CallDOS1(guest, fn, fcb, count, false)
	}, func(result vbdos.FCBResult) msx.TrapDisposition {
		if fn == 0x26 || fn == 0x27 {
			cpu.H, cpu.L = byte(result.Records>>8), byte(result.Records)
			m.Write(0xf306, 0)
			if fn == 0x27 {
				cpu.F &^= z80.FlagC | z80.FlagZ
			}
		}
		cpu.A, cpu.B = result.Status, 0
		return msx.TrapReturn
	})
}

func isDeviceFCB(guest guestMemory, fcb uint16) bool {
	// Native DOS pseudo-devices with a colon stay in the original handler.
	for i := uint16(1); i <= 8; i++ {
		if guest.LoadByte(fcb+i) == ':' {
			return true
		}
	}
	return false
}

func word(low, high byte) uint16 { return uint16(low) | uint16(high)<<8 }

func push(m *msx.Machine, address uint16) {
	m.CPU.SP -= 2
	m.Write(m.CPU.SP, byte(address))
	m.Write(m.CPU.SP+1, byte(address>>8))
}
