package vsx

import (
	"strings"

	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx/basicnum"
	sn "go.one-one.info/sn-go"
)

const (
	callSYNCHR = 0x0008
	callCHRGTR = 0x4666
	callGETYPR = 0x0028
	callFRMEVL = 0x4c64
	callGETBYT = 0x521c
	callFRMQNT = 0x542f
	callPTRGET = 0x5ea4
	callFRESTR = 0x67d0
	callNAMSCN = 0x6a0e
	callDOCNVF = 0x517a
	callCLSALL = 0x6c1c
	callREADYR = 0x409b
	callGETIN2 = 0x520f
)

func setHL(m *msx.Machine, value uint16) { m.CPU.H, m.CPU.L = byte(value>>8), byte(value) }

func (d *consoleIO) armCallHooks() {
	m, s := d.machine, d.statement
	entries := map[uint16]uint16{
		callSYNCHR: callSYNCHR, callCHRGTR: 0x0010, callGETYPR: callGETYPR,
		callFRMEVL: callFRMEVL, callGETBYT: callGETBYT, callFRMQNT: callFRMQNT,
		callPTRGET: 0x5eac, callFRESTR: callFRESTR, callGETIN2: callGETIN2,
		callDOCNVF: callDOCNVF, callCLSALL: callCLSALL, callREADYR: callREADYR,
		0x4055: 0x4055, 0x4067: 0x4067, 0x406d: 0x406d, basicError: basicError, 0x475a: 0x475a,
	}
	if d.cbios != nil {
		entries = map[uint16]uint16{
			callSYNCHR: 0x1192, callCHRGTR: 0x1197, callGETYPR: 0x11a5,
			callFRMEVL: 0x4c67, callGETBYT: 0x521f, callFRMQNT: 0x5432,
			callPTRGET: 0x5eac, callFRESTR: 0x67d3, callNAMSCN: callNAMSCN,
			callDOCNVF: callDOCNVF, callCLSALL: callCLSALL, callREADYR: callREADYR,
			callGETIN2: callGETIN2, 0x4055: 0x4055, 0x4067: 0x4067,
			0x406d: 0x406d, basicError: basicError, 0x475a: 0x475a,
		}
		for public, marker := range d.cbios.BASIC {
			if _, supported := entries[public]; supported {
				entries[public] = marker
			}
		}
	}
	for entry, address := range entries {
		page := msx.ROMBIOS
		if address >= 0x4000 {
			page = msx.ROMBASIC
		}
		offset := address & (msx.PageSize - 1)
		if code, present := m.Memory.ROMTrap(page, offset); present && code == 0 &&
			m.Memory.ArmROMTrap(page, offset, consoleCallFetch) {
			s.hooks = append(s.hooks, callHook{page, address, entry})
		}
	}
	m.Traps.RegisterFetch(consoleCallFetch, func(_ *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
		entry, ok := entriesByAddress(s.hooks, call.Address)
		if !ok {
			return msx.TrapUnhandled
		}
		return d.callABI(entry)
	})
}

func entriesByAddress(hooks []callHook, address uint16) (uint16, bool) {
	for _, hook := range hooks {
		if hook.address == address {
			return hook.entry, true
		}
	}
	return 0, false
}

func (d *consoleIO) callABI(entry uint16) msx.TrapDisposition {
	m := d.machine
	switch entry {
	case callSYNCHR:
		inline := word(m.Read(m.CPU.SP), m.Read(m.CPU.SP+1))
		if m.Read(m.CPU.HL()) != m.Read(inline) {
			return d.endCall(localize.Errorf("invalid argument separator"))
		}
		writeWord(m, m.CPU.SP, inline+1)
		return d.callNextByte()
	case callCHRGTR:
		return d.callNextByte()
	case callGETYPR:
		typ := m.Read(basicValueType)
		m.CPU.A = typ - 3
		m.CPU.F = callFlags(m.CPU.A)
		if typ < 8 {
			m.CPU.F |= z80.FlagC
		}
		return msx.TrapReturn
	case callFRMEVL, callFRMQNT, callGETBYT, callGETIN2:
		return d.evalCall(entry)
	case callPTRGET:
		return d.callVariable()
	case callFRESTR:
		if m.Read(basicValueType) != 3 {
			return d.endCall(localize.Errorf("expected a string"))
		}
		setHL(m, word(m.Read(basicAccumulator+2), m.Read(basicAccumulator+3)))
		return msx.TrapReturn
	case callNAMSCN:
		next, drive, err := d.callPath(m.CPU.HL())
		if err != nil {
			return d.endCall(err)
		}
		setHL(m, next)
		m.CPU.D = drive
		return msx.TrapReturn
	case callDOCNVF:
		return d.convertCallNumber(m.CPU.A)
	case callCLSALL:
		return msx.TrapReturn // this console owns no BASIC file channels
	case callREADYR:
		return d.endCall(nil)
	default:
		code := map[uint16]byte{0x4055: 2, 0x4067: 6, 0x406d: 13, 0x475a: 5}[entry]
		if entry == basicError {
			code = m.CPU.E
		}
		return d.endCall(localize.Errorf("BASIC error %d", code))
	}
}

