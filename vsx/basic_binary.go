package vsx

import (
	"encoding/binary"
	"io"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/vsx/bload"
)

const (
	nativeBasicSaveOption = 0x6eb1
	nativeBasicSaveDisk   = 0x6ec3
	nativeBasicLoadOption = 0x6ed9
	nativeBasicLoadDisk   = 0x6ef1
	nativeBasicRunBinary  = 0x6efe // push the ROM continuation, then jump through SAVENT
	nativeBasicDiskFetch  = 0x2a3
	basicBinaryOption     = 0xfcbe // RUNBNF
	basicBinaryEntry      = 0xfcbf // SAVENT
	screenSaveDriveBit    = 0x40
)

// BASIC's machine-image commands parse arguments before distinguishing tape
// from disk. The supported ROMs take the same error branch for disk in the
// absence of Disk ROM. Bind that physical branch and keep the tape path native.
func (s *Service) bindNativeBinaryTransfers() {
	m := s.machine
	mapping := m.Memory.Mapping()
	m.Memory.SelectSlot(0, 0x4000)
	defer m.Memory.RestoreSlotSelection(mapping)
	for _, entry := range []struct {
		address   uint16
		signature string
	}{
		{nativeBasicSaveOption, "\xcd\x0b\x6f"},
		{nativeBasicSaveDisk, "\xc3\x6b\x6e"},
		{nativeBasicLoadOption, "\x20\x08"},
		{nativeBasicLoadDisk, "\xc3\x6b\x6e"},
	} {
		offset := entry.address - 0x4000
		instruction := make([]byte, len(entry.signature))
		m.Memory.ReadBlock(entry.address, instruction)
		code, present := m.Memory.ROMTrap(msx.ROMBASIC, offset)
		if present && code == 0 && m.Memory.IsMainROM(entry.address) && string(instruction) == entry.signature &&
			m.Memory.ArmROMTrap(msx.ROMBASIC, offset, nativeBasicDiskFetch) {
			s.nativeDisk.binaryEntries = append(s.nativeDisk.binaryEntries, entry.address)
		}
	}
	m.Traps.RegisterFetch(nativeBasicDiskFetch, func(_ *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
		if s.dos.basic != nil {
			return m.ContinueROMInstruction(msx.ROMBASIC, nativeBasicDiskFetch)
		}
		switch call.Address {
		case nativeBasicSaveOption:
			return s.nativeDiskSaveOption()
		case nativeBasicLoadOption:
			return s.nativeDiskLoadOption()
		default:
			m.CPU.Cycles += 10 // the replaced JP
			return s.nativeDiskTransfer(call.Address == nativeBasicSaveDisk)
		}
	})
}

func (s *Service) nativeDiskSaveOption() msx.TrapDisposition {
	m, c := s.machine, &s.machine.CPU
	// Deck and cartridge devices retain the original numeric entry parser.
	drive := byte(s.nativeDiskStack(1) >> 8)
	if c.A != 'S' || drive != 0 && !s.files.Available(int(drive)-1) {
		c.Cycles += 17
		c.SP -= 2
		writeWord(m, c.SP, nativeBasicSaveOption+3)
		c.PC = 0x6f0b // ADRGET
		return msx.TrapContinue
	}
	// D is saved below the start address. Keep the screen option with the
	// parsed drive through the ROM's existing argument and return frame.
	m.Write(c.SP+3, drive|screenSaveDriveBit)
	return s.callBASIC(0x4666, func() { // CHRGTR
		if c.A != 0 && c.A != ':' {
			s.nativeDiskError(2)
			return
		}
		c.PC = 0x6eb9 // the native BSAVE parameter frame is complete
	})
}

func (s *Service) nativeDiskLoadOption() msx.TrapDisposition {
	c := &s.machine.CPU
	drive := byte(s.nativeDiskStack(0) >> 8)
	// BASIC has already compared A to 'R'. Treat S on a VSX drive like
	// the R branch, which stores the option and parses the optional offset.
	if c.F&z80.FlagZ != 0 || c.A == 'S' && (drive == 0 || s.files.Available(int(drive)-1)) {
		c.Cycles += 7
		c.PC = nativeBasicLoadOption + 2
	} else {
		c.Cycles += 12
		c.PC = 0x6ee3
	}
	return msx.TrapContinue
}

