package vsx

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"time"

	"go.one-one.info/oem"
	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/vbdos"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
)

type dos2Process struct {
	files    *dos2.Files
	parent   byte
	boundary byte
}

type dos2Program struct {
	dos2Process
	fcb              *vbdos.Engine
	error            dos2.Status
	abort, diskError uint16
	redirection      byte
	diskFrame        *dos2DiskFrame
	printEcho        bool
	outputColumn     int
	consoleInput     []byte
}

type dos2FCBGuest struct {
	vbdos.Guest
	directories   [8]string
	when          time.Time
	appendDrive   int
	appendPath    string
	appendPresent bool
	appendErr     error
}

func (g dos2FCBGuest) Directory(drive int) (string, error) {
	if drive < 0 || drive >= len(g.directories) || g.directories[drive] == "" {
		return "", dos2.InvalidDrive
	}
	return g.directories[drive], nil
}

func (g dos2FCBGuest) FileTime() time.Time { return g.when }

func (g dos2FCBGuest) AppendDirectory() (int, string, bool, error) {
	return g.appendDrive, g.appendPath, g.appendPresent, g.appendErr
}

func (d *dosSession) snapshotDOS2FCB(fn byte) dos2FCBGuest {
	var guest dos2FCBGuest
	for drive := range guest.directories {
		guest.directories[drive], _ = d.Directory(drive)
	}
	if fn == 0x0f {
		var raw [dos2.EnvironmentMaxString + 1]byte
		files := d.dos2.files
		n, err := files.GetEnvironment([]byte("APPEND"), raw[:])
		guest.appendErr = err
		if err == nil && n > 1 {
			guest.appendPresent = true
			guest.appendDrive, guest.appendPath, guest.appendErr = files.ResolvePath(d.drive, raw[:n-1], true)
		}
	}
	return guest
}

// Offsets in the DOS2 kernel arena, independent of guest TPA addresses.
const fileState, environmentState, environmentSize, processState = 0xc000, 0xc800, 4096, 0xd800

func (d *dosSession) kernelMemory() *dos2.KernelMemory {
	if d.dos2RAM == nil {
		d.dos2RAM = dos2.NewKernelMemory()
	}
	return d.dos2RAM
}

func (d *dosSession) Environment() (*dos2.Environment, error) {
	if d.environment != nil {
		return d.environment, nil
	}
	codec, err := oem.Lookup(d.DriveFiles().Codepage())
	if err != nil {
		return nil, err
	}
	d.environment, err = dos2.NewEnvironment(d.kernelMemory(), environmentState, environmentSize, codec)
	return d.environment, err
}

func (d *dosSession) openDOS2(name string, parameters []byte) ([]byte, error) {
	codec, err := oem.Lookup(d.DriveFiles().Codepage())
	if err != nil {
		return nil, err
	}
	program, err := codec.Encode([]byte(strings.ToUpper(name)))
	if err != nil {
		return nil, err
	}
	env, err := d.Environment()
	if err != nil {
		return nil, err
	}
	upper, err := env.Lookup("UPPER")
	if err != nil {
		return nil, err
	}
	tail := parameters
	if strings.EqualFold(upper, "ON") {
		text, err := codec.Decode(parameters)
		if err != nil {
			return nil, err
		}
		tail = make([]byte, 0, len(parameters))
		for _, r := range string(text) {
			b, ok := codec.EncodeUpperRune(r)
			if !ok || len(b) != 1 {
				return nil, dos2.InvalidFilename
			}
			tail = append(tail, b[0])
		}
	}
	process, err := d.beginDOS2Process(d.dos2Shell)
	if err != nil {
		return nil, err
	}
	fcb, err := d.newDOS2FCB()
	if err != nil {
		return nil, errors.Join(err, d.endDOS2Process(process))
	}
	if err := process.files.SetProgramEnvironment(program, parameters); err != nil {
		return nil, errors.Join(err, d.endDOS2Process(process), fcb.Close())
	}
	d.dos2 = &dos2Program{dos2Process: process, fcb: fcb}
	d.refreshDOS2Redirection()
	return tail, nil
}

func (d *dosSession) newDOS2FCB() (*vbdos.Engine, error) {
	return vbdos.NewFCB(d.DriveFiles(), nil, vbdos.FCBOptions{
		Context: d.service.ctx, MSXDOS2: true, DirectoryFormat: vbdos.DirectoryMSXDOS1,
	})
}

