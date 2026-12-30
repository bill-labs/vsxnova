package vsx

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"go.one-one.info/dos83"
	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
)

type dos2SearchRequest struct {
	entry    dos2Entry
	pattern  []byte
	template []byte
	when     time.Time
	clockErr error
	drive    byte
	attrs    byte
	create   bool
}

func (d *dosSession) dos2Find(fn byte) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	ctx, files := d.service.ctx, d.dos2.files
	output := c.IX
	if d.dos2OutputCapacity(output, len(dos2.FIB{})) != len(dos2.FIB{}) {
		return d.dos2Result(dos2.TransferAbove64K)
	}
	if fn == 0x40 && c.B&8 != 0 {
		return d.dos2VolumeLabel(c.DE(), output)
	}

	var fib dos2.FIB
	var err error
	var work func()
	if fn == 0x41 {
		var cursor dos2.FIB
		cursor, err = d.dos2FIB(output)
		work = func() { fib, err = files.FindNext(ctx, cursor) }
	} else {
		var request dos2SearchRequest
		request, err = d.readDOS2Search(fn)
		work = func() { fib, err = request.run(ctx, files) }
	}
	if err != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	return m.AwaitHostIO(work, func() msx.TrapDisposition {
		if err == nil || fn == 0x42 && fib[0] == 0xff {
			d.WriteBlock(output, fib[:])
		}
		return d.dos2Result(dos2.FileStatus(err))
	})
}

func (d *dosSession) readDOS2Search(fn byte) (dos2SearchRequest, error) {
	c := &d.service.machine.CPU
	r := dos2SearchRequest{drive: d.drive, attrs: c.B, create: fn == 0x42}
	if r.create && r.attrs&8 != 0 {
		return r, dos2.InvalidAttributes
	}
	var err error
	r.entry, err = d.readDOS2Entry(c.DE())
	if err != nil {
		return r, err
	}
	if r.entry.fromFIB {
		r.pattern, err = d.dos2String(c.HL())
		if err != nil {
			return r, err
		}
	}
	if r.create {
		// A wildcard uses the old filename in the output FIB as a template.
		// Its validity matters only once the pattern has been resolved.
		r.template, _ = d.ReadBlock(c.IX+1, 13)
		r.when, r.clockErr = d.dos2FileTime()
	}
	return r, nil
}

func (r dos2SearchRequest) run(ctx context.Context, files *dos2.Files) (dos2.FIB, error) {
	var drive int
	var dir string
	var pattern dos83.Name
	var err error
	if r.entry.fromFIB {
		pattern, err = files.SearchPattern(r.pattern)
	} else {
		drive, dir, pattern, err = files.ResolveSearch(r.drive, r.entry.path)
	}
	if err != nil {
		return dos2.FIB{}, err
	}

	if !r.create {
		if r.entry.fromFIB {
			return files.FindWithin(ctx, r.entry.fib, pattern, r.attrs)
		}
		return files.FindFirst(ctx, drive, dir, pattern, r.attrs)
	}

	var template dos83.Name
	if bytes.ContainsRune(pattern[:], '?') {
		if r.template == nil {
			return dos2.FIB{}, dos2.TransferAbove64K
		}
		end := bytes.IndexByte(r.template, 0)
		if end < 0 {
			return dos2.FIB{}, dos2.InvalidFilename
		}
		template, err = files.NameTemplate(r.template[:end])
		if err != nil {
			return dos2.FIB{}, err
		}
	}
	if r.clockErr != nil {
		return dos2.FIB{}, r.clockErr
	}
	if r.entry.fromFIB {
		return files.FindNewWithin(ctx, r.entry.fib, pattern, template, r.attrs, r.when)
	}
	return files.FindNew(ctx, drive, dir, pattern, template, r.attrs, r.when)
}

func (d *dosSession) dos2VolumeLabel(input, output uint16) msx.TrapDisposition {
	if input >= 0xfffe {
		return d.dos2Result(dos2.TransferAbove64K)
	}
	drive := d.drive + 1
	m := d.service.machine
	if letter := m.Read(input); letter == 0xff {
		fib, err := d.dos2FIB(input)
		if err != nil {
			return d.dos2Result(dos2.FileStatus(err))
		}
		drive = fib[25]
	} else if m.Read(input+1) == ':' {
		drive = (letter &^ 0x20) - 'A' + 1
	}
	files, ctx := d.DriveFiles(), d.service.ctx
	if !files.Available(int(drive) - 1) {
		return d.dos2Result(dos2.InvalidDrive)
	}
	original, _ := d.dos2FIB(output)
	var label [11]byte
	var err error
	return m.AwaitHostIO(func() {
		label, err = files.VolumeLabel(ctx, int(drive)-1)
	}, func() msx.TrapDisposition {
		if err == nil {
			fib := dos2.FIB{0: 0xff, 14: 8, 25: drive}
			copy(fib[1:14], strings.TrimRight(string(label[:]), " "))
			d.WriteBlock(output, fib[:])
			return d.dos2Result(0)
		}
		if !errors.Is(err, diskfs.ErrNotExist) && !errors.Is(err, diskfs.ErrNotSupported) {
			return d.dos2Result(dos2.FileStatus(err))
		}
		// An unlabeled volume still returns the FIB marker and drive on .NOFIL.
		// Leave its other public fields as supplied and invalidate an old cursor.
		fib := original
		fib[0], fib[25] = 0xff, drive
		clear(fib[26:])
		d.WriteBlock(output, fib[:])
		return d.dos2Result(dos2.NoFile)
	})
}
