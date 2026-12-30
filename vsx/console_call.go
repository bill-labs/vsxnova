package vsx

import (
	"bytes"
	"strings"

	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx/basicnum"
)

const consoleCallFetch = 0x18a
const procName = 0xfd89
const basicAccumulator = 0xf7f6

type callEntry struct {
	slot    byte
	address uint16
}

type callHook struct {
	page    msx.ROMPage
	address uint16
	entry   uint16
}

type consoleStatement struct {
	parsedCall
	entries        []callEntry
	hooks          []callHook
	nextRAM        uint16
	biosDepth      int
	ram, savedName []byte
	accumulator    [16]byte
	valueType      byte
	mapping        msx.MemoryMapping
	ppi            msx.PPI
	bank           msx.RAMBank
	done           func([]string, error) msx.TrapDisposition
}

func basicLetter(ch byte) bool        { return ch >= 'A' && ch <= 'Z' }
func basicNameCharacter(ch byte) bool { return basicLetter(ch) || ch >= '0' && ch <= '9' }

func (d *consoleIO) Call(text string, done func([]string, error) msx.TrapDisposition) msx.TrapDisposition {
	call, err := d.lexCall(text)
	if err != nil {
		return done(nil, err)
	}
	m := d.machine
	bank, ram := m.Memory.MappedRAM(callBuffer)
	if !ram || d.statement != nil {
		return done(nil, localize.Errorf("BASIC input buffer is unavailable"))
	}
	s := &consoleStatement{parsedCall: call, nextRAM: callBuffer + uint16(len(call.text)),
		biosDepth: len(d.biosCalls), ram: make([]byte, callBufferSize), savedName: make([]byte, 16),
		mapping: m.Memory.Mapping(), ppi: *m.PPI, bank: bank, done: done}
	for primary := byte(1); primary < 4; primary++ {
		count := byte(1)
		if m.Memory.ExpandedSlot(primary) {
			count = 4
		}
		for sub := byte(0); sub < count; sub++ {
			slot := primary
			if count == 4 {
				slot |= 0x80 | sub<<2
			}
			if slot == standaloneSlot && !m.Memory.HasNextor() && !m.Memory.HasDOS1() {
				continue
			}
			for page := 1; page <= 2; page++ {
				header, ok := m.Memory.ROMHeader(slot, page)
				if !ok || string(header[:2]) != "AB" && string(header[:2]) != "CD" {
					continue
				}
				addr := word(header[4], header[5])
				if addr >= 0x4000 && addr < 0xc000 {
					s.entries = append(s.entries, callEntry{slot, addr})
				}
			}
		}
	}
	m.Memory.ReadBlock(callBuffer, s.ram)
	m.Memory.ReadBlock(procName, s.savedName)
	m.Memory.ReadBlock(basicAccumulator, s.accumulator[:])
	s.valueType = m.Read(basicValueType)
	m.Memory.WriteBlock(callBuffer, call.text)
	var name [16]byte
	copy(name[:], call.name)
	m.Memory.WriteBlock(procName, name[:])
	d.statement = s
	d.setGuestActive(true)
	m.SelectBIOSSlotInRAM(0, 0, bank)
	d.armCallHooks()
	return d.nextStatement()
}

func (d *consoleIO) nextStatement() msx.TrapDisposition {
	s, m := d.statement, d.machine
	if len(s.entries) == 0 {
		return d.endCall(localize.Errorf("statement %s not found", s.name))
	}
	entry := s.entries[0]
	s.entries = s.entries[1:]
	cursor := callBuffer + s.arguments
	setHL(m, cursor)
	m.CPU.A = m.Read(cursor)
	m.CPU.F = z80.FlagZ | z80.FlagPV
	if m.CPU.A == '(' {
		m.CPU.F = z80.FlagN | z80.Flag3 | z80.Flag5
	}
	return d.bios(entry.slot, entry.address, func() msx.TrapDisposition {
		if m.CPU.F&z80.FlagC != 0 {
			s.nextRAM = callBuffer + uint16(len(s.text))
			for i := range s.outputs {
				s.outputs[i].address, s.outputs[i].used = 0, false
			}
			m.Memory.WriteBlock(callBuffer, s.text)
			return d.nextStatement()
		}
		if cursor != callBuffer+uint16(len(s.text)-1) && m.CPU.HL() != callBuffer+uint16(len(s.text)-1) {
			return d.endCall(localize.Errorf("statement %s left unconsumed arguments", s.parsedCall.name))
		}
		return d.endCall(nil)
	})
}

func (d *consoleIO) releaseCall() {
	s := d.statement
	if s == nil {
		return
	}
	for _, hook := range s.hooks {
		d.machine.Memory.ClearROMTrap(hook.page, hook.address&(msx.PageSize-1))
	}
	d.machine.Traps.RegisterFetch(consoleCallFetch, nil)
	d.statement = nil
}

func (d *consoleIO) cancelCall() {
	if s := d.statement; s != nil {
		d.restoreCallWorkspace(s)
		d.releaseCall()
	}
}

func (d *consoleIO) restoreCallWorkspace(s *consoleStatement) {
	memory := d.machine.Memory
	for i, value := range s.ram {
		s.bank.Write(memory, callBuffer+uint16(i), value)
	}
	for i, value := range s.savedName {
		s.bank.Write(memory, procName+uint16(i), value)
	}
	for i, value := range s.accumulator {
		s.bank.Write(memory, basicAccumulator+uint16(i), value)
	}
	s.bank.Write(memory, basicValueType, s.valueType)
}