func (d *dosSession) newDOS2Files() (*dos2.Files, error) {
	files, err := dos2.New(d.DriveFiles(), d.kernelMemory(), fileState, d.engine)
	if err != nil {
		return nil, err
	}
	for _, init := range []func() error{
		files.InitStandard,
		func() error { return files.BindEnvironment(environmentState, environmentSize) },
		func() error { return files.EnableProcesses(processState) },
	} {
		if err := init(); err != nil {
			return nil, errors.Join(err, files.Close(context.WithoutCancel(d.service.ctx), time.Time{}))
		}
	}
	return files, nil
}

func (d *dosSession) beginDOS2Process(inherit *dos2.Files) (dos2Process, error) {
	if inherit == nil {
		files, err := d.newDOS2Files()
		return dos2Process{files: files}, err
	}
	parent, err := inherit.Fork()
	if err != nil {
		return dos2Process{}, err
	}
	process := dos2Process{files: inherit, parent: parent}
	process.boundary, err = inherit.CurrentProcess()
	if err != nil {
		return dos2Process{}, errors.Join(err, d.endDOS2Process(process))
	}
	return process, nil
}

func (d *dosSession) endDOS2Process(process dos2Process) error {
	work, err := d.prepareEndDOS2Process(process)
	if work != nil {
		err = errors.Join(err, work())
	}
	return err
}

func (d *dosSession) prepareEndDOS2Process(process dos2Process) (func() error, error) {
	ctx := context.WithoutCancel(d.service.ctx)
	when, err := d.dos2FileTime()
	if process.parent != 0 {
		finish, joinErr := process.files.PrepareJoinAt(process.parent, when, d.releaseDOS2Segments)
		if joinErr != nil {
			return nil, errors.Join(err, joinErr)
		}
		return func() error { return finish(ctx) }, err
	}
	d.releaseDOS2Segments(0)
	return func() error { return process.files.Close(ctx, when) }, err
}

func (d *dosSession) closeDOS2() error {
	p := d.dos2
	if p == nil {
		return nil
	}
	d.dos2 = nil
	err := d.endDOS2Process(p.dos2Process)
	if p.fcb != nil {
		err = errors.Join(err, ignoreExpiredFileSync(p.fcb.Close()))
	}
	return err
}

// Outside writes have already synchronized the old volume. End-of-process
// cleanup can encounter its invalidated FCBs while closing them.
func ignoreExpiredFileSync(err error) error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var remaining error
		for _, part := range joined.Unwrap() {
			remaining = errors.Join(remaining, ignoreExpiredFileSync(part))
		}
		return remaining
	}
	if errors.Is(err, diskfs.ErrMediaChanged) {
		return nil
	}
	return err
}

// File timestamps use the guest calendar, as in the previous DOS2 runtime.
func (d *dosSession) dos2FileTime() (time.Time, error) {
	m := d.service.machine
	return m.RTC.Time()
}

func (d *dosSession) dos2Result(status dos2.Status) msx.TrapDisposition {
	c := &d.service.machine.CPU
	d.dos2.error = status
	c.A, c.F = byte(status), status.ResultFlags()
	return msx.TrapReturn
}

func (d *dosSession) dos2FCBCall(request fcbRequest) msx.TrapDisposition {
	var when time.Time
	switch request.fn {
	case 0x15, 0x16, 0x22, 0x26, 0x28:
		var err error
		when, err = d.dos2FileTime()
		if err != nil {
			return d.dos2Result(dos2.DiskError)
		}
	}
	guest := d.snapshotDOS2FCB(request.fn)
	guest.when = when
	m, ctx, engine := d.service.machine, d.service.ctx, d.dos2.fcb
	return request.run(m, d.fcbMemory(), func(memory vbdos.Guest) vbdos.FCBResult {
		callGuest := guest
		callGuest.Guest = memory
		return engine.CallDOS2(ctx, callGuest, request.fn, request.address, request.count)
	}, func(result vbdos.FCBResult) msx.TrapDisposition {
		out := d.dos2Result(dos2.Status(result.Status))
		d.dos2.error = dos2.FileStatus(result.Cause)
		c := &m.CPU
		if request.fn == 0x26 || request.fn == 0x27 {
			setBasicFilePair(&c.H, &c.L, result.Records)
		} else {
			c.L, c.B = c.A, c.H
		}
		return out
	})
}

