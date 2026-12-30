package vsx

import (
	"context"
	"time"

	"go.one-one.info/dos83"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
)

// A DOS2 entry is supplied as a path in guest RAM or a previously returned FIB.
type dos2Entry struct {
	path    []byte
	fib     dos2.FIB
	fromFIB bool
}

func (d *dosSession) readDOS2Entry(address uint16) (entry dos2Entry, err error) {
	if !d.valid(address, 1) {
		return entry, dos2.TransferAbove64K
	}
	entry.fromFIB = d.LoadByte(address) == 0xff
	if entry.fromFIB {
		entry.fib, err = d.dos2FIB(address)
	} else {
		entry.path, err = d.dos2String(address)
	}
	return entry, err
}

func (entry dos2Entry) resolve(ctx context.Context, files *dos2.Files, selected byte, directory bool) (int, string, error) {
	if entry.fromFIB {
		return files.FIBPath(ctx, entry.fib)
	}
	return files.ResolvePath(selected, entry.path, directory)
}

func (d *dosSession) dos2IOControl() msx.TrapDisposition {
	m := d.service.machine
	ctx, files := d.service.ctx, d.dos2.files
	c := &m.CPU
	handle, operation, input := c.B, c.A, c.DE()
	device, err := files.HandleDevice(handle)
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}

	columns, rows := d.Columns(), uint16(24)
	if columns == 80 && m.VDP.Registers[9]&0x80 != 0 {
		rows = 26
	}
	dimensions := rows<<8 | uint16(columns)
	ready := !m.BIOSKeyboardEmpty()
	var value uint16
	work := func() { value, err = files.IOControl(ctx, handle, operation, input, ready, dimensions) }
	finish := func() msx.TrapDisposition {
		if err == nil {
			if operation != 2 && operation != 3 {
				c.D = byte(value >> 8)
			}
			c.E = byte(value)
		}
		return d.dos2Result(dos2.FileStatus(err))
	}
	// Only these operations stat a regular file. Console polling stays local.
	if device == 0 && (operation == 0 || operation == 2) {
		return m.AwaitHostIO(work, finish)
	}
	work()
	return finish()
}

type dos2MetadataRequest struct {
	entry                  dos2Entry
	fn, mode, handle, attr byte
	drive                  byte
	clock, date            uint16
	when                   time.Time
	clockErr               error
}

type dos2MetadataResult struct {
	value       byte
	clock, date uint16
}

func (d *dosSession) dos2Metadata(fn byte) msx.TrapDisposition {
	if fn == 0x4b {
		return d.dos2IOControl()
	}
	m := d.service.machine
	c := &m.CPU
	ctx, files := d.service.ctx, d.dos2.files
	if fn != 0x4c && c.A > 1 {
		return d.dos2Result(dos2.InvalidSubfunction)
	}
	finish := func(result dos2MetadataResult, err error) msx.TrapDisposition {
		if err == nil {
			switch fn {
			case 0x4c:
				c.B = result.value
			case 0x50, 0x55:
				c.L = result.value
			case 0x51, 0x56:
				setBasicFilePair(&c.D, &c.E, result.clock)
				setBasicFilePair(&c.H, &c.L, result.date)
			}
		}
		return d.dos2Result(dos2.FileStatus(err))
	}
	if fn == 0x4c || fn == 0x55 || fn == 0x56 {
		device, err := files.HandleDevice(c.B)
		if err != nil || device != 0 {
			return finish(dos2MetadataResult{}, err)
		}
	}
	request := dos2MetadataRequest{
		fn: fn, mode: c.A, handle: c.B, attr: c.L, drive: d.drive, clock: c.IX, date: c.HL(),
	}
	var err error
	if fn <= 0x51 {
		request.entry, err = d.readDOS2Entry(c.DE())
		if err != nil {
			return finish(dos2MetadataResult{}, err)
		}
	}
	if fn == 0x55 && request.mode == 1 {
		request.when, request.clockErr = d.dos2FileTime()
	}
	var result dos2MetadataResult
	return m.AwaitHostIO(func() {
		result, err = request.run(ctx, files)
	}, func() msx.TrapDisposition { return finish(result, err) })
}