func callFlags(value byte) byte {
	flags := value & (z80.FlagS | z80.Flag3 | z80.Flag5)
	if value == 0 || value == ':' {
		flags |= z80.FlagZ
	}
	if sn.OnesCount8(value)&1 == 0 {
		flags |= z80.FlagPV
	}
	if value >= '0' && value <= '9' {
		flags |= z80.FlagC
	}
	return flags
}

func (d *consoleIO) callNextByte() msx.TrapDisposition {
	m := d.machine
	at := m.CPU.HL() + 1
	if at < callBuffer || at >= callBuffer+uint16(len(d.statement.text)) {
		return d.endCall(localize.Errorf("invalid BASIC scanner cursor"))
	}
	at = d.skipCallSpaces(at)
	m.CPU.A = m.Read(at)
	m.CPU.F = callFlags(m.CPU.A)
	setHL(m, at)
	return msx.TrapReturn
}

func (d *consoleIO) evalCall(entry uint16) msx.TrapDisposition {
	m := d.machine
	number, text, next, err := d.readCallValue(m.CPU.HL())
	if err != nil {
		return d.endCall(err)
	}
	setHL(m, next)
	if text != nil {
		if entry != callFRMEVL {
			return d.endCall(localize.Errorf("expected a numeric literal"))
		}
		desc, err := d.reserveCallRAM(3 + len(text))
		if err != nil {
			return d.endCall(err)
		}
		str := desc + 3
		m.Memory.WriteBlock(desc, []byte{byte(len(text)), byte(str), byte(str >> 8)})
		m.Memory.WriteBlock(str, text)
		m.Write(basicValueType, 3)
		writeWord(m, basicAccumulator+2, desc)
		return msx.TrapReturn
	}
	if entry == callFRMEVL {
		d.publishCallNumber(number)
		return msx.TrapReturn
	}
	minimum, maximum := int64(-32768), int64(65535)
	switch entry {
	case callGETBYT:
		minimum, maximum = 0, 255
	case callGETIN2:
		maximum = 32767
	}
	value, err := number.Truncate(minimum, maximum)
	if err != nil {
		return d.endCall(err)
	}
	d.publishCallNumber(basicnum.Integer(int16(value)))
	m.CPU.D, m.CPU.E = byte(value>>8), byte(value)
	switch entry {
	case callGETBYT:
		m.CPU.A = m.CPU.E
	case callGETIN2:
		m.CPU.A, m.CPU.F = m.CPU.D, callFlags(m.CPU.D)
	}
	return msx.TrapReturn
}

func (d *consoleIO) publishCallNumber(value basicnum.Value) {
	m := d.machine
	m.Write(basicValueType, value.Type)
	at := uint16(basicAccumulator)
	if value.Type == 2 {
		at += 2
	}
	m.Memory.WriteBlock(at, value.Data[:value.Type])
}

func (d *consoleIO) convertCallNumber(typ byte) msx.TrapDisposition {
	m := d.machine
	current := m.Read(basicValueType)
	at := uint16(basicAccumulator)
	if current == 2 {
		at += 2
	}
	var data [8]byte
	m.Memory.ReadBlock(at, data[:])
	value, err := basicnum.Decode(current, data[:])
	if err == nil {
		value, err = value.Convert(typ)
	}
	if err != nil {
		return d.endCall(err)
	}
	d.publishCallNumber(value)
	return msx.TrapReturn
}

func (d *consoleIO) callVariable() msx.TrapDisposition {
	m, s := d.machine, d.statement
	at := d.skipCallSpaces(m.CPU.HL())
	if at < callBuffer+s.arguments || at >= callBuffer+uint16(len(s.text)) {
		return d.endCall(localize.Errorf("invalid output variable cursor"))
	}
	var name []byte
	end := callBuffer + uint16(len(s.text)-1)
	for at < end && basicNameCharacter(asciiUpper(m.Read(at))) {
		name = append(name, asciiUpper(m.Read(at)))
		at++
	}
	name = append(name, m.Read(at))
	for i := range s.outputs {
		v := &s.outputs[i]
		if v.name != strings.ToUpper(string(name)) {
			continue
		}
		if !v.used {
			address, err := d.reserveCallRAM(int(v.key.typ))
			if err != nil {
				return d.endCall(err)
			}
			v.address, v.used = address, true
			m.Memory.WriteBlock(address, make([]byte, v.key.typ))
		}
		m.Write(basicValueType, v.key.typ)
		m.CPU.D, m.CPU.E = byte(v.address>>8), byte(v.address)
		at = d.skipCallSpaces(at + 1)
		setHL(m, at)
		m.CPU.A = m.Read(at)
		m.CPU.F = callFlags(m.CPU.A)
		return msx.TrapReturn
	}
	return d.endCall(localize.Errorf("unknown output variable %s", name))
}