func (d *dosSession) dos2Call(fn byte) msx.TrapDisposition {
	c := &d.service.machine.CPU
	switch fn {
	case 0:
		return d.dos2Terminate(0, 0)
	case 0x0d, 0x5f:
		return d.dos2Flush(fn)
	case 0x1b, 0x2f, 0x30, 0x31, 0x67, 0x68, 0x69, 0x6a, 0x6e, 0x73, 0x74, 0x75, 0x76:
		return d.dos2Media(fn)
	case 0x40, 0x41, 0x42, 0x59, 0x5a:
		return d.dos2Directory(fn)
	case 0x43, 0x44:
		return d.dos2Open(fn)
	case 0x45, 0x46, 0x47, 0x48, 0x49, 0x4a:
		return d.dos2Handle(fn)
	case 0x4b, 0x4c, 0x50, 0x51, 0x55, 0x56:
		return d.dos2Metadata(fn)
	case 0x4d, 0x4e, 0x4f, 0x52, 0x53, 0x54:
		return d.dos2Namespace(fn)
	case 0x57: // GETDTA
		setBasicFilePair(&c.D, &c.E, d.dma)
	case 0x58: // VERIFY status
		c.B = d.service.diskVerify
	case 0x60: // FORK
		pid, err := d.dos2.files.Fork()
		if err == nil {
			c.B = pid
			d.refreshDOS2Redirection()
		}
		return d.dos2Result(dos2.FileStatus(err))
	case 0x61: // JOIN
		when, err := d.dos2FileTime()
		if err == nil {
			var primary, secondary byte
			primary, secondary, err = d.dos2.files.JoinWithinAt(d.service.ctx, c.B, d.dos2.boundary, when, d.releaseDOS2Segments)
			d.refreshDOS2Redirection()
			if err == nil {
				c.B, c.C = primary, secondary
			}
		}
		return d.dos2Result(dos2.FileStatus(err))
	case 0x62: // TERM
		return d.dos2Terminate(c.B, 0)
	case 0x63: // DEFAB
		d.dos2.abort = c.DE()
	case 0x64: // DEFER
		d.dos2.diskError = c.DE()
	case 0x65: // ERROR returns the previous status
		c.B = byte(d.dos2.error)
	case 0x66:
		return d.dos2Explain()
	case 0x5b, 0x5c, 0x5d:
		return d.dos2Parse(fn)
	case 0x5e:
		return d.dos2WholePath()
	case 0x6b, 0x6c, 0x6d:
		return d.dos2Environment(fn)
	case 0x6f: // DOSVER, kernel and command processor 2.20
		c.B, c.C, c.D, c.E = 2, 0x20, 2, 0x20
	case 0x70: // REDIR
		if c.A > 1 || c.A == 1 && c.B&^3 != 0 {
			return d.dos2Result(dos2.InvalidSubfunction)
		}
		old := d.dos2.redirection
		if c.A == 1 {
			d.dos2.redirection = c.B
		}
		c.B = old
	case shellProgramFunction:
		return d.runShellProgram()
	default:
		return d.dos2Result(dos2.InvalidSubfunction)
	}
	return d.dos2Result(0)
}

func (d *dosSession) dos2String(address uint16) ([]byte, error) {
	var raw []byte
	for at := int(address); len(raw) < 256; at++ {
		if at >= 0xffff {
			return nil, dos2.TransferAbove64K
		}
		value := d.LoadByte(uint16(at))
		if value == 0 {
			return raw, nil
		}
		raw = append(raw, value)
	}
	return nil, dos2.PathTooLong
}

func (d *dosSession) dos2FIB(address uint16) (dos2.FIB, error) {
	var fib dos2.FIB
	block, ok := d.ReadBlock(address, len(fib))
	if !ok {
		return fib, dos2.TransferAbove64K
	}
	copy(fib[:], block)
	return fib, nil
}

