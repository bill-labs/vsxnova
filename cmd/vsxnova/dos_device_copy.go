package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
)

const dosDeviceDrive = -1

func isDOSDevice(name string) bool { _, ok := dos2.DeviceName(name); return ok }

func (p dosLocation) device() dos2.Device {
	if p.drive == dosDeviceDrive {
		device, _ := dos2.DeviceName(p.name)
		return device
	}
	return 0
}

func (v dosFileView) copyDestination(name string) (dosLocation, error) {
	if isDOSDevice(name) {
		return dosLocation{dosDeviceDrive, name}, nil
	}
	drive, path, err := v.resolve(name)
	return dosLocation{drive, path}, err
}

func (v dosFileView) copySources(specs []string, listDirectory bool) ([]dosEntry, error) {
	if !slices.ContainsFunc(specs, isDOSDevice) {
		return v.fileSources(specs, listDirectory)
	}
	seen := make(map[dosLocation]bool)
	var sources []dosEntry
	for _, spec := range specs {
		if isDOSDevice(spec) {
			sources = append(sources, dosEntry{location: dosLocation{dosDeviceDrive, spec}})
			continue
		}
		matches, err := v.fileSources([]string{spec}, listDirectory)
		if err != nil {
			return nil, err
		}
		for _, source := range matches {
			key := source.location.folded()
			if !seen[key] {
				seen[key] = true
				sources = append(sources, source)
			}
		}
	}
	return sources, nil
}

func (i dosTransferItem) usesDevice() bool {
	return i.target.device() != 0 || slices.ContainsFunc(i.sources, func(p dosLocation) bool { return p.device() != 0 })
}

// Device transfers use continuations for keyboard and screen I/O and the
// same staged disk publication and cancellation as other COPY commands.
type dosDeviceCopy struct {
	input                     diskfs.Handle
	output                    *dosfs.StagedWrite
	inputInfo                 diskfs.Info
	readFiles                 []dosEntry
	inputOffset, outputOffset int64
	buffer, verify            []byte
}

func (j *dosTransfer) startDeviceCopy() msx.TrapDisposition {
	d, item := j.shell, j.active
	if item.target.device() == dos2.Console && slices.ContainsFunc(item.sources, func(p dosLocation) bool { return p.device() == dos2.Console }) {
		return j.finish(dosfs.ErrCopyToSelf)
	}
	j.sourceIndex = 0
	stream := &dosDeviceCopy{}
	j.stream = stream
	if item.target.device() == dos2.Console {
		stream.buffer = make([]byte, dosTextListingBlockSize)
	} else {
		stream.buffer = make([]byte, dosCopyBufferSize)
	}
	if item.target.device() != 0 {
		return j.deviceCopyRead()
	}
	return j.awaitTransferIO(func() error {
		options := diskfs.OpenOptions{Mode: 0o666}
		if j.previous != nil {
			options.Mode = j.previous.Mode.Perm()
		}
		if j.verify {
			options.Flags = diskfs.OpenRead
			stream.verify = make([]byte, len(stream.buffer))
		}
		var err error
		stream.output, err = d.files.Stage(d.ctx, item.target.drive, item.target.name, j.previous, options)
		return err
	}, j.deviceCopyRead)
}

func (j *dosTransfer) deviceCopyRead() msx.TrapDisposition {
	d := j.shell
	return d.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return j.cancel(key)
		}
		if j.sourceIndex == len(j.active.sources) {
			return j.finishDeviceCopy()
		}
		source := j.active.sources[j.sourceIndex]
		switch source.device() {
		case dos2.Console:
			return d.ReadConsoleFileLine(func(data []byte, key byte) msx.TrapDisposition {
				if key == 3 || key == 0x1b {
					return j.cancel(key)
				}
				return j.deviceCopyWrite(data, key == 0x1a)
			})
		case 0:
			var data []byte
			var end bool
			return j.awaitTransferIO(func() error {
				var err error
				data, end, err = j.readDeviceCopyFile(source)
				return err
			}, func() msx.TrapDisposition { return j.deviceCopyWrite(data, end) })
		default:
			j.sourceIndex++
			return j.deviceCopyRead()
		}
	})
}

