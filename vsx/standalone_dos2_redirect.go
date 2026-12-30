package vsx

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"
	"time"

	"go.one-one.info/oem"
	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
)

// DOSRedirection names the standard streams a shell command replaces.
// An empty name leaves that stream inherited from its caller.
type DOSRedirection struct {
	Input, Output, Error  string
	PipeInput, PipeOutput diskfs.Handle
	Append, AppendError   bool
	ErrorToOutput         bool
}

func (r DOSRedirection) Active() bool {
	return r.Input != "" || r.Output != "" || r.Error != "" || r.ErrorToOutput
}

func (d *dosSession) RedirectCommand(redirection DOSRedirection, done func(DOSRestore, error) msx.TrapDisposition) msx.TrapDisposition {
	ctx, selected := d.service.ctx, d.drive
	return d.withCommandStreams(func(files *dos2.Files, when time.Time, codec *oem.Codec) error {
		for target, stream := range [...]struct {
			path         string
			appendOutput bool
			pipe         diskfs.Handle
		}{
			{redirection.Input, false, redirection.PipeInput},
			{redirection.Output, redirection.Append, redirection.PipeOutput},
			{redirection.Error, redirection.AppendError, nil},
		} {
			if stream.path == "" {
				continue
			}
			drive, name, err := resolveRedirection(files, selected, codec, stream.path)
			if err == nil {
				if stream.pipe != nil {
					err = files.RedirectPipe(ctx, byte(target), drive, name, stream.pipe, when)
				} else {
					err = files.RedirectCommand(ctx, byte(target), drive, name, stream.appendOutput, when)
				}
			}
			if err != nil {
				return localize.Errorf("%s: %w", stream.path, err)
			}
		}
		if redirection.ErrorToOutput {
			return files.RedirectCommandErrorToOutput(ctx, when)
		}
		return nil
	}, done)
}

func (d *dosSession) withCommandStreams(prepare func(*dos2.Files, time.Time, *oem.Codec) error,
	done func(DOSRestore, error) msx.TrapDisposition) msx.TrapDisposition {
	if !d.dos2Mode || d.dos2 != nil {
		return done(nil, dos2.InvalidSubfunction)
	}
	when, err := d.dos2FileTime()
	if err != nil {
		return done(nil, err)
	}
	codec, err := oem.Lookup(d.files.Codepage())
	if err != nil {
		return done(nil, err)
	}
	previous := d.dos2Shell
	process, err := d.beginDOS2Process(previous)
	if err != nil {
		return done(nil, err)
	}
	restore := func() (func() error, error) {
		d.dos2Shell = previous
		return d.prepareEndDOS2Process(process)
	}
	return d.AwaitHostIO(func() {
		err = prepare(process.files, when, codec)
	}, func() msx.TrapDisposition {
		if err == nil {
			d.dos2Shell = process.files
			return done(func() (DOSRestoreWork, error) {
				work, err := restore()
				if work == nil {
					return nil, err
				}
				return func() (func(), error) { return nil, work() }, err
			}, nil)
		}
		work, restoreErr := restore()
		err = errors.Join(err, restoreErr)
		if work == nil {
			return done(nil, err)
		}
		var closeErr error
		return d.AwaitHostIO(func() { closeErr = work() }, func() msx.TrapDisposition {
			return done(nil, errors.Join(err, closeErr))
		})
	})
}

