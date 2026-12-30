package vsx

import (
	"errors"
	"fmt"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
)

const (
	shellProgramName     = "VSXSH.COM"
	shellProgramFunction = 0xf0
	shellProgramKey      = 0x5356
)

var shellProgramCode = string([]byte{
	0x11, shellProgramKey & 0xff, shellProgramKey >> 8, // LD DE,5356h
	0x0e, shellProgramFunction, 0xcd, 5, 0, // LD C,F0h; CALL 5
	0x47, 0x0e, 0x62, 0xc3, 5, 0, // If the request returns, terminate with A as status.
})

type dos2CommandFrame struct {
	previous    *dos2CommandFrame
	process     dos2Process
	cpu         z80.CPU
	pages       dos2Pages
	tpa         []byte
	bios        [dosBIOSSize]byte
	program     *dos2Program
	shellFiles  *dos2.Files
	shell       DOSShell
	session     ConsoleSession
	exit        func(ProgramExit) msx.TrapDisposition
	dma         uint16
	names       [2][dos2.EnvironmentMaxString + 1]byte
	nameLengths [2]int
}

func (d *dosSession) publishShellProgram() error {
	for drive := range d.files.Drives() {
		if !d.files.Available(drive) {
			continue
		}
		release, err := d.files.PublishRootFile(d.service.ctx, drive, shellProgramName, shellProgramCode)
		if errors.Is(err, diskfs.ErrNotSupported) {
			continue
		}
		if err != nil {
			return err
		}
		d.releaseShellProgram = release
		env, err := d.Environment()
		if err != nil {
			return err
		}
		shell, err := env.Lookup("SHELL")
		if err != nil || shell != "" {
			return err
		}
		return env.Set("SHELL", fmt.Sprintf("%c:\\%s", 'A'+drive, shellProgramName))
	}
	return nil
}

func (d *dosSession) runShellProgram() msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	if !d.active || len(d.biosCalls) != 0 || c.DE() != shellProgramKey {
		return d.dos2Result(dos2.InvalidSubfunction)
	}
	length := int(m.Read(0x80))
	tail, ok := d.ReadBlock(0x81, length)
	if !ok || length > DOSCommandTailLimit {
		return d.dos2Result(dos2.InvalidSubfunction)
	}
	frame, err := d.suspendDOS2Program()
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	d.commandFrame = frame
	d.dos2Shell, d.dos2, d.comExit = frame.process.files, nil, nil
	d.prepareTransient(d.shellStackTop(), d.residentAddress(dosCommand))
	d.openShell()
	return d.shell.RunCommand(tail, func(status byte) msx.TrapDisposition {
		if err := d.resumeDOS2Program(); err != nil && status == 0 {
			status = 1
		}
		return d.dos2Terminate(status, 0)
	})
}

func (d *dosSession) suspendDOS2Program() (*dos2CommandFrame, error) {
	m := d.service.machine
	frame := &dos2CommandFrame{
		previous: d.commandFrame, cpu: m.CPU, pages: d.dos2Pages(),
		program: d.dos2, shellFiles: d.dos2Shell, shell: d.shell, session: d.session, exit: d.comExit, dma: d.dma,
	}
	for i, name := range []string{"PROGRAM", "PARAMETERS"} {
		n, err := d.dos2.files.GetEnvironment([]byte(name), frame.names[i][:])
		if err != nil {
			return nil, err
		}
		frame.nameLengths[i] = n - 1
	}
	process, err := d.beginDOS2Process(d.dos2.files)
	if err != nil {
		return nil, err
	}
	frame.process = process
	// Child COMs use the canonical TPA. The caller's other mapper segments
	// stay allocated to it and are restored by selecting the saved pages.
	d.mapDOS()
	frame.tpa = make([]byte, d.dos2TPATop())
	m.Memory.ReadBlock(0, frame.tpa)
	m.Memory.ReadBlock(d.residentAddress(dosBIOSTable), frame.bios[:])
	return frame, nil
}

func (d *dosSession) resumeDOS2Program() error {
	return d.unwindDOS2Program(true)
}

func (d *dosSession) unwindDOS2Program(restoreGuest bool) error {
	frame := d.commandFrame
	err := d.closeShell()
	err = errors.Join(err, d.endDOS2Process(frame.process))
	d.commandFrame = frame.previous
	d.shell, d.session, d.dos2Shell, d.dos2 = frame.shell, frame.session, frame.shellFiles, frame.program
	d.comExit, d.dma = frame.exit, frame.dma
	if !restoreGuest {
		return err
	}
	err = errors.Join(err, d.dos2.files.SetProgramEnvironment(
		frame.names[0][:frame.nameLengths[0]], frame.names[1][:frame.nameLengths[1]],
	))
	m := d.service.machine
	d.mapDOS()
	m.Memory.WriteBlock(0, frame.tpa)
	m.Memory.WriteBlock(d.residentAddress(dosBIOSTable), frame.bios[:])
	// Commands may change the default drive. Keep the DOS prefix in sync.
	d.SetDrive(d.drive)
	d.restoreDOS2Pages(frame.pages)
	c := &m.CPU
	cpu := frame.cpu
	cpu.Cycles, cpu.R, cpu.R800 = c.Cycles, c.R, c.R800
	cpu.Interrupted, cpu.NMIRequested, cpu.Vector = c.Interrupted, c.NMIRequested, c.Vector
	*c = cpu
	return err
}
