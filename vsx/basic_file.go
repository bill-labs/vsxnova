package vsx

import (
	"context"
	"errors"
	"io"
	"strconv"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/vsx/basicnum"
)

const (
	basicFileInput  = 1
	basicFileOutput = 2
	basicFileRandom = 4
	basicFileAppend = 8
	basicFileBinary = 0x80
)

// BASIC owns the guest file blocks. VSX retains the matching file handles
// while the same BASIC session is suspended in the DOS command processor.
type nativeBASICFile struct {
	handle diskfs.Handle
	save   *dosfs.StagedWrite

	drive        int
	revision     uint64
	mode         byte
	recordSize   uint16
	offset, size int64
	buffer       [256]byte
	start, end   int
	backedUp     bool
	backup       byte
}

func (s *Service) nativeDiskGetPointer() msx.TrapDisposition {
	m, c := s.machine, &s.machine.CPU
	pointer := s.nativeDiskStack(1)
	setBasicFilePair(&c.H, &c.L, pointer)
	c.A = m.Read(pointer)
	c.F &^= z80.FlagC | z80.FlagZ
	if c.A == 0 {
		c.F |= z80.FlagZ
	}
	return s.nativeDiskReturn(2)
}

func (s *Service) nativeDiskOpen() msx.TrapDisposition {
	m := s.machine
	c := &m.CPU
	if c.F&z80.FlagC == 0 {
		return msx.TrapReturn
	}
	drive, mode, fcb := int(c.D)-1, c.E, c.HL()
	if drive < 0 {
		drive = int(s.basicDrive())
	}
	if !s.files.Available(drive) {
		return s.nativeDiskError(61)
	}
	flags := diskfs.OpenRead
	switch mode {
	case basicFileInput:
	case basicFileRandom:
		flags = diskfs.OpenRead | diskfs.OpenWrite | diskfs.OpenCreate
	case basicFileOutput, basicFileBinary:
		flags = diskfs.OpenWrite | diskfs.OpenCreate
	case basicFileAppend:
		flags = diskfs.OpenRead | diskfs.OpenWrite | diskfs.OpenCreate
	default:
		return s.nativeDiskError(54)
	}
	name, err := s.nativeDiskPath(drive)
	if err != nil {
		return s.nativeDiskError(56)
	}
	if s.nativeDiskFiles[fcb] != nil {
		return s.nativeDiskError(50)
	}
	// FILTAB[0] is BASIC's internal channel for SAVE and SAVE ,A. The
	// address moves with MAXFILES. Numbered OUTPUT channels truncate at OPEN.
	saving := mode == basicFileBinary || mode == basicFileOutput && fcb == readWord(m, readWord(m, basicFileTable))
	files, ctx := s.files, s.ctx
	file := &nativeBASICFile{drive: drive, mode: mode, recordSize: s.nativeDiskRecordSize}
	if file.recordSize == 0 {
		file.recordSize = 256
	}
	return m.AwaitHostIO(func() {
		if saving {
			file.save, err = files.BeginSave(ctx, drive, name)
			if err == nil {
				file.handle = file.save.Handle()
				file.revision = files.VolumeRevision(drive)
			}
			return
		}
		var handle diskfs.Handle
		handle, err = files.Open(ctx, drive, name, diskfs.OpenOptions{Flags: flags, Mode: 0o666})
		if err != nil {
			return
		}
		file.handle, file.revision = handle, files.VolumeRevision(drive)
		err = files.CheckOpen(ctx, handle, nil, 0)
		if err == nil && mode == basicFileOutput {
			err = handle.Truncate(ctx, 0)
		}
		if err == nil {
			var info diskfs.Info
			info, err = handle.Stat(ctx)
			file.size = int64(info.Size)
		}
		if err == nil && mode == basicFileInput {
			err = file.fill()
		}
		if err == nil && mode == basicFileAppend {
			err = file.seekAppend()
		}
		if err != nil {
			_ = handle.Close()
		}
	}, func() msx.TrapDisposition {
		if err != nil {
			return s.nativeDiskError(basicDiskError(err))
		}
		if s.nativeDiskFiles == nil {
			s.nativeDiskFiles = make(map[uint16]*nativeBASICFile)
		}
		s.nativeDiskFiles[fcb] = file
		if mode == basicFileAppend {
			mode = basicFileOutput
			file.mode = mode
		}
		m.Write(fcb, mode)
		m.Write(fcb+4, byte(drive+1))
		m.Write(fcb+7, 0)
		if mode == basicFileRandom {
			m.Memory.WriteBlock(fcb+9, file.buffer[:file.recordSize])
		}
		if mode == basicFileInput && file.end != 0 && file.buffer[0] == 0xff {
			m.Write(fcb+7, basicFileBinary)
		}
		writeWord(m, basicFilePointer, fcb)
		saved := s.nativeDiskStack(1)
		c.A, c.F = byte(saved>>8), byte(saved)
		setBasicFilePair(&c.H, &c.L, s.nativeDiskStack(2))
		return s.nativeDiskReturn(3)
	})
}