func (d *dosSession) dos2Open(fn byte) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	ctx, files := d.service.ctx, d.dos2.files
	// Nextor ignores the reserved mode bits in _OPEN and _CREATE.
	// MoonBlaster Wave sets bit 5 when opening its overlays.
	pointer, mode, attrs, defaultDrive := c.DE(), c.A&0x07, c.B, d.drive
	if !d.valid(pointer, 1) {
		return d.dos2Result(dos2.TransferAbove64K)
	}
	fromFIB := d.LoadByte(pointer) == 0xff
	var fib dos2.FIB
	var raw []byte
	var err error
	if fromFIB {
		if fn == 0x44 {
			return d.dos2Result(dos2.InvalidFilename)
		}
		fib, err = d.dos2FIB(pointer)
	} else {
		raw, err = d.dos2String(pointer)
	}
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	var when time.Time
	var clockErr error
	if fn == 0x44 {
		when, clockErr = d.dos2FileTime()
	}
	var handle byte
	return m.AwaitHostIO(func() {
		if fromFIB {
			handle, err = files.OpenFIB(ctx, fib, mode)
			return
		}
		var drive int
		var name string
		drive, name, err = files.ResolvePath(defaultDrive, raw, false)
		if err != nil {
			return
		}
		if device, ok := dos2.DeviceName(name); ok {
			handle, err = files.OpenDevice(device, mode)
		} else if fn == 0x43 {
			handle, err = files.Open(ctx, drive, name, mode)
		} else if clockErr == nil {
			handle, err = files.Create(ctx, drive, name, mode, attrs, when)
		} else {
			err = clockErr
		}
	}, func() msx.TrapDisposition {
		if err == nil {
			c.B = handle
		}
		d.refreshDOS2Redirection()
		return d.dos2Result(dos2.FileStatus(err))
	})
}

func (d *dosSession) dos2Handle(fn byte) msx.TrapDisposition {
	c := &d.service.machine.CPU
	ctx, files := d.service.ctx, d.dos2.files
	handle := c.B
	var err error
	switch fn {
	case 0x45, 0x46:
		when, clockErr := d.dos2FileTime()
		return d.service.machine.AwaitHostIO(func() {
			if fn == 0x45 {
				err = errors.Join(clockErr, files.CloseHandleAt(ctx, handle, when))
			} else if clockErr == nil {
				err = files.EnsureAt(ctx, handle, when)
			} else {
				err = clockErr
			}
		}, func() msx.TrapDisposition {
			if fn == 0x45 {
				d.refreshDOS2Redirection()
			}
			return d.dos2Result(dos2.FileStatus(err))
		})
	case 0x47:
		var n byte
		if n, err = files.Dup(handle); err == nil {
			c.B = n
		}
	case 0x48, 0x49:
		return d.dos2Transfer(fn == 0x49, handle, c.DE(), c.HL())
	case 0x4a:
		offset := int32(uint32(c.DE())<<16 | uint32(c.HL()))
		var position uint32
		if position, err = files.Seek(ctx, handle, c.A, offset); err == nil {
			setBasicFilePair(&c.D, &c.E, uint16(position>>16))
			setBasicFilePair(&c.H, &c.L, uint16(position))
		}
	}
	if fn == 0x47 {
		d.refreshDOS2Redirection()
	}
	return d.dos2Result(dos2.FileStatus(err))
}