func (s *Service) nativeDiskTransfer(save bool) msx.TrapDisposition {
	m := s.machine
	drive := m.CPU.D
	screen := m.Read(basicBinaryOption) == 'S'
	if save {
		screen = drive&screenSaveDriveBit != 0
		drive &^= screenSaveDriveBit
	}
	index := int(drive) - 1
	if index < 0 {
		index = int(s.basicDrive())
	}
	if !s.files.Available(index) {
		return s.nativeDiskError(61)
	}
	name, err := s.nativeDiskPath(index)
	if err != nil {
		return s.nativeDiskError(56)
	}
	first := s.nativeDiskStack(0) // start for BSAVE, relocation for BLOAD
	cursor := s.nativeDiskStack(1)
	if save {
		end := word(m.Read(0xf87d), m.Read(0xf87e)) // ENDADR
		if end < first {
			return s.nativeDiskError(5)
		}
		entry := word(m.Read(basicBinaryEntry), m.Read(basicBinaryEntry+1))
		data := make([]byte, 7+int(end-first)+1)
		data[0] = 0xfe
		binary.LittleEndian.PutUint16(data[1:], first)
		binary.LittleEndian.PutUint16(data[3:], end)
		binary.LittleEndian.PutUint16(data[5:], entry)
		write := func() {
			var err error
			m.AwaitHostIO(func() { err = s.writeNativeBinary(index, name, data) }, func() msx.TrapDisposition {
				if err != nil {
					return s.nativeDiskError(basicDiskError(err))
				}
				return s.finishNativeBinary(cursor, false)
			})
		}
		if screen {
			s.transferNativeDiskVRAM(first, data[7:], false, write)
		} else {
			m.Memory.ReadBlock(first, data[7:])
			write()
		}
		return msx.TrapContinue
	}
	file, err := s.files.Open(s.ctx, index, name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	if err != nil {
		return s.nativeDiskError(basicDiskError(err))
	}
	image, err := bload.Read(s.ctx, io.NewSectionReader(file, 0, 7+65536))
	closeErr := file.Close()
	if err != nil {
		return s.nativeDiskError(54)
	}
	if closeErr != nil {
		return s.nativeDiskError(basicDiskError(closeErr))
	}
	image = image.Relocated(first)
	if screen {
		s.transferNativeDiskVRAM(image.Start, image.Data, true, func() { s.finishNativeBinary(cursor, false) })
		return msx.TrapContinue
	}
	// The hooks in the BASIC workspace remain available after the load.
	for _, hook := range s.nativeDisk.hooks {
		if bank, ram := m.Memory.MappedRAM(hook.address); ram && bank == s.nativeDisk.bank {
			for i := range uint16(len(emptyBASICHook)) {
				if int(hook.address+i-image.Start) < len(image.Data) {
					return s.nativeDiskError(7)
				}
			}
		}
	}
	writeWord(m, basicBinaryEntry, image.Entry)
	m.Memory.WriteBlock(image.Start, image.Data)
	return s.finishNativeBinary(cursor, m.Read(basicBinaryOption) == 'R')
}

func (s *Service) writeNativeBinary(drive int, name string, data []byte) error {
	output, err := s.files.BeginSave(s.ctx, drive, name)
	if err != nil {
		return err
	}
	return output.WriteFile(s.ctx, data, diskfs.AttrUpdate{})
}

func (s *Service) finishNativeBinary(cursor uint16, run bool) msx.TrapDisposition {
	m := s.machine
	setBasicFilePair(&m.CPU.H, &m.CPU.L, cursor)
	m.Write(basicBinaryOption, 0)
	if run {
		// Native BASIC consumes the saved parser cursor after the code returns.
		m.CPU.SP += 2
		m.CPU.PC = nativeBasicRunBinary
		return msx.TrapContinue
	}
	return s.nativeDiskReturn(2)
}

// Use BASIC file zero's buffer as scratch across bounded calls to the BIOS.
// LDIRMV and LDIRVM own VRAM addressing, including ACPAGE and V9938 wiring.
func (s *Service) transferNativeDiskVRAM(address uint16, data []byte, write bool, done func()) {
	if len(data) == 0 {
		done()
		return
	}
	m := s.machine
	buffer := word(m.Read(0xf862), m.Read(0xf863)) + 9 // NULBUF file data
	length := min(len(data), 256)
	if bank, ok := m.Memory.MappedRAM(buffer); !ok || bank != s.nativeDisk.bank || int(buffer)+length > 0x10000 {
		s.nativeDiskError(7)
		return
	}
	var prior [256]byte
	m.Memory.ReadBlock(buffer, prior[:length])
	source, destination, entry := address, buffer, uint16(0x0059) // LDIRMV
	if write {
		m.Memory.WriteBlock(buffer, data[:length])
		source, destination, entry = buffer, address, 0x005c // LDIRVM
	}
	c := &m.CPU
	setBasicFilePair(&c.H, &c.L, source)
	setBasicFilePair(&c.D, &c.E, destination)
	setBasicFilePair(&c.B, &c.C, uint16(length))
	restore := func() {
		for i, value := range prior[:length] {
			s.nativeDisk.bank.Write(m.Memory, buffer+uint16(i), value)
		}
	}
	s.callBASICScoped(entry, func() {
		if !write {
			m.Memory.ReadBlock(buffer, data[:length])
		}
		restore()
		s.transferNativeDiskVRAM(address+uint16(length), data[length:], write, done)
	}, restore)
}

func (s *Service) callBASIC(address uint16, done func()) msx.TrapDisposition {
	return s.callBASICScoped(address, done, nil)
}

func (s *Service) callBASICScoped(address uint16, done, restore func()) msx.TrapDisposition {
	m := s.machine
	r := &statement{service: s, cpu: m.CPU, slots: m.Memory.Mapping(), ppi: *m.PPI, restoreScratch: restore}
	if s.statement != nil {
		if restore != nil {
			restore()
		}
		return s.nativeDiskError(7)
	}
	s.statement = r
	if !r.borrowReturn() {
		r.release()
		return s.nativeDiskError(7)
	}
	r.enter(address, m.CPU.HL(), func() {
		// A VRAM read returns through the scratch buffer.
		r.restoreScratch = nil
		r.release()
		done()
	})
	return msx.TrapContinue
}

func setBasicFilePair(hi, lo *byte, value uint16) {
	*hi, *lo = byte(value>>8), byte(value)
}
