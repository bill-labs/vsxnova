package vsx

import msx "go.one-one.info/vsxnova/core"

const (
	dosBIOSTable     = 0xe200
	dosBIOSSize      = 17 * 3
	dosWarmBootEntry = dosBIOSTable + 3

	constVector  = 2
	coninVector  = 3
	conoutVector = 4

	dosBIOSConsoleStatus = 0xe234
	dosBIOSConsoleInput  = 0xe236
	dosBIOSConsoleOutput = 0xe238
	dosBIOSList          = 0xe23a
	dosBIOSPunch         = 0xe23c
	dosBIOSReader        = 0xe23e
	dosBIOSListStatus    = 0xe240
	dosBIOSNoDisk        = 0xe242
	dos2BIOSSetROM       = 0xe244
	dos2BIOSSetRAM       = 0xe246
)

var dosBIOSVectors = [...]uint16{
	dosWarmBoot, dosWarmBoot,
	dosBIOSConsoleStatus, dosBIOSConsoleInput, dosBIOSConsoleOutput,
	dosBIOSList, dosBIOSPunch, dosBIOSReader,
	dosBIOSNoDisk, dosBIOSNoDisk, dosBIOSNoDisk, dosBIOSNoDisk,
	dosBIOSNoDisk, dosBIOSNoDisk, dosBIOSNoDisk, dosBIOSListStatus, dosBIOSNoDisk,
}

func (d *dosSession) publishDOSBIOS(keepConsole bool) {
	for i, entry := range dosBIOSVectors {
		if keepConsole && i >= constVector && i <= conoutVector {
			continue
		}
		netshellJump(d.service.machine, d.residentAddress(dosBIOSTable)+uint16(i*3), d.residentAddress(entry))
	}
}

// A CP/M transient can redirect the CCP's next command through the BIOS
// jump table. Limit the redirection to the prompt and its line editor.
func (d *dosSession) ReadCommand(options CommandInput, done func([]byte) msx.TrapDisposition) msx.TrapDisposition {
	// With the submission exhausted, the CCP's buffered read would let
	// the resident restore JP 0. Interactive input uses the shell editor.
	if d.cpmResident.warmBoot != 0 {
		d.cpmResident.warmBoot = 0
		netshellJump(d.machine, 0, d.residentAddress(dosWarmBootEntry))
	}
	if !d.cpmMode || d.cpm != nil || !d.hasConsoleHooks() {
		return d.consoleIO.ReadCommand(options, done)
	}
	console := consoleIO{machine: d.machine, codec: d.codec, bios: d.commandBIOS}
	// CP/M checks for pending input before printing the prompt. A handler
	// may restore the vectors on the first output unless CONIN ran first.
	return d.callConsoleVector(constVector, func() msx.TrapDisposition {
		if d.machine.CPU.A == 0 {
			return console.ReadCommand(options, done)
		}
		return d.callConsoleVector(coninVector, func() msx.TrapDisposition {
			first := d.machine.CPU.A
			input := console.newCommandInput(options, done)
			return console.Output(options.Prompt, func() msx.TrapDisposition {
				return input.accept(first)
			})
		})
	})
}

func (d *dosSession) hasConsoleHooks() bool {
	return d.consoleHook(constVector) || d.consoleHook(coninVector) || d.consoleHook(conoutVector)
}

func (d *dosSession) consoleHook(vector int) bool {
	address := d.residentAddress(dosBIOSTable + uint16(vector*3))
	return d.machine.Read(address) == 0xc3 && d.machine.ReadWord(address+1) != d.residentAddress(dosBIOSVectors[vector])
}

func (d *dosSession) commandBIOS(slot byte, address uint16, next func() msx.TrapDisposition) msx.TrapDisposition {
	// Recheck each vector because a handler can restore the table mid-line.
	switch address {
	case 0x009f: // CHGET
		read := func() msx.TrapDisposition {
			if d.consoleHook(coninVector) {
				return d.callConsoleVector(coninVector, next)
			}
			return d.bios(slot, address, next)
		}
		if d.consoleHook(constVector) {
			// CONIN is a blocking read even when CONST reports no pending input.
			return d.callConsoleVector(constVector, read)
		}
		return read()
	case 0x00a2: // CHPUT
		if d.consoleHook(conoutVector) {
			d.machine.CPU.C = d.machine.CPU.A
			return d.callConsoleVector(conoutVector, next)
		}
	}
	return d.bios(slot, address, next)
}

func (d *dosSession) callConsoleVector(vector int, next func() msx.TrapDisposition) msx.TrapDisposition {
	// The transient still owns the TPA, including the bytes below the shell SP.
	_, top := d.biosStackBounds()
	address := d.residentAddress(dosBIOSTable + uint16(vector*3))
	return d.biosCalls.enter(d.machine, d.ram(3), top, d.residentAddress(dosBIOSReturn), d.workspaceSlot(), address, next)
}

// The DOS BIOS vectors expose physical character I/O, independently of
// the standard stream handles used by BDOS.
func (d *dosSession) dosBIOSCall(address uint16) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	ret := func() msx.TrapDisposition { return msx.TrapReturn }
	switch address {
	case dosBIOSConsoleStatus:
		c.A = 0
		if !m.BIOSKeyboardEmpty() {
			c.A = 255
		}
	case dosBIOSConsoleInput:
		return d.ReadKey(func(value byte) msx.TrapDisposition {
			c.A = value
			return msx.TrapReturn
		})
	case dosBIOSConsoleOutput:
		return d.Output([]byte{c.C}, ret)
	case dosBIOSList:
		value := c.C
		return d.bios(0, 0x00a8, func() msx.TrapDisposition { // LPTSTT
			if c.A == 0 {
				return msx.TrapReturn
			}
			c.A = value
			return d.bios(0, 0x00a5, ret) // LPTOUT
		})
	case dosBIOSPunch:
		// The default AUX device has no backing.
	case dosBIOSReader:
		c.A = 0x1a
	case dosBIOSListStatus:
		return d.bios(0, 0x00a8, ret) // LPTSTT
	case dosBIOSNoDisk:
		c.A, c.H, c.L = 1, 0, 0
	}
	return msx.TrapReturn
}