func (d *dosSession) dos2Transfer(write bool, handle byte, address, size uint16) msx.TrapDisposition {
	c := &d.service.machine.CPU
	ctx, files := d.service.ctx, d.dos2.files
	finish := func(n int, err error) msx.TrapDisposition {
		setBasicFilePair(&c.H, &c.L, uint16(n))
		return d.dos2Result(dos2.FileStatus(err))
	}
	if size == 0 {
		return finish(0, files.ValidateHandle(handle))
	}
	device, err := files.Endpoint(handle, write)
	if err != nil {
		return finish(0, err)
	}
	if _, copied := d.copiedDOS2BDOS(); device == dos2.Console && (copied || !d.active) {
		return finish(0, dos2.InvalidDevice)
	}
	if write {
		buf, ok := d.ReadBlock(address, int(size))
		if !ok {
			return finish(0, dos2.TransferAbove64K)
		}
		if device == dos2.Console {
			done := func() msx.TrapDisposition { return finish(len(buf), nil) }
			if files.DeviceASCII(handle) {
				return d.dos2CharacterStatus(physicalConsole, func(bool) msx.TrapDisposition {
					return d.dos2CheckedOutput(handle, buf, done)
				})
			}
			return d.Output(buf, done)
		}
		return d.dos2WriteTransfer(handle, buf, 0, finish)
	}

	// A DOS2 disk read may advertise a buffer larger than the TPA when the
	// bytes remaining in the file fit. Device reads require the entire grant.
	capacity := d.dos2OutputCapacity(address, int(size))
	if device == dos2.Console {
		if capacity != int(size) {
			return finish(0, dos2.TransferAbove64K)
		}
		return d.dos2ConsoleRead(handle, address, int(size), finish)
	}
	buf := make([]byte, capacity)
	var n int
	return d.service.machine.AwaitHostIO(func() {
		n, err = files.ReadBounded(ctx, handle, buf, int(size))
	}, func() msx.TrapDisposition {
		if n != 0 {
			d.WriteBlock(address, buf[:n])
		} else if err == dos2.EndOfFile && device == dos2.Null && files.DeviceASCII(handle) && len(buf) != 0 {
			d.StoreByte(address, 0x1a)
		}
		var retry func() msx.TrapDisposition
		if n == 0 {
			retry = func() msx.TrapDisposition { return d.dos2Transfer(false, handle, address, size) }
		}
		return d.dos2TransferResult(handle, n, err, false, retry, finish)
	})
}

func (d *dosSession) dos2WriteTransfer(handle byte, data []byte, written int, finish func(int, error) msx.TrapDisposition) msx.TrapDisposition {
	ctx, files := d.service.ctx, d.dos2.files
	var n int
	var err error
	return d.service.machine.AwaitHostIO(func() {
		n, err = files.Write(ctx, handle, data)
	}, func() msx.TrapDisposition {
		written += n
		return d.dos2TransferResult(handle, written, err, true, func() msx.TrapDisposition {
			// Write already advanced the handle by n. Retry only the suffix
			// and retain the original guest buffer across the handler call.
			if n == len(data) {
				return finish(written, nil)
			}
			return d.dos2WriteTransfer(handle, data[n:], written, finish)
		}, finish)
	})
}

func (d *dosSession) dos2TransferResult(handle byte, n int, err error, write bool, retry func() msx.TrapDisposition, finish func(int, error) msx.TrapDisposition) msx.TrapDisposition {
	if _, copied := d.copiedDOS2BDOS(); copied {
		// The booted guest owns the original page 3. Report the disk error to
		// the loader instead of entering a DOS2 error handler on its old stack.
		return finish(n, err)
	}
	drive, driveErr := d.dos2.files.HandleDrive(handle)
	if err == nil || driveErr != nil {
		return finish(n, err)
	}
	return d.dos2DiskIO(err, drive, write, func(action byte) msx.TrapDisposition {
		if action == 3 && !errors.Is(err, diskfs.ErrMediaChanged) {
			return finish(n, nil)
		}
		if action == 2 && retry != nil {
			return retry()
		}
		return finish(n, err)
	})
}

func (d *dosSession) dos2Directory(fn byte) msx.TrapDisposition {
	c := &d.service.machine.CPU
	files := d.dos2.files
	if fn == 0x59 {
		drive := d.drive
		if c.B != 0 {
			drive = c.B - 1
		}
		if d.dos2OutputCapacity(c.DE(), 64) != 64 {
			return d.dos2Result(dos2.TransferAbove64K)
		}
		raw, err := files.DirectoryBytes(int(drive))
		if err == nil {
			d.WriteBlock(c.DE(), append(raw, 0))
		}
		return d.dos2Result(dos2.FileStatus(err))
	}
	if fn == 0x5a {
		return d.dos2ChangeDirectory(c.DE())
	}
	return d.dos2Find(fn)
}

func (d *dosSession) dos2ChangeDirectory(address uint16) msx.TrapDisposition {
	raw, err := d.dos2String(address)
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	logical, name, err := d.dos2.files.ResolvePath(d.drive, raw, true)
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	s, engine := d.service, d.engine
	request, err := s.directoryNavigation(d.DriveFiles(), engine, logical, name, d.dos2Mode)
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	return s.awaitDirectoryNavigation(engine, request, false, func(err error) msx.TrapDisposition {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, dosfs.ErrNotDirectory) {
			return d.dos2Result(dos2.NoDirectory)
		}
		return d.dos2Result(dos2.FileStatus(err))
	})
}