func (d *consoleIO) endCall(err error) msx.TrapDisposition {
	m, s := d.machine, d.statement
	var values []string
	if err == nil {
		for _, variable := range s.outputs {
			if variable.used {
				value, readErr := d.readOutput(variable)
				if readErr != nil {
					err = readErr
					break
				}
				values = append(values, variable.name[:len(variable.name)-1]+"="+value)
			}
		}
	}
	d.biosCalls.unwind(m, s.biosDepth)
	d.restoreCallWorkspace(s)
	m.RestoreBIOSSlotSelectionInRAM(s.mapping, s.ppi, s.bank)
	d.releaseCall()
	d.setGuestActive(false)
	return s.done(values, err)
}

func (d *consoleIO) readOutput(v callOutputVariable) (string, error) {
	m := d.machine
	var data [8]byte
	m.Memory.ReadBlock(v.address, data[:v.key.typ])
	if v.key.typ == 3 {
		length, at := int(data[0]), word(data[1], data[2])
		if length == 0 {
			return "", nil
		}
		if int(at)+length > 65536 {
			return "", localize.Errorf("invalid output string")
		}
		text := make([]byte, length)
		m.Memory.ReadBlock(at, text)
		return d.codec.DecodeBIOS(text)
	}
	value, err := basicnum.Decode(v.key.typ, data[:])
	if err != nil {
		return "", err
	}
	out, err := value.AppendSTR(nil)
	return strings.TrimSpace(string(out)), err
}

func (d *consoleIO) reserveCallRAM(size int) (uint16, error) {
	s := d.statement
	at := s.nextRAM
	if int(at)+size > int(callBuffer)+callBufferSize {
		return 0, localize.Errorf("CALL argument workspace is full")
	}
	s.nextRAM += uint16(size)
	return at, nil
}

func (d *consoleIO) readCallValue(at uint16) (basicnum.Value, []byte, uint16, error) {
	m, s := d.machine, d.statement
	end := callBuffer + uint16(len(s.text)-1)
	if at < callBuffer+s.arguments || at > end {
		return basicnum.Value{}, nil, at, localize.Errorf("invalid argument cursor")
	}
	at = d.skipCallSpaces(at)
	if m.Read(at) == '"' {
		start := at + 1
		at = start
		for at < end && m.Read(at) != '"' {
			at++
		}
		if at == end {
			return basicnum.Value{}, nil, at, localize.Errorf("unterminated string")
		}
		text := make([]byte, at-start)
		m.Memory.ReadBlock(start, text)
		return basicnum.Value{}, text, d.skipCallSpaces(at + 1), nil
	}
	negative := m.Read(at) == 0xf2
	if negative || m.Read(at) == 0xf1 {
		at = d.skipCallSpaces(at + 1)
	}
	token := m.Read(at)
	at++
	typ, size := byte(2), byte(0)
	var data [8]byte
	switch {
	case token >= 0x11 && token <= 0x1b:
		data[0] = token - 0x11
	case token == 0x0f:
		size = 1
	case token == 0x0b || token == 0x0c || token == 0x1c:
		size = 2
	case token == 0x1d:
		typ, size = 4, 4
	case token == 0x1f:
		typ, size = 8, 8
	case token == '&' && m.Read(at) == 'B':
		start := at - 1
		at++
		for at < end && (m.Read(at) == '0' || m.Read(at) == '1') {
			at++
		}
		data := make([]byte, at-start)
		m.Memory.ReadBlock(start, data)
		value, err := basicnum.ParseVAL(data)
		if negative && err == nil {
			value, err = value.Negate()
		}
		return value, nil, d.skipCallSpaces(at), err
	default:
		return basicnum.Value{}, nil, at, localize.Errorf("expected a BASIC literal")
	}
	if at+uint16(size) > end {
		return basicnum.Value{}, nil, at, localize.Errorf("truncated BASIC literal")
	}
	m.Memory.ReadBlock(at, data[:size])
	value, err := basicnum.Decode(typ, data[:])
	if negative && err == nil {
		value, err = value.Negate()
	}
	return value, nil, d.skipCallSpaces(at + uint16(size)), err
}

func (d *consoleIO) skipCallSpaces(at uint16) uint16 {
	end := callBuffer + uint16(len(d.statement.text)-1)
	for at < end {
		if value := d.machine.Read(at); value != ' ' && value != '\t' {
			break
		}
		at++
	}
	return at
}

func (d *consoleIO) callPath(at uint16) (uint16, byte, error) {
	_, text, next, err := d.readCallValue(at)
	if err != nil {
		return next, 0, err
	}
	if len(text) == 0 || len(text) > 63 || bytes.IndexByte(text, 0) >= 0 {
		return next, 0, localize.Errorf("invalid disk pathname")
	}
	drive := byte(0)
	if colon := bytes.IndexByte(text, ':'); colon >= 0 {
		letter := asciiUpper(text[0])
		if colon != 1 || letter < 'A' || letter > 'H' {
			return next, 0, localize.Errorf("invalid disk drive")
		}
		drive = letter - 'A' + 1
	}
	m := d.machine
	addr := word(m.Read(0xf33b), m.Read(0xf33c))
	if addr < 0xc000 || int(addr)+len(text) >= 0xf380 {
		return next, 0, localize.Errorf("invalid Disk BASIC pathname buffer")
	}
	m.Memory.WriteBlock(addr, append(text, 0))
	return next, drive, nil
}
