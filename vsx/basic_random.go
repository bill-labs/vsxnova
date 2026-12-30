package vsx

import (
	"errors"
	"io"

	msx "go.one-one.info/vsxnova/core"
	sn "go.one-one.info/sn-go"
)

const (
	basicEqualToken       = 0xef
	basicNativeFileBuffer = 9
)

func (s *Service) nativeDiskOpenLength() msx.TrapDisposition {
	s.nativeDiskRecordSize = 256
	m := s.machine
	end := statementEnd(m, m.CPU.HL())
	cursor := skipNativeDiskSpaces(m, m.CPU.HL(), end)
	if cursor == end {
		return msx.TrapReturn
	}
	if cursor+3 >= end || m.Read(cursor) != 0xff || m.Read(cursor+1) != 0x92 {
		return msx.TrapReturn // native OPEN detects the unexpected suffix
	}
	cursor = skipNativeDiskSpaces(m, cursor+2, end)
	if m.Read(cursor) != basicEqualToken || byte(s.nativeDiskStack(1)) != basicFileRandom {
		return s.nativeDiskError(2)
	}
	fileNumber := m.CPU.A
	s.readNativeDiskInteger(cursor+1, 1, 256, func(size int64) {
		s.nativeDiskRecordSize = uint16(size)
		m.CPU.A = fileNumber
		s.nativeDiskReturn(0)
	})
	return msx.TrapContinue
}

func (s *Service) readNativeDiskInteger(start uint16, min, max int64, done func(int64)) {
	m := s.machine
	setBasicFilePair(&m.CPU.H, &m.CPU.L, start)
	accept := func() {
		value, err := readBASICNumber(m)
		if err != nil {
			s.nativeDiskError(13)
			return
		}
		v, err := value.Truncate(min, max)
		if err != nil || v < min || v > max {
			s.nativeDiskError(5)
			return
		}
		done(v)
	}
	if r := s.statement; r != nil {
		r.enter(basicEvaluate, start, accept)
	} else {
		s.callBASIC(basicEvaluate, accept)
	}
}

func skipNativeDiskSpaces(m *msx.Machine, cursor, end uint16) uint16 {
	for cursor < end && m.Read(cursor) == ' ' {
		cursor++
	}
	return cursor
}

func (s *Service) nativeDiskRecord() msx.TrapDisposition {
	m := s.machine
	fcb := m.CPU.HL()
	file := s.nativeDiskFiles[fcb]
	if file == nil {
		return msx.TrapReturn
	}
	if file.mode != basicFileRandom {
		return s.nativeDiskError(54)
	}
	write := s.nativeDiskStack(2)>>8 != 0
	cursor := s.nativeDiskStack(1)
	end := statementEnd(m, cursor)
	cursor = skipNativeDiskSpaces(m, cursor, end)
	if cursor == end {
		return s.transferNativeRecord(file, fcb, file.offset, end, write)
	}
	if m.Read(cursor) != ',' {
		return s.nativeDiskError(2)
	}
	s.readNativeDiskInteger(cursor+1, 1, sn.MaxUint32/int64(file.recordSize), func(record int64) {
		if skipNativeDiskSpaces(m, m.CPU.HL(), end) != end {
			s.nativeDiskError(2)
			return
		}
		s.transferNativeRecord(file, fcb, (record-1)*int64(file.recordSize), end, write)
	})
	return msx.TrapContinue
}

func (s *Service) transferNativeRecord(file *nativeBASICFile, fcb uint16, offset int64, cursor uint16, write bool) msx.TrapDisposition {
	m := s.machine
	address := fcb + basicNativeFileBuffer
	data := file.buffer[:file.recordSize]
	if write {
		m.Memory.ReadBlock(address, data)
	}
	var n int
	var err error
	if write {
		n, err = file.handle.WriteAt(data, offset)
		if err == nil && n != len(data) {
			err = io.ErrShortWrite
		}
		file.size = max(file.size, offset+int64(n))
	} else {
		n, err = file.handle.ReadAt(data, offset)
		if errors.Is(err, io.EOF) {
			clear(data[n:])
			err = nil
		}
	}
	file.offset = offset + int64(n)
	writeWord(m, basicFilePointer, 0)
	if err != nil {
		return s.nativeDiskError(basicDiskError(err))
	}
	if !write {
		m.Memory.WriteBlock(address, data)
	}
	setBasicFilePair(&m.CPU.H, &m.CPU.L, cursor)
	return s.nativeDiskReturn(3)
}