// OpenCommandOutputs retains extra destinations in a command scope without
// replacing stdin, stdout or stderr.
func (d *dosSession) OpenCommandOutputs(paths []string, appendOutput bool,
	done func(func([]byte) error, DOSRestore, error) msx.TrapDisposition) msx.TrapDisposition {
	type location struct {
		drive int
		name  string
	}
	driveFiles, ctx, selected := d.DriveFiles(), d.service.ctx, d.drive
	var write func([]byte) error
	return d.withCommandStreams(func(files *dos2.Files, when time.Time, codec *oem.Codec) error {
		targets := make([]location, len(paths))
		seen := make(map[location]bool)
		checkOpen := func(target location) error {
			if _, device := dos2.DeviceName(target.name); device {
				return nil
			}
			// In particular, appending to stdin could keep extending it as
			// the command reads. Check retained objects across drive aliases.
			err := driveFiles.CheckPathOpen(ctx, target.drive, target.name)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		for i, name := range paths {
			drive, path, err := resolveRedirection(files, selected, codec, name)
			if err != nil {
				return localize.Errorf("%s: %w", name, err)
			}
			if device, _ := dos2.DeviceName(path); device == dos2.Console {
				return localize.Errorf("%s: %w", name, dos2.InvalidDevice)
			}
			key := location{driveFiles.PhysicalDrive(drive), strings.ToUpper(path)}
			if seen[key] {
				return localize.Errorf("%s: repeated output file", name)
			}
			seen[key] = true
			targets[i] = location{drive, path}
			if err := checkOpen(targets[i]); err != nil {
				return localize.Errorf("%s: %w", name, err)
			}
		}
		handles := make([]byte, 0, len(targets))
		for i, target := range targets {
			if appendOutput && i != 0 {
				if err := checkOpen(target); err != nil {
					return localize.Errorf("%s: %w", paths[i], err)
				}
			}
			handle, err := files.OpenCommandOutput(ctx, target.drive, target.name, appendOutput, when)
			if err != nil {
				return localize.Errorf("%s: %w", paths[i], err)
			}
			handles = append(handles, handle)
		}
		write = func(data []byte) error {
			for i, handle := range handles {
				if _, err := files.Write(ctx, handle, data); err != nil {
					return localize.Errorf("%s: %w", paths[i], err)
				}
			}
			return nil
		}
		return nil
	}, func(close DOSRestore, err error) msx.TrapDisposition { return done(write, close, err) })
}

func resolveRedirection(files *dos2.Files, selected byte, codec *oem.Codec, path string) (int, string, error) {
	raw, err := codec.Encode([]byte(path))
	if err != nil {
		return 0, "", err
	}
	return files.ResolvePath(selected, raw, false)
}

func (d *dosSession) CommandOutputRedirected() bool {
	if d.dos2Shell == nil {
		return false
	}
	device, _ := d.dos2Shell.HandleDevice(1)
	return device != dos2.Console
}

// ReadRedirectedInput reads a bounded block or a text line from the
// shell's standard input. The console editor handles ordinary keyboard input.
func (d *dosSession) ReadRedirectedInput(limit int, line bool, done func([]byte, bool, error) msx.TrapDisposition) msx.TrapDisposition {
	files, ctx := d.dos2Shell, d.service.ctx
	if files == nil {
		return done(nil, false, nil)
	}
	device, err := files.HandleDevice(0)
	if device == dos2.Console {
		return done(nil, false, err)
	}
	if err != nil {
		return done(nil, true, err)
	}
	var data []byte
	return d.AwaitHostIO(func() {
		data, err = readCommandInput(ctx, files, limit, line)
	}, func() msx.TrapDisposition { return done(data, true, err) })
}

func readCommandInput(ctx context.Context, files *dos2.Files, limit int, line bool) ([]byte, error) {
	if !line {
		data := make([]byte, limit)
		n, err := files.Read(ctx, 0, data)
		if errors.Is(err, dos2.EndOfFile) {
			err = nil
		}
		return data[:n], err
	}
	read := func() (byte, bool, error) {
		var data [1]byte
		n, err := files.Read(ctx, 0, data[:])
		if errors.Is(err, dos2.EndOfFile) {
			err = nil
		}
		return data[0], n != 0, err
	}
	data := make([]byte, 0, limit)
	for len(data) < limit {
		key, ok, err := read()
		if err != nil || !ok {
			return data, err
		}
		switch key {
		case '\n':
			return data, nil
		case '\r':
			// Consume the LF in CRLF while leaving the next byte of
			// a CR-only file available to the next input command.
			next, ok, err := read()
			if err == nil && ok && next != '\n' {
				_, err = files.Seek(ctx, 0, 1, -1)
			}
			return data, err
		}
		data = append(data, key)
	}
	return data, nil
}

func (d *dosSession) WriteRedirectedOutput(data []byte, done func(bool, error) msx.TrapDisposition) msx.TrapDisposition {
	return d.writeRedirectedStream(1, data, done)
}

func (d *dosSession) WriteRedirectedError(data []byte, done func(bool, error) msx.TrapDisposition) msx.TrapDisposition {
	return d.writeRedirectedStream(2, data, done)
}

func (d *dosSession) writeRedirectedStream(handle byte, data []byte, done func(bool, error) msx.TrapDisposition) msx.TrapDisposition {
	files, ctx := d.dos2Shell, d.service.ctx
	if files == nil {
		return done(false, nil)
	}
	device, err := files.HandleDevice(handle)
	if err != nil || device == dos2.Console {
		return done(false, err)
	}
	data = bytes.Clone(data)
	return d.AwaitHostIO(func() {
		_, err = files.Write(ctx, handle, data)
	}, func() msx.TrapDisposition { return done(true, err) })
}
