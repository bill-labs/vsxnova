package vsx

import (
	"errors"
	"io/fs"
	"path"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const (
	dos1ColdBoot      = 0x59f3 // cold boot hook after Disk ROM initialization
	dos1System        = 0x65c4 // native CALL SYSTEM after parsing its arguments
	dos1Prepare       = 0x65cc // console prelude and native DOS workspace allocator
	dos1BootMedia     = 0x5ae7 // native boot-sector lookup
	dos1StartSystem   = 0x5ae4 // native handoff to the sector loader
	dos1ReturnToBASIC = 0x5b3a
	dos1LoadAddress   = 0x0100
)

type dos1Boot struct {
	image     []byte
	drive     byte
	directory string
	active    bool
}

func (s *Service) handleDOS1Boot(address uint16) msx.TrapDisposition {
	m := s.machine
	cpu := &m.CPU
	switch address {
	case dos1ColdBoot:
		if s.dos != nil {
			s.dos.resetOnBoot()
		}
		m.Write(diskDefault, byte(s.bootPosition.Drive))
		if s.dos1.image != nil {
			// The cold path normally hands off to executable boot-sector
			// code. File-backed boot needs the native SYSTEM allocator.
			cpu.PC = dos1Prepare
			return msx.TrapContinue
		}
	case dos1System:
		if cpu.F&z80.FlagZ == 0 {
			break
		}
		if s.dos1.image == nil {
			cpu.PC = 0x7315 // Disk BASIC's SYSTEM failure path
			return msx.TrapContinue
		}
		cpu.PC = dos1Prepare
		return msx.TrapContinue
	case dos1BootMedia:
		if s.dos1.image == nil {
			cpu.F |= z80.FlagC
		} else {
			cpu.A = s.dos1.drive + 1
			cpu.F &^= z80.FlagC
		}
		return msx.TrapReturn
	case dos1StartSystem:
		if s.dos1.image == nil {
			break
		}
		s.engine.ResetAll()
		s.nativeSearch = false
		if err := s.engine.SetDirectory(int(s.dos1.drive), s.dos1.directory); err != nil {
			s.dos1 = dos1Boot{}
			cpu.PC = dos1ReturnToBASIC
			return msx.TrapContinue
		}
		m.Memory.WriteBlock(dos1LoadAddress, s.dos1.image)
		s.dos1.image, s.dos1.active = nil, true
		m.Write(diskDefault, s.dos1.drive)
		m.Write(diskDMA, 0x80)
		m.Write(diskDMA+1, 0)
		// MSXDOS.SYS starts in page 0 RAM with Disk ROM mapped in page 1.
		// BASIC's stack is near the memory that the DOS loader relocates.
		// Use the Disk ROM's boot stack in page 3 for the non-returning handoff.
		cpu.PC, cpu.SP = dos1LoadAddress, 0xc200
		cpu.IFF1, cpu.IFF2, cpu.PendingEI = true, true, false
		return msx.TrapContinue
	case dos1ReturnToBASIC:
		if s.dos != nil && s.dos.active && s.dos.dos2Mode {
			return s.dos.diskEnterBASIC(nil)
		}
		if s.dos1.active {
			s.engine.ResetAll()
			s.nativeSearch = false
		}
		s.dos1 = dos1Boot{}
	}
	return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
}

// loadDOS1Boot uses the drive's DOS names for folders and FAT images alike.
// Missing system files leave the drive unbootable. I/O errors are reported.
func (s *Service) loadDOS1Boot(drive byte, directory string) (_ dos1Boot, err error) {
	if !s.files.Available(int(drive)) {
		return dos1Boot{}, nil
	}
	open := func(file string) (diskfs.Handle, uint64, error) {
		name := path.Join(directory, file)
		info, err := s.files.Stat(s.ctx, int(drive), name)
		if err != nil {
			return nil, 0, err
		}
		if info.Type&diskfs.TypeRegular == 0 {
			return nil, 0, diskfs.ErrInvalidArgument
		}
		handle, err := s.files.Open(s.ctx, int(drive), name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
		return handle, info.Size, err
	}
	system, size, systemErr := open("MSXDOS.SYS")
	if system != nil {
		defer func() { err = errors.Join(err, system.Close()) }()
	}
	command, commandSize, commandErr := open("COMMAND.COM")
	if command != nil {
		defer func() { err = errors.Join(err, command.Close()) }()
	}
	if errors.Is(systemErr, diskfs.ErrNotSupported) && errors.Is(commandErr, diskfs.ErrNotSupported) {
		return dos1Boot{}, nil
	}
	if systemErr != nil && !errors.Is(systemErr, fs.ErrNotExist) {
		return dos1Boot{}, localize.Errorf("drive %c: MSXDOS.SYS: %w", 'A'+drive, systemErr)
	}
	if commandErr != nil && !errors.Is(commandErr, fs.ErrNotExist) {
		return dos1Boot{}, localize.Errorf("drive %c: COMMAND.COM: %w", 'A'+drive, commandErr)
	}
	if system == nil || command == nil {
		return dos1Boot{}, nil
	}
	if size == 0 || size > 0x4000-dos1LoadAddress || commandSize == 0 {
		return dos1Boot{}, localize.Errorf("drive %c: invalid DOS1 system file size", 'A'+drive)
	}
	image := make([]byte, size)
	if _, err := system.ReadAt(image, 0); err != nil {
		return dos1Boot{}, localize.Errorf("drive %c: MSXDOS.SYS: %w", 'A'+drive, err)
	}
	return dos1Boot{image: image, drive: drive, directory: directory}, nil
}

func (s *Service) dos1Allocation() msx.TrapDisposition {
	m := s.machine
	cpu := &m.CPU
	drive := int(cpu.E) - 1
	if drive == -1 {
		drive = int(m.Read(diskDefault))
	}
	if s.guestDiskDriver(byte(drive)) {
		return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
	}
	m.Write(0xf306, 0) // preserve the allocation call's own result registers
	if !s.files.Available(drive) {
		cpu.A = 0xff
		return msx.TrapReturn
	}
	readWord := func(address uint16) uint16 { return word(m.Read(address), m.Read(address+1)) }
	dpb := readWord(diskDPBTable + 2*uint16(drive))
	sectorSize := readWord(dpb + 2)
	sectorsPerCluster := m.Read(dpb+6) + 1
	clusterSize := uint64(sectorSize) * uint64(sectorsPerCluster)
	if clusterSize == 0 {
		cpu.A = 0xff
		return msx.TrapReturn
	}
	// Advertise the capacity represented by the native DPB, accounting for
	// visible files in clusters without accessing sectors or a physical FAT.
	total := readWord(dpb + 14)
	fat := readWord(dpb + 19)
	var free uint64
	var err error
	return m.AwaitHostIO(func() {
		var entries []diskfs.DirEntry
		entries, err = s.files.ReadDir(s.ctx, drive, "/")
		if err != nil {
			return
		}
		free = uint64(total - min(total, 1))
		for _, entry := range entries {
			if !entry.Info.IsDir() {
				clusters := entry.Info.Size / clusterSize
				if entry.Info.Size%clusterSize != 0 {
					clusters++
				}
				free -= min(free, clusters)
			}
		}
	}, func() msx.TrapDisposition {
		if err != nil {
			cpu.A = 0xff
			return msx.TrapReturn
		}
		cpu.IX, cpu.IY = dpb, fat
		cpu.A = sectorsPerCluster
		cpu.B, cpu.C = byte(sectorSize>>8), byte(sectorSize)
		cpu.D, cpu.E = byte(total>>8), byte(total)
		cpu.H, cpu.L = byte(free>>8), byte(free)
		return msx.TrapReturn
	})
}
