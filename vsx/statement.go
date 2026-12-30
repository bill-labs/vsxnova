package vsx

import (
	"context"
	"strings"

	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
)

// BASICCommand runs a built-in and returns control to the interpreter via done.
type BASICCommand func(BASICCommandContext, string, func(error) msx.TrapDisposition) msx.TrapDisposition

// BASICCommandContext exposes the drives, console and environment of the interpreter.
type BASICCommandContext struct {
	OutputConsole
	Context           context.Context
	Files             *dosfs.Files
	Directories       dosfs.Directories
	Drive             byte
	Clock             *msx.RTC
	LookupEnvironment func(string) (string, error)
}

const (
	statementName  = 0xfd89 // PROCNM
	basicError     = 0x406f
	basicEvaluate  = 0x4c64 // FRMEVL
	basicNumber    = 0x542f // FRMQNT
	basicString    = 0x67d0 // FRESTR
	basicValueType = 0xf663
	basicErrorHook = 0xffb1
	basicReturn    = 0x4015 // RET after the native BASIC OUT statement
	basicCallFetch = 0x2a4
)

// statement runs native BASIC routines on the caller's stack. The interpreter
// retains ownership of its heap and variables.
type statement struct {
	service            *Service
	cpu                z80.CPU
	slots              msx.MemoryMapping
	ppi                msx.PPI
	bank               msx.RAMBank
	returnSP, returnPC uint16
	freeROM            func()
	resume             func()
	program            *programWait
	restoreScratch     func()
	operation          dosfs.Operation
	rebind             bool
	end                uint16
	args               []string
}

var fileStatements = map[string]dosfs.Operation{
	"CHDIR": dosfs.ChangeDirectory, "MKDIR": dosfs.MakeDirectory,
	"RMDIR": dosfs.RemoveDirectory, "RENAME": dosfs.RenameFile, "ERASE": dosfs.EraseFile,
}

func basicStatementName(m *msx.Machine) string {
	var name [16]byte
	m.Memory.ReadBlock(statementName, name[:])
	op, _, _ := strings.Cut(string(name[:]), "\x00")
	return op
}