func (f *nativeBASICFile) fill() error {
	n, err := f.handle.ReadAt(f.buffer[:], f.offset)
	f.start, f.end = 0, n
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (f *nativeBASICFile) seekAppend() error {
	for f.offset < f.size {
		if err := f.fill(); err != nil {
			return err
		}
		for i, value := range f.buffer[:f.end] {
			if value == 0x1a {
				f.offset += int64(i)
				f.start, f.end = 0, 0
				return nil
			}
		}
		if f.end == 0 {
			break
		}
		f.offset += int64(f.end)
	}
	f.start, f.end = 0, 0
	return nil
}

func (f *nativeBASICFile) flush() error {
	if f.end == 0 {
		return nil
	}
	n, err := f.handle.WriteAt(f.buffer[:f.end], f.offset)
	f.offset += int64(n)
	f.size = max(f.size, f.offset)
	if err == nil && n != f.end {
		err = io.ErrShortWrite
	}
	if n > 0 {
		copy(f.buffer[:], f.buffer[n:f.end])
		f.end -= n
	}
	return err
}

func (f *nativeBASICFile) close(ctx context.Context, mode byte) error {
	if f.save != nil && mode != f.mode {
		return f.save.Abort(ctx)
	}
	var err error
	if mode == basicFileOutput {
		if f.end == len(f.buffer) {
			err = f.flush()
		}
		if err == nil {
			f.buffer[f.end] = 0x1a
			f.end++
		}
	}
	if err == nil && (mode == basicFileOutput || mode == basicFileBinary) {
		err = f.flush()
	}
	if f.save != nil {
		if err != nil {
			return errors.Join(err, f.save.Abort(ctx))
		}
		return f.save.Commit(ctx, diskfs.AttrUpdate{})
	}
	return errors.Join(err, f.handle.Close())
}

func (s *Service) registerBasicFileOpens() error {
	opens, err := s.files.RegisterOpens(func(yield func(uint64, diskfs.Handle) bool) {
		for fcb, file := range s.nativeDiskFiles {
			if !yield(uint64(fcb), file.handle) {
				return
			}
		}
	})
	s.nativeDiskOpens = opens
	return err
}

func (s *Service) closeNativeDiskFiles() (err error) {
	for _, file := range s.nativeDiskFiles {
		if file.save != nil {
			err = errors.Join(err, file.save.Abort(s.ctx))
		} else {
			err = errors.Join(err, file.close(s.ctx, file.mode))
		}
	}
	s.nativeDiskFiles = nil
	s.nativeDiskOpens.Release()
	return err
}

func (s *Service) releaseNativeFile(fcb uint16) {
	m := s.machine
	delete(s.nativeDiskFiles, fcb)
	m.Write(fcb, 0)
	m.Write(fcb+7, 0)
	writeWord(m, basicFilePointer, 0)
}

// A write error can jump directly to an ON ERROR handler without H.NTFL.
// Drop the internal FCB immediately so a retry can open channel zero.
func (s *Service) failNativeSave(fcb uint16, code byte) msx.TrapDisposition {
	file := s.nativeDiskFiles[fcb]
	if file == nil || file.save == nil {
		return s.nativeDiskError(code)
	}
	return s.machine.AwaitHostIO(func() { _ = file.save.Abort(s.ctx) }, func() msx.TrapDisposition {
		s.releaseNativeFile(fcb)
		return s.nativeDiskError(code)
	})
}

func (s *Service) nativeDiskClose() msx.TrapDisposition {
	m := s.machine
	fcb := s.nativeDiskStack(1)
	file := s.nativeDiskFiles[fcb]
	if file == nil {
		return msx.TrapReturn // native or cartridge device
	}
	mode := m.Read(fcb)
	var err error
	return m.AwaitHostIO(func() { err = file.close(s.ctx, mode) }, func() msx.TrapDisposition {
		s.releaseNativeFile(fcb)
		if err != nil {
			return s.nativeDiskError(basicDiskError(err))
		}
		m.CPU.A = 0
		m.CPU.F &^= z80.FlagZ | z80.FlagC
		setBasicFilePair(&m.CPU.H, &m.CPU.L, s.nativeDiskStack(2))
		return s.nativeDiskReturn(3)
	})
}

func (s *Service) nativeDiskRead() msx.TrapDisposition {
	m := s.machine
	fcb := m.CPU.HL()
	file := s.nativeDiskFiles[fcb]
	if file == nil {
		return msx.TrapReturn
	}
	if m.Read(fcb) != basicFileInput {
		return s.nativeDiskError(54)
	}
	finish := func() {
		value, eof := file.nextByte()
		if eof {
			m.CPU.F |= z80.FlagC
		} else {
			m.CPU.F &^= z80.FlagC
		}
		m.CPU.A = value
		setBasicFilePair(&m.CPU.B, &m.CPU.C, s.nativeDiskStack(1))
		setBasicFilePair(&m.CPU.D, &m.CPU.E, s.nativeDiskStack(2))
		setBasicFilePair(&m.CPU.H, &m.CPU.L, s.nativeDiskStack(3))
		s.nativeDiskReturn(4)
	}
	return s.nativeDiskReadBuffered(file, finish)
}

func (s *Service) nativeDiskReadBuffered(file *nativeBASICFile, finish func()) msx.TrapDisposition {
	if file.revision != s.files.VolumeRevision(file.drive) {
		return s.nativeDiskError(basicDiskError(diskfs.ErrMediaChanged))
	}
	if !file.backedUp && file.start == file.end && file.offset < file.size {
		var err error
		return s.machine.AwaitHostIO(func() { err = file.fill() }, func() msx.TrapDisposition {
			if err != nil {
				return s.nativeDiskError(basicDiskError(err))
			}
			finish()
			return msx.TrapContinue
		})
	}
	finish()
	return msx.TrapContinue
}

func (f *nativeBASICFile) nextByte() (byte, bool) {
	if f.backedUp {
		f.backedUp = false
		return f.backup, f.backup == 0x1a
	}
	if f.start >= f.end || f.buffer[f.start] == 0x1a {
		return 0x1a, true
	}
	value := f.buffer[f.start]
	f.start++
	f.offset++
	return value, false
}

func (s *Service) nativeDiskBackup() msx.TrapDisposition {
	file := s.nativeDiskFiles[s.machine.CPU.HL()]
	if file == nil {
		return msx.TrapReturn
	}
	file.backup, file.backedUp = s.machine.CPU.C, true
	return s.nativeDiskReturn(1)
}

func (s *Service) nativeDiskWrite() msx.TrapDisposition {
	m := s.machine
	fcb := m.CPU.HL()
	file := s.nativeDiskFiles[fcb]
	if file == nil {
		return msx.TrapReturn
	}
	if m.Read(fcb)&(basicFileOutput|basicFileBinary) == 0 {
		return s.failNativeSave(fcb, 54)
	}
	if file.revision != s.files.VolumeRevision(file.drive) {
		return s.failNativeSave(fcb, basicDiskError(diskfs.ErrMediaChanged))
	}
	af := s.nativeDiskStack(1)
	finish := func() msx.TrapDisposition {
		m.CPU.A, m.CPU.F = byte(af>>8), byte(af)
		setBasicFilePair(&m.CPU.B, &m.CPU.C, s.nativeDiskStack(2))
		setBasicFilePair(&m.CPU.D, &m.CPU.E, s.nativeDiskStack(3))
		setBasicFilePair(&m.CPU.H, &m.CPU.L, s.nativeDiskStack(4))
		return s.nativeDiskReturn(5)
	}
	if file.end+1 < len(file.buffer) {
		file.buffer[file.end] = byte(af >> 8)
		file.end++
		return finish()
	}
	var err error
	return m.AwaitHostIO(func() {
		if file.end == len(file.buffer) {
			if err = file.flush(); err != nil {
				return
			}
		}
		file.buffer[file.end] = byte(af >> 8)
		file.end++
		if file.end == len(file.buffer) {
			err = file.flush()
		}
	}, func() msx.TrapDisposition {
		if err != nil {
			return s.failNativeSave(fcb, basicDiskError(err))
		}
		return finish()
	})
}

func (s *Service) nativeDiskLocation() msx.TrapDisposition {
	file := s.nativeDiskFiles[s.machine.CPU.HL()]
	if file == nil {
		return msx.TrapReturn
	}
	if file.mode == basicFileRandom {
		return s.nativeDiskNumber((file.offset + int64(file.recordSize) - 1) / int64(file.recordSize))
	}
	if file.mode == basicFileInput {
		return s.nativeDiskNumber((file.offset + int64(file.end-file.start) + 127) / 128)
	}
	return s.nativeDiskNumber((file.offset + int64(file.end) + 127) / 128)
}

func (s *Service) nativeDiskLength() msx.TrapDisposition {
	file := s.nativeDiskFiles[s.machine.CPU.HL()]
	if file == nil {
		return msx.TrapReturn
	}
	size := file.size
	if file.mode == basicFileOutput {
		size = max(size, file.offset+int64(file.end))
	}
	return s.nativeDiskNumber(size)
}

func (s *Service) nativeDiskEOF() msx.TrapDisposition {
	fcb := s.machine.CPU.HL()
	file := s.nativeDiskFiles[fcb]
	if file == nil {
		return msx.TrapReturn
	}
	if s.machine.Read(fcb) != basicFileInput {
		return s.nativeDiskError(54)
	}
	return s.nativeDiskReadBuffered(file, func() {
		var result int64
		if file.backedUp && file.backup == 0x1a || !file.backedUp && (file.start == file.end || file.buffer[file.start] == 0x1a) {
			result = -1
		}
		s.nativeDiskNumber(result)
	})
}

func (s *Service) nativeDiskNumber(value int64) msx.TrapDisposition {
	if value >= -32768 && value <= 32767 {
		s.publishBasicNumber(basicnum.Integer(int16(value)))
	} else {
		number, err := basicnum.Decimal([]byte(strconv.FormatInt(value, 10)), 0, false, 8)
		if err != nil {
			return s.nativeDiskError(6)
		}
		s.publishBasicNumber(number)
	}
	return s.nativeDiskReturn(1)
}

func (s *Service) publishBasicNumber(value basicnum.Value) {
	m := s.machine
	var acc [16]byte
	offset := 0
	if value.Type == 2 {
		offset = 2
	}
	copy(acc[offset:], value.Data[:value.Type])
	m.Memory.WriteBlock(0xf7f6, acc[:]) // DAC
	m.Write(basicValueType, value.Type)
}