func (s *Service) nativeDiskField() msx.TrapDisposition {
	r := s.beginBASICStatement()
	if r == nil {
		return msx.TrapContinue
	}
	m := s.machine
	cursor := r.skipSpaces(m.CPU.HL())
	if m.Read(cursor) == '#' {
		cursor++
	}
	s.readNativeDiskInteger(cursor, 1, int64(m.Read(0xf85f)), func(number int64) {
		fcb := readWord(m, readWord(m, 0xf860)+2*uint16(number))
		file := s.nativeDiskFiles[fcb]
		if file == nil {
			r.fail(52)
			return
		}
		if file.mode != basicFileRandom {
			r.fail(54)
			return
		}
		r.nativeDiskFieldItem(m.CPU.HL(), fcb+basicNativeFileBuffer, file.recordSize)
	})
	return msx.TrapContinue
}

func (r *statement) nativeDiskFieldItem(cursor, address, remaining uint16) {
	s, m := r.service, r.service.machine
	cursor = r.skipSpaces(cursor)
	if cursor == r.end {
		r.finish()
		return
	}
	if m.Read(cursor) != ',' {
		r.fail(2)
		return
	}
	s.readNativeDiskInteger(cursor+1, 0, min(255, int64(remaining)), func(size int64) {
		cursor := r.skipSpaces(m.CPU.HL())
		if m.Read(cursor)&^32 != 'A' {
			r.fail(2)
			return
		}
		cursor = r.skipSpaces(cursor + 1)
		if m.Read(cursor)&^32 != 'S' {
			r.fail(2)
			return
		}
		setBasicFilePair(&m.CPU.H, &m.CPU.L, r.skipSpaces(cursor+1))
		r.enter(0x5ea4, m.CPU.HL(), func() {
			if m.Read(0xf663) != 3 {
				r.fail(13)
				return
			}
			descriptor := m.CPU.DE()
			m.Write(descriptor, byte(size))
			writeWord(m, descriptor+1, address)
			r.nativeDiskFieldItem(m.CPU.HL(), address+uint16(size), remaining-uint16(size))
		})
	})
}

func (s *Service) nativeDiskLeftSet() msx.TrapDisposition {
	return s.nativeDiskSetField(false)
}

func (s *Service) nativeDiskRightSet() msx.TrapDisposition {
	return s.nativeDiskSetField(true)
}

func (s *Service) nativeDiskSetField(right bool) msx.TrapDisposition {
	r := s.beginBASICStatement()
	if r == nil {
		return msx.TrapContinue
	}
	m := s.machine
	r.enter(0x5ea4, m.CPU.HL(), func() {
		if m.Read(0xf663) != 3 {
			r.fail(13)
			return
		}
		descriptor := m.CPU.DE()
		cursor := r.skipSpaces(m.CPU.HL())
		if cursor >= r.end || m.Read(cursor) != basicEqualToken {
			r.fail(2)
			return
		}
		setBasicFilePair(&m.CPU.H, &m.CPU.L, cursor+1)
		r.enter(basicEvaluate, m.CPU.HL(), func() {
			if r.skipSpaces(m.CPU.HL()) != r.end {
				r.fail(2)
				return
			}
			if m.Read(0xf663) != 3 {
				r.fail(13)
				return
			}
			r.enter(basicString, m.CPU.HL(), func() {
				n, address, err := readBasicString(m, m.CPU.HL())
				width, target, destErr := readBasicString(m, descriptor)
				if err != nil || destErr != nil {
					r.fail(5)
					return
				}
				if width == 0 {
					r.finish()
					return
				}
				data := make([]byte, width)
				for i := range data {
					data[i] = ' '
				}
				at := 0
				if right {
					at = max(0, width-n)
				}
				m.Memory.ReadBlock(address, data[at:at+min(n, width)])
				if s.nativeDiskFieldBuffer(target, width) || target >= readWord(m, 0xf69b) && target < readWord(m, 0xf672) {
					m.Memory.WriteBlock(target, data)
					r.finish()
					return
				}
				m.CPU.A = byte(width)
				r.enter(0x668e, m.CPU.HL(), func() { // GETSPA owns normal BASIC string storage.
					target := m.CPU.DE()
					writeWord(m, descriptor+1, target)
					m.Memory.WriteBlock(target, data)
					r.finish()
				})
			})
		})
	})
	return msx.TrapContinue
}

func (s *Service) nativeDiskFieldBuffer(address uint16, length int) bool {
	for fcb, file := range s.nativeDiskFiles {
		buffer := fcb + basicNativeFileBuffer
		if file.mode == basicFileRandom && address >= buffer && int(address)+length <= int(buffer)+int(file.recordSize) {
			return true
		}
	}
	return false
}