func (s *Service) handleStatement() msx.TrapDisposition {
	m := s.machine
	if r := s.statement; r != nil && r.program != nil {
		if result, returning := r.program.resume(m, m.CPU.PC); returning {
			return result
		}
		// An interrupt handler can make its own inter-slot call.
		if !s.standaloneROM {
			return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
		}
		m.CPU.F |= z80.FlagC
		return msx.TrapReturn
	}
	op := basicStatementName(m)
	operation, fileCommand := fileStatements[op]
	if op == "RCHDIR" {
		operation, fileCommand = dosfs.ChangeDirectory, true
	}
	switch {
	case fileCommand:
	case op == "TESTCARD":
		if s.show == nil || s.dos != nil && s.dos.consoleIO.statement != nil {
			m.CPU.F |= z80.FlagC
			return msx.TrapReturn
		}
	case op == "CPM" && s.cpmImage != nil:
	case op == "SYSTEM":
	case op == "SHELL" && s.dos != nil:
	case (op == "FILES" || op == "VSX") && s.basicCommand != nil:
	default:
		if s.standaloneROM {
			m.CPU.F |= z80.FlagC
			return msx.TrapReturn
		}
		return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
	}
	if s.statement != nil {
		return msx.TrapUnhandled
	}
	start := m.CPU.HL()
	r := &statement{
		service: s, operation: operation, end: statementEnd(m, start),
		cpu: m.CPU, slots: m.Memory.Mapping(), ppi: *m.PPI, rebind: op == "RCHDIR",
	}
	s.statement = r
	cursor := r.skipSpaces(start)
	if op == "SYSTEM" {
		if cursor != r.end {
			r.fail(2)
			return msx.TrapContinue
		}
		if s.dos != nil && s.dos.active && s.dos.dos2Mode && s.dos.dos2 != nil {
			// DOS2 resident installers can run CALL SYSTEM through BASIC after
			// lowering HIMSAV. Keep their workspace, EXTBIO hooks and DOS2 shell.
			r.release()
			return s.dos.warmBoot(0)
		}
		if !s.standaloneROM {
			drive := s.basicDrive()
			directory, _ := s.engine.Directory(int(drive))
			boot, err := s.loadDOS1Boot(drive, directory)
			if err != nil {
				r.fail(69) // Disk I/O error
				return msx.TrapContinue
			}
			if boot.image != nil || s.dos == nil {
				s.dos1 = boot
				r.release()
				return m.ContinueROMInstruction(msx.ROMDisk, diskFetch)
			}
		}
		if s.standaloneROM {
			r.startShell(s.dos.defaultCompatibility())
		} else {
			r.startShell(compatDOS1)
		}
		return msx.TrapContinue
	}
	if op == "CPM" {
		if cursor != r.end {
			r.fail(2)
		} else if !s.enterNetshell() {
			r.fail(5)
		} else {
			r.release()
		}
		return msx.TrapContinue
	}
	if op == "TESTCARD" && cursor == r.end {
		r.testCard(-1)
		return msx.TrapContinue
	}
	if op == "SHELL" && (cursor == r.end || m.Read(cursor) == '(' && r.tail(cursor+1)) {
		r.startShell(s.dos.defaultCompatibility())
		return msx.TrapContinue
	}
	if r.rebind && m.Read(cursor) == '(' && r.tail(cursor+1) {
		r.changeDirectory(".")
		return msx.TrapContinue
	}
	if op == "FILES" {
		switch {
		case cursor != r.end && !(m.Read(cursor) == '(' && r.tail(cursor+1)):
			r.fail(2)
		case !r.borrowReturn():
			r.fail(7)
		default:
			return r.runBuiltin("DIR /W")
		}
		return msx.TrapContinue
	}
	if cursor >= r.end || m.Read(cursor) != '(' {
		r.fail(2)
		return msx.TrapContinue
	}
	if !r.borrowReturn() {
		r.fail(7)
		return msx.TrapContinue
	}
	switch op {
	case "TESTCARD":
		r.enter(basicNumber, cursor+1, func() {
			if r.tail(m.CPU.HL()) {
				r.testCard(int(m.CPU.DE()))
			} else {
				r.fail(2)
			}
		})
	case "SHELL":
		r.enter(basicEvaluate, cursor+1, r.selectShellMode)
	case "VSX":
		r.evaluateText(cursor+1, func(line string, end uint16) {
			if !r.tail(end) {
				r.fail(2)
				return
			}
			r.runBuiltin(line)
		})
	default:
		r.readArgument(cursor + 1)
	}
	return msx.TrapContinue
}

func (r *statement) runBuiltin(line string) msx.TrapDisposition {
	s := r.service
	console := &consoleIO{machine: s.machine, codec: s.codec, bios: func(_ byte, address uint16, next func() msx.TrapDisposition) msx.TrapDisposition {
		r.enter(address, r.end, func() { next() })
		return msx.TrapContinue
	}}
	basic := BASICCommandContext{
		Context: s.ctx, Files: s.files, Directories: s.engine, Drive: s.basicDrive(),
		OutputConsole: console, Clock: console.Clock(),
	}
	if s.dos != nil {
		basic.LookupEnvironment = s.dos.lookupEnvironment
	}
	return s.basicCommand(basic, line, func(err error) msx.TrapDisposition {
		if err == nil {
			r.finish()
		} else if data, encodeErr := s.codec.EncodeUTF8(console.errorText(err) + "\r\n"); encodeErr == nil {
			r.printBASIC(data, func() { r.fail(5) })
		} else {
			r.fail(5)
		}
		return msx.TrapContinue
	})
}

func (r *statement) selectShellMode() {
	m := r.service.machine
	if !r.tail(m.CPU.HL()) {
		r.fail(2)
		return
	}
	number, err := readBASICNumber(m)
	if err != nil {
		r.fail(13)
		return
	}
	mode, err := number.ExactInteger(0, 2)
	if err != nil {
		r.fail(5)
		return
	}
	if mode == 2 && !hasDOS2Mapper(m.Memory) {
		r.fail(7) // Out of memory
		return
	}
	switch mode {
	case 0:
		r.startShell(r.service.dos.defaultCompatibility())
	case 1:
		r.startShell(compatDOS1)
	case 2:
		r.startShell(compatDOS2)
	}
}