func (r dos2MetadataRequest) run(ctx context.Context, files *dos2.Files) (result dos2MetadataResult, err error) {
	var drive int
	var name string
	if r.fn <= 0x51 {
		drive, name, err = r.entry.resolve(ctx, files, r.drive, r.fn != 0x4c)
		if err != nil {
			return result, err
		}
		if _, device := dos2.DeviceName(name); device {
			return result, nil
		}
	}
	switch r.fn {
	case 0x4c:
		same, err := files.TestHandle(ctx, r.handle, drive, name)
		if same {
			result.value = 255
		}
		return result, err
	case 0x50, 0x55:
		var attr *byte
		if r.mode == 1 {
			attr = &r.attr
		}
		switch {
		case r.fn == 0x50:
			result.value, err = files.EntryAttributes(ctx, drive, name, attr)
		case attr == nil:
			result.value, err = files.HandleAttributes(ctx, r.handle, nil)
		case r.clockErr != nil:
			err = r.clockErr
		default:
			result.value, err = files.HandleAttributesAt(ctx, r.handle, attr, r.when)
		}
		return result, err
	case 0x51, 0x56:
		var stamp *time.Time
		if r.mode == 1 {
			value, err := dos2.DecodeFileTime(r.clock, r.date)
			if err != nil {
				return result, err
			}
			stamp = &value
		}
		var value time.Time
		if r.fn == 0x51 {
			value, err = files.EntryTime(ctx, drive, name, stamp)
		} else {
			value, err = files.HandleTime(ctx, r.handle, stamp)
		}
		if err == nil {
			result.clock, result.date, err = dos2.FileTimeWords(value)
		}
		return result, err
	}
	return result, dos2.InvalidSubfunction
}

func (d *dosSession) dos2Namespace(fn byte) msx.TrapDisposition {
	if fn >= 0x52 {
		return d.dos2HandleNamespace(fn)
	}
	m := d.service.machine
	ctx, files, selected := d.service.ctx, d.dos2.files, d.drive
	entry, err := d.readDOS2Entry(m.CPU.DE())
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	if !entry.fromFIB && dos2.DotLeaf(entry.path) {
		return d.dos2Result(dos2.DotOperation)
	}

	var rawTarget []byte
	var targetErr error
	if fn != 0x4d {
		rawTarget, targetErr = d.dos2String(m.CPU.HL())
	}
	return m.AwaitHostIO(func() {
		var drive int
		var name string
		drive, name, err = entry.resolve(ctx, files, selected, true)
		if err != nil {
			return
		}
		if _, device := dos2.DeviceName(name); device {
			return
		}
		var pattern dos83.Name
		var destination string
		if fn != 0x4d {
			if targetErr != nil {
				err = targetErr
				return
			}
			pattern, destination, err = files.NamespaceTarget(rawTarget, fn == 0x4e)
			if err != nil {
				return
			}
		}
		err = files.Namespace(ctx, drive, name, fn, pattern, destination)
	}, func() msx.TrapDisposition { return d.dos2Result(dos2.FileStatus(err)) })
}

func (d *dosSession) dos2NamespaceTarget(fn byte) (dos83.Name, string, error) {
	var pattern dos83.Name
	if fn == 0x4d || fn == 0x52 {
		return pattern, "", nil
	}
	raw, err := d.dos2String(d.service.machine.CPU.HL())
	if err != nil {
		return pattern, "", err
	}
	return d.dos2.files.NamespaceTarget(raw, fn == 0x4e || fn == 0x53)
}

func (d *dosSession) dos2HandleNamespace(fn byte) msx.TrapDisposition {
	m := d.service.machine
	files, ctx := d.dos2.files, d.service.ctx
	handle := m.CPU.B
	device, err := files.HandleDevice(handle)
	if err != nil && !(fn == 0x52 && err == dos2.DeadHandle) {
		return d.dos2Result(dos2.FileStatus(err))
	}
	if device != 0 && fn != 0x52 {
		return d.dos2Result(0)
	}
	pattern, destination, err := d.dos2NamespaceTarget(fn)
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	when, clockErr := d.dos2FileTime()
	complete := func(cause error, next func(error) msx.TrapDisposition) msx.TrapDisposition {
		if fn != 0x52 {
			return next(cause)
		}
		var err error
		return m.AwaitHostIO(func() {
			err = files.FinishHandleDeleteAt(ctx, handle, cause, when)
		}, func() msx.TrapDisposition {
			d.refreshDOS2Redirection()
			return next(err)
		})
	}
	result := func(err error) msx.TrapDisposition {
		return d.dos2Result(dos2.FileStatus(err))
	}
	if clockErr != nil {
		return complete(clockErr, result)
	}
	drive, driveErr := files.HandleDrive(handle)
	var attempt func() msx.TrapDisposition
	attempt = func() msx.TrapDisposition {
		var err error
		var deleted bool
		return m.AwaitHostIO(func() {
			err = files.HandleNamespaceAt(ctx, handle, fn, pattern, destination, when)
			deleted = fn == 0x52 && err == nil
			if deleted {
				err = files.FinishHandleDeleteAt(ctx, handle, nil, when)
			}
		}, func() msx.TrapDisposition {
			if deleted {
				d.refreshDOS2Redirection()
				return result(err)
			}
			if err == nil || driveErr != nil {
				return complete(err, result)
			}
			return d.dos2DiskIOAt(err, drive, true, 2, 0, func(action byte) msx.TrapDisposition {
				if action == 2 {
					return attempt()
				}
				return complete(err, result)
			}, func(next func() msx.TrapDisposition) msx.TrapDisposition {
				return complete(err, func(error) msx.TrapDisposition { return next() })
			})
		})
	}
	return attempt()
}
