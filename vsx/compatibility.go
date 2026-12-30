package vsx

import (
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

type compatibilityMode uint8

const (
	compatDOS1 compatibilityMode = iota
	compatDOS2
	compatCPM22
)

func (d *dosSession) defaultCompatibility() compatibilityMode {
	if d.preferred != nil {
		return *d.preferred
	}
	if d.defaultCPM22 {
		return compatCPM22
	}
	if d.defaultDOS2 {
		return compatDOS2
	}
	return compatDOS1
}

func (d *dosSession) compatibility() compatibilityMode {
	if d.dos2Mode {
		return compatDOS2
	}
	if d.cpmMode {
		return compatCPM22
	}
	return compatDOS1
}

func (d *dosSession) Compatibility() string {
	if !d.service.standaloneROM {
		return ""
	}
	return [...]string{"DOS1", "DOS2", "CPM22"}[d.compatibility()]
}

func (d *dosSession) SetCompatibility(name string, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	if !d.service.standaloneROM || !d.active {
		return done(localize.New("COMPAT requires the standalone shell"))
	}
	var mode compatibilityMode
	switch strings.ToUpper(name) {
	case "DOS1":
		mode = compatDOS1
	case "DOS2":
		mode = compatDOS2
	case "CPM22":
		mode = compatCPM22
	default:
		return done(localize.New("Use COMPAT DOS1, DOS2 or CPM22"))
	}
	if mode == d.compatibility() && mode != compatCPM22 {
		d.preferred = &mode
		return done(nil)
	}
	if d.comExit != nil || d.commandFrame != nil || d.dos2 != nil || d.dos2Shell != nil || len(d.biosCalls) != 0 {
		return done(localize.New("Finish the current DOS operation before changing compatibility"))
	}
	m := d.service.machine
	if mode == compatDOS2 && !hasDOS2Mapper(m.Memory) {
		return done(localize.New("DOS2 requires a memory mapper of at least 128 KiB"))
	}
	drive := d.DriveFiles().PhysicalDrive(int(d.drive))
	if !d.files.Available(drive) {
		return done(localize.New("The current drive is unavailable"))
	}
	var restored []int
	var err error
	return d.AwaitHostIO(func() {
		err = d.engine.Flush()
		if err != nil || mode != compatCPM22 {
			return
		}
		var probe *cpmProcess
		probe, restored, err = d.prepareCPM(drive)
		if err == nil {
			err = d.releaseCPM(probe)
		}
	}, func() msx.TrapDisposition {
		if err != nil {
			return done(err)
		}
		d.restoreCPMDirectories(restored)
		if mode != d.compatibility() {
			err = d.switchCompatibility(mode, drive)
		}
		if err == nil {
			d.preferred = &mode
		}
		return done(err)
	})
}

func (d *dosSession) switchCompatibility(mode compatibilityMode, drive int) error {
	m := d.service.machine
	if mode == compatDOS2 {
		if err := d.publishShellProgram(); err != nil {
			d.withdrawShellProgram()
			return err
		}
	}
	if d.dos2Mode {
		d.withdrawShellProgram()
		d.removeDOS2Mapper()
		d.restoreBDOSVectors()
	}
	d.dos2Mode, d.cpmMode = mode == compatDOS2, mode == compatCPM22
	d.cpmResident = cpmResident{}
	d.cpmUser = 0
	d.dos2Drives = nil
	d.drive = byte(drive)
	d.diskAllocationMask = 0
	if d.dos2Mode {
		var banks [4]byte
		for page := range banks {
			banks[page], _ = m.Memory.MapperSegmentForSlot(d.workspaceSlot(), uint16(page*msx.PageSize))
		}
		d.dos2Drives = d.files.WithDriveAssignments(8)
		d.initDOS2Workspace(banks)
	} else {
		d.dos1FATSize = d.dos1AllocationCapacity()
	}
	d.mapDOS()
	d.prefix(false)
	m.CPU.SP = d.shellStackTop()
	return nil
}

func (d *dosSession) withdrawShellProgram() {
	if d.releaseShellProgram != nil {
		d.releaseShellProgram()
		d.releaseShellProgram = nil
	}
}

func (d *dosSession) installBDOSVectors() {
	m := d.service.machine
	for i, address := range dos2BDOSVectors {
		m.Memory.ReadBlock(address, d.bdosVectors[i][:])
		netshellJump(m, address, d.residentAddress(dos2BDOS))
	}
}

func (d *dosSession) restoreBDOSVectors() {
	m := d.service.machine.Memory
	bank := d.ram(3)
	for i, address := range dos2BDOSVectors {
		if bank.Read(m, address) == 0xc3 && word(bank.Read(m, address+1), bank.Read(m, address+2)) == d.residentAddress(dos2BDOS) {
			for offset, value := range d.bdosVectors[i] {
				bank.Write(m, address+uint16(offset), value)
			}
		}
	}
}