func (r *statement) startShell(mode compatibilityMode) {
	s := r.service
	m := s.machine
	// Remove the expression evaluator's stack and error doorways before
	// copying BASIC's workspace into the shell's saved state.
	r.release()
	m.Memory.RestoreSlotSelection(r.slots)
	*m.PPI = r.ppi
	if !s.standaloneROM {
		if drive := m.Read(diskDefault); s.files.Available(int(drive)) {
			s.dos.drive = drive
		}
	}
	if !s.dos.start(r, mode) {
		r.fail(5)
	}
}

func (r *statement) borrowReturn() bool {
	m := r.service.machine
	if m.CPU.SP < 0xc004 {
		return false
	}
	r.returnSP = m.CPU.SP - 2
	bank, ram := m.Memory.MappedRAM(r.returnSP)
	if !ram {
		return false
	}
	r.bank = bank
	return r.borrowROMReturn()
}

func (r *statement) borrowROMReturn() bool {
	m := r.service.machine
	mapping := m.Memory.Mapping()
	m.Memory.SelectSlot(0, basicReturn)
	matches := m.Read(basicReturn) == 0xc9 &&
		m.Read(basicError) == 0xcd && readWord(m, basicError+1) == basicErrorHook
	m.Memory.RestoreSlotSelection(mapping)
	if !matches {
		return false
	}
	entries := [...]uint16{basicReturn - 0x4000, basicError - 0x4000}
	for _, offset := range entries {
		if code, present := m.Memory.ROMTrap(msx.ROMBASIC, offset); !present || code != 0 {
			return false
		}
	}
	for _, offset := range entries {
		m.Memory.ArmROMTrap(msx.ROMBASIC, offset, basicCallFetch)
	}
	m.Traps.RegisterFetch(basicCallFetch, r.handleROMReturn)
	r.returnPC = basicReturn
	r.freeROM = func() {
		for _, offset := range entries {
			m.Memory.ClearROMTrap(msx.ROMBASIC, offset)
		}
		m.Traps.RegisterFetch(basicCallFetch, nil)
	}
	return true
}

func (r *statement) handleROMReturn(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	bank, ram := m.Memory.MappedRAM(r.returnSP)
	if r.resume == nil || !ram || bank != r.bank {
		return m.ContinueROMInstruction(msx.ROMBASIC, basicCallFetch)
	}
	if call.Address == basicError {
		// Execute the interpreter's CALL before releasing the fetch hooks.
		// The original error hook then runs with the native stack frame.
		disposition := m.ContinueROMInstruction(msx.ROMBASIC, basicCallFetch)
		r.release()
		return disposition
	}
	if call.Address != r.returnPC || m.CPU.SP != r.returnSP {
		return m.ContinueROMInstruction(msx.ROMBASIC, basicCallFetch)
	}
	m.CPU.SP = r.cpu.SP
	next := r.resume
	r.resume = nil
	next()
	return msx.TrapContinue
}

func (r *statement) enter(address, cursor uint16, next func()) {
	m := r.service.machine
	r.resume = next
	m.SelectSlot(0, 0)
	m.SelectSlot(0, 0x4000)
	m.CPU.H, m.CPU.L = byte(cursor>>8), byte(cursor)
	m.CPU.SP = r.returnSP
	push(m, r.returnPC)
	m.CPU.PC = address
}

func (r *statement) release() {
	if r.freeROM != nil {
		r.freeROM()
		r.freeROM = nil
	}
	r.program.close()
	r.program = nil
	if r.restoreScratch != nil {
		r.restoreScratch()
		r.restoreScratch = nil
	}
	r.service.statement = nil
}

func (r *statement) finish() {
	m := r.service.machine
	program := r.program != nil
	r.release()
	// Restore the caller's context, keeping the time spent in native BASIC.
	elapsed, refresh := m.CPU.Cycles, m.CPU.R
	m.CPU = r.cpu
	m.CPU.Cycles, m.CPU.R = elapsed, refresh
	m.Memory.RestoreSlotSelection(r.slots)
	if program {
		m.PPI.Write(msx.PPIPortA, m.Memory.SlotRead())
	} else {
		*m.PPI = r.ppi
	}
	m.CPU.PC = word(m.Read(m.CPU.SP), m.Read(m.CPU.SP+1))
	m.CPU.SP += 2
	m.CPU.H, m.CPU.L = byte(r.end>>8), byte(r.end)
	m.CPU.F &^= z80.FlagC
}