func (j *dosTransfer) readDeviceCopyFile(source dosLocation) ([]byte, bool, error) {
	d, s := j.shell, j.stream
	if s.input == nil {
		var err error
		s.input, err = d.files.Open(d.ctx, source.drive, source.name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
		if err != nil {
			return nil, false, err
		}
		s.inputInfo, err = s.input.Stat(d.ctx)
		if err != nil {
			return nil, false, err
		}
		if s.inputInfo.Type&diskfs.TypeRegular == 0 {
			return nil, false, diskfs.ErrInvalidArgument
		}
		if err := j.checkSourceRange(s.inputInfo); err != nil {
			return nil, false, err
		}
		s.inputOffset = 0
	}
	n, err := s.input.ReadAt(s.buffer, s.inputOffset)
	if err != nil && err != io.EOF {
		return nil, false, err
	}
	s.inputOffset += int64(n)
	if uint64(s.inputOffset) > s.inputInfo.Size {
		return nil, false, dosfs.ErrSourceChanged
	}
	if err == io.EOF && uint64(s.inputOffset) < s.inputInfo.Size {
		return nil, false, io.ErrUnexpectedEOF
	}
	end := uint64(s.inputOffset) == s.inputInfo.Size
	if j.ascii || !j.binary && j.active.target.device() == dos2.Console {
		if eof := bytes.IndexByte(s.buffer[:n], 0x1a); eof >= 0 {
			n, end = eof, true
		}
	}
	if end {
		info, err := s.input.Stat(d.ctx)
		if err == nil && !dosfs.SameFileVersion(s.inputInfo, info) {
			err = dosfs.ErrSourceChanged
		}
		err = errors.Join(err, s.input.Close())
		s.input = nil
		if err != nil {
			return nil, false, err
		}
		s.readFiles = append(s.readFiles, dosEntry{location: source, info: s.inputInfo})
	} else if n == 0 {
		return nil, false, io.ErrNoProgress
	}
	return s.buffer[:n], end, nil
}

func (j *dosTransfer) deviceCopyWrite(data []byte, end bool) msx.TrapDisposition {
	next := func() msx.TrapDisposition {
		if end {
			j.sourceIndex++
		}
		return j.deviceCopyRead()
	}
	if len(data) == 0 {
		return next()
	}
	switch j.active.target.device() {
	case dos2.Console:
		return j.shell.Output(data, next)
	case 0:
		return j.awaitTransferIO(func() error { return j.stream.write(j.shell.ctx, data) }, next)
	default:
		return next()
	}
}

func (j *dosTransfer) finishDeviceCopy() msx.TrapDisposition {
	s := j.stream
	complete := func() msx.TrapDisposition {
		j.stream = nil
		return j.doneItem()
	}
	if s.output == nil {
		return complete()
	}
	return j.awaitTransferIO(func() error {
		for _, source := range s.readFiles {
			p := source.location
			if err := j.shell.files.CheckFileVersion(j.shell.ctx, p.drive, p.name, source.info); err != nil {
				return err
			}
		}
		if j.ascii {
			if err := s.write(j.shell.ctx, []byte{0x1a}); err != nil {
				return err
			}
		}
		return s.output.Commit(j.shell.ctx, diskfs.AttrUpdate{})
	}, complete)
}

func (s *dosDeviceCopy) write(ctx context.Context, data []byte) error {
	h := s.output.Handle()
	if err := dosfs.WriteFull(h, data, s.outputOffset); err != nil {
		return err
	}
	if s.verify != nil {
		if err := h.Sync(ctx); err != nil {
			return err
		}
		got := s.verify[:len(data)]
		n, err := h.ReadAt(got, s.outputOffset)
		if err != nil {
			return err
		}
		if n != len(got) {
			return io.ErrUnexpectedEOF
		}
		if !bytes.Equal(got, data) {
			return dos2.DiskWriteError
		}
	}
	s.outputOffset += int64(len(data))
	return nil
}

func (s *dosDeviceCopy) close(ctx context.Context) error {
	var err error
	if s.input != nil {
		err = s.input.Close()
	}
	return errors.Join(err, s.output.Abort(ctx))
}
