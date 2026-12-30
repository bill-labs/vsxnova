package vsx

import (
	"bytes"
	"errors"
	"io"

	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
)

const (
	basicCloseFile   = 0x6b24
	basicCloseOthers = 0x6c1c
	basicLoadEnd     = 0x739a
	basicLinkProgram = 0x4253
	basicStripLinks  = 0x54f7
	basicFileTable   = 0xf860 // FILTAB, table of FCB pointers starting with file #0
	basicFilePointer = 0xf864
	basicDirectInput = 0xf568 // Disk ROM BASENT command buffer
	basicStackTop    = 0xf674 // STKTOP
)

// BASENT enters NTSTOP with HL one byte before the direct command. The
// restored CALL SYSTEM frame can still have the Disk ROM mapped in page 1.
func (s *Service) runBasicProgram(name []byte) {
	m := s.machine
	m.SelectSlot(0, 0)
	m.SelectSlot(0, 0x4000)
	command := append([]byte("RUN\""), name...)
	m.Memory.WriteBlock(basicDirectInput, append(command, 0))
	m.CPU.SP = readWord(m, basicStackTop)
	setBasicFilePair(&m.CPU.H, &m.CPU.L, basicDirectInput-1)
	m.CPU.PC = basicDirectMode
}

func (s *Service) nativeDiskSaveProgram() msx.TrapDisposition {
	m := s.machine
	fcb := readWord(m, basicFilePointer)
	file := s.nativeDiskFiles[fcb]
	if file == nil {
		return msx.TrapReturn
	}
	text := m.CPU.HL()
	// BASIC converts the embedded references to the on-disk form.
	return s.callBASIC(basicStripLinks, func() {
		start, end := readWord(m, 0xf676), readWord(m, 0xf6c2) // TXTTAB, VARTAB
		if end < start || start < 0x8000 {
			s.failNativeSave(fcb, 7)
			return
		}
		data := make([]byte, 1+int(end-start))
		data[0] = 0xff
		m.Memory.ReadBlock(start, data[1:])
		var err error
		m.AwaitHostIO(func() {
			err = dosfs.WriteFull(file.handle, data, 0)
		}, func() msx.TrapDisposition {
			if err != nil {
				return s.failNativeSave(fcb, basicDiskError(err))
			}
			// Close file #0 through BASIC, which owns its FCB and file table.
			m.CPU.A = 0
			s.callBASIC(basicCloseFile, func() {
				setBasicFilePair(&m.CPU.H, &m.CPU.L, text)
				s.nativeDiskReturn(1)
			})
			return msx.TrapContinue
		})
	})
}

func (s *Service) nativeDiskLoadProgram() msx.TrapDisposition {
	m := s.machine
	file := s.nativeDiskFiles[readWord(m, basicFilePointer)]
	if file == nil {
		return msx.TrapReturn
	}
	if byte(s.nativeDiskStack(1))&z80.FlagZ != 0 {
		return s.nativeDiskError(54) // MERGE requires an ASCII program
	}
	start := readWord(m, 0xf676) // TXTTAB
	size := file.size - 1
	if start < 0x8000 || size > int64(m.CPU.SP)-int64(start)-199 {
		return s.nativeDiskError(7)
	}
	if size < 2 {
		return s.nativeDiskError(54)
	}
	data := make([]byte, int(size))
	return s.callBASIC(basicCloseOthers, func() {
		n, err := file.handle.ReadAt(data, 1)
		if err != nil && !errors.Is(err, io.EOF) {
			s.nativeDiskError(basicDiskError(err))
			return
		}
		end := tokenizedProgramEnd(data)
		if n != len(data) || end == 0 {
			s.nativeDiskError(54)
			return
		}
		m.Memory.WriteBlock(start, data[:end])
		writeWord(m, 0xf6c2, start+uint16(end)) // VARTAB
		s.callBASIC(basicLinkProgram, func() {
			m.CPU.SP += 4 // H.BINL return and the saved MERGE flag
			m.CPU.PC = basicLoadEnd
		})
	})
}

// BASIC's LINKER scans the token bytes rather than trusting saved pointers.
// Check the extent before giving it the program, including numeric operands
// that can contain zero bytes. DOS files may pad the final program record.
func tokenizedProgramEnd(data []byte) int {
	at := 0
	for at+2 <= len(data) {
		if data[at] == 0 && data[at+1] == 0 {
			end := at + 2
			if len(bytes.Trim(data[end:], "\x00\x1a")) == 0 {
				return end
			}
			return 0
		}
		at += 4 // link and line number
		quoted, comment := false, false
		for at < len(data) {
			token := data[at]
			at++
			if token == 0 {
				break
			}
			switch {
			case comment:
			case token == '"':
				quoted = !quoted
			case !quoted && token == 0x8f: // REM
				comment = true
			case !quoted:
				at += basicTokenBytes(token)
			}
		}
	}
	return 0
}

func readWord(m *msx.Machine, address uint16) uint16 {
	return word(m.Read(address), m.Read(address+1))
}