func (r *statement) fail(code byte) {
	r.finish()
	m := r.service.machine
	m.SelectSlot(0, 0)
	m.SelectSlot(0, 0x4000)
	m.CPU.E, m.CPU.PC = code, basicError
}

func (r *statement) skipSpaces(cursor uint16) uint16 {
	for cursor < r.end && r.service.machine.Read(cursor) == ' ' {
		cursor++
	}
	return cursor
}

func (r *statement) tail(cursor uint16) bool {
	cursor = r.skipSpaces(cursor)
	return cursor < r.end && r.service.machine.Read(cursor) == ')' && r.skipSpaces(cursor+1) == r.end
}

func (r *statement) readArgument(cursor uint16) {
	r.evaluateText(cursor, r.argument)
}

func (r *statement) evaluateText(cursor uint16, next func(string, uint16)) {
	m := r.service.machine
	if cursor >= r.end {
		r.fail(2)
		return
	}
	r.enter(basicEvaluate, cursor, func() {
		end := m.CPU.HL()
		if m.Read(basicValueType) != 3 {
			r.fail(13)
			return
		}
		if end <= cursor || end > r.end {
			r.fail(2)
			return
		}
		r.enter(basicString, end, func() {
			n, address, err := readBasicString(m, m.CPU.HL())
			if err != nil {
				r.fail(5)
				return
			}
			var data [255]byte
			m.Memory.ReadBlock(address, data[:n])
			text, err := r.service.codec.DecodeBIOS(data[:n])
			if err != nil || strings.ContainsFunc(text, func(c rune) bool { return c < 32 || c == 127 }) {
				r.fail(5)
				return
			}
			next(text, end)
		})
	})
}

func (r *statement) argument(text string, end uint16) {
	r.args = append(r.args, text)
	end = r.skipSpaces(end)
	count := 1
	if r.operation == dosfs.RenameFile {
		count = 2
	}
	if len(r.args) < count && r.service.machine.Read(end) == ',' {
		r.readArgument(end + 1)
		return
	}
	if len(r.args) != count || !r.tail(end) {
		r.fail(2)
		return
	}
	request := dosfs.Request{Operation: r.operation, Path: r.args[0]}
	if r.operation == dosfs.ChangeDirectory {
		r.changeDirectory(request.Path)
		return
	}
	if len(r.args) == 2 {
		request.Target = r.args[1]
	}
	s := r.service
	current := int(s.basicDrive())
	if err := s.files.Execute(s.ctx, s.engine, current, request); err != nil {
		r.fail(5)
		return
	}
	r.finish()
}

func (r *statement) changeDirectory(name string) {
	s := r.service
	s.navigate(s.files, s.engine, s.basicDrive(), name, r.rebind, s.basicDOS2Available(), func(err error) msx.TrapDisposition {
		if err != nil {
			r.fail(basicDiskError(err))
		} else {
			r.finish()
		}
		return msx.TrapContinue
	})
}

func (r *statement) testCard(index int) {
	s := r.service
	m := s.machine
	// An argument may have been evaluated in BASIC ROM. Park at the
	// original STATEMENT entry, where the normal IRQ return lands again.
	m.Memory.RestoreSlotSelection(r.slots)
	m.PPI.Write(msx.PPIPortA, m.Memory.SlotRead())
	if _, ram := m.Memory.MappedRAM(r.cpu.SP); !ram {
		r.fail(7)
		return
	}
	r.program = startProgramWait(m, r.cpu.PC, func(dismiss func()) func() {
		return s.show(index, dismiss)
	}, func() msx.TrapDisposition {
		r.finish()
		return msx.TrapContinue
	})
	if r.program == nil {
		r.fail(5)
	}
}

func statementEnd(m *msx.Machine, start uint16) uint16 {
	end, quoted := int(start), false
	for end-int(start) < 1024 && end < 0xffff {
		b := m.Read(uint16(end))
		if b == '"' {
			quoted = !quoted
		}
		if !quoted {
			switch b {
			case 0, ':':
				return uint16(end)
			default:
				end += basicTokenBytes(b)
			}
		}
		end++
	}
	return uint16(min(end, 0xffff))
}

func basicTokenBytes(token byte) int {
	switch token {
	case 0x0b, 0x0c, 0x0d, 0x0e, 0x1c:
		return 2
	case 0x0f:
		return 1
	case 0x1d:
		return 4
	case 0x1f:
		return 8
	default:
		return 0
	}
}
