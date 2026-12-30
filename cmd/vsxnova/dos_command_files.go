package main

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

var errDOSInvalidDrive = localize.New("Invalid drive")

const dosTextListingBlockSize = 512

func (d *dosShell) resolve(name string) (int, string, error) {
	return d.fileView().resolve(name)
}

func (d dosFileView) resolve(name string) (int, string, error) {
	return d.resolvePath(name, d.dos2)
}

func (d dosFileView) resolvePath(name string, absolute bool) (int, string, error) {
	drive := int(d.drive)
	if len(name) >= 2 && name[1] == ':' {
		index, ok := vbdosDrive(strings.ToUpper(name[:2]))
		if !ok {
			return 0, "", diskfs.ErrInvalidPath
		}
		drive, name = index, name[2:]
	}
	cwd, ok := d.directories.Directory(drive)
	if !ok || !d.files.Available(drive) {
		return 0, "", errDOSInvalidDrive
	}
	if !absolute {
		name = strings.TrimLeft(name, `/\`)
	}
	name, err := dosfs.Resolve(cwd, name)
	return drive, name, err
}

func (d *dosShell) typeFile(name string, paged bool) msx.TrapDisposition {
	if device, ok := dos2.DeviceName(name); ok {
		if device == dos2.Console {
			return d.typeConsole()
		}
		return d.completeCommand(dosSuccess)
	}
	view := d.fileView()
	drive, name, err := view.resolve(name)
	if err != nil {
		return d.commandError(err)
	}
	if view.excludes(dosLocation{drive, name}) {
		return d.commandError(fs.ErrNotExist)
	}
	ctx, files := view.ctx, view.files
	physical := files.PhysicalDrive(drive)
	files = files.Physical()
	var file diskfs.Handle
	return d.AwaitHostIO(func() {
		file, err = files.Open(ctx, physical, name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	}, func() msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		d.listing = file.Close
		source := io.NewSectionReader(file, 0, sn.MaxInt64)
		input := &consoleOutputReader{await: d.AwaitHostIO, next: func() ([]byte, error) {
			chunk := make([]byte, dosTextListingBlockSize)
			n, err := source.Read(chunk)
			return chunk[:n], err
		}}
		if d.pagesConsole(paged) {
			return pageConsoleOutput(d.DOSConsole, d.codec, input, func(err error) msx.TrapDisposition {
				return d.finishListing("\r\n", err)
			})
		}
		trailer := "\r\n"
		if paged {
			trailer = ""
		}
		return d.typeChunk(input, trailer)
	})
}

func (d *dosShell) typeConsole() msx.TrapDisposition {
	return d.ReadConsoleFileLine(func(data []byte, key byte) msx.TrapDisposition {
		switch key {
		case 3, 0x1b:
			return d.stopOutput(key)
		}
		next := func() msx.TrapDisposition {
			if key == 0x1a {
				return d.completeCommand(dosSuccess)
			}
			return d.typeConsole()
		}
		// The console reader has already echoed the line on screen.
		if d.CommandOutputRedirected() && len(data) != 0 {
			return d.writeOutput(data, next)
		}
		return next()
	})
}

func (d *dosShell) finishListing(trailer string, err error) msx.TrapDisposition {
	return d.awaitListingClose(func(closeErr error) msx.TrapDisposition {
		if errors.Is(err, errOutputStopped) {
			if closeErr != nil {
				return d.commandError(closeErr)
			}
			return d.stopPagedOutput(err)
		}
		if err := errors.Join(err, closeErr); err != nil {
			return d.commandError(err)
		}
		return d.commandResult(trailer, dosSuccess)
	})
}

func (d *dosShell) typeChunk(input *consoleOutputReader, trailer string) msx.TrapDisposition {
	return input.readNext(func(chunk []byte, err error) msx.TrapDisposition {
		if err != nil && !errors.Is(err, io.EOF) {
			return d.finishListing(trailer, err)
		}
		if end := bytes.IndexByte(chunk, 0x1a); end >= 0 {
			chunk, err = chunk[:end], io.EOF
		}
		return d.writeOutput(chunk, func() msx.TrapDisposition {
			if err == nil && len(chunk) > 0 {
				if d.CommandOutputRedirected() {
					return d.PollBreak(true, func(key byte) msx.TrapDisposition {
						if key == 0 {
							return d.typeChunk(input, trailer)
						}
						d.stopCommandSequence()
						return d.awaitListingClose(func(err error) msx.TrapDisposition {
							if err != nil {
								return d.commandError(err)
							}
							return d.handleKeyboardBreak(key, nil, func() msx.TrapDisposition { return d.completeCommand(dosFailure) })
						})
					})
				}
				return d.typeChunk(input, trailer)
			}
			return d.finishListing(trailer, nil)
		})
	})
}

func (d *dosShell) takeListing() func() error {
	close := d.listing
	d.listing = nil
	return close
}

func (d *dosShell) closeListing() error {
	if close := d.takeListing(); close != nil {
		return close()
	}
	return nil
}

func (d *dosShell) awaitListingClose(done func(error) msx.TrapDisposition) msx.TrapDisposition {
	close := d.takeListing()
	if close == nil {
		return done(nil)
	}
	var err error
	return d.AwaitHostIO(func() { err = close() }, func() msx.TrapDisposition { return done(err) })
}
