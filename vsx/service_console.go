package vsx

import (
	"bytes"

	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
)

const (
	serviceBootFetch  = 0x189
	basicDirectMode   = 0x4173 // NTSTOP entry in the C-BIOS BASIC socket
	serviceStatement  = 0x4010
	nextorCommandJump = 0x6cbb // Nextor 3.0.1 bank 0 transfers to the loaded DOS command processor.
)

type serviceConsoleEntry struct {
	page    msx.ROMPage
	address uint16
}

// ServiceConsoleROM exposes host commands to native BASIC via a cartridge STATEMENT entry.
func ServiceConsoleROM() []byte {
	rom := make([]byte, msx.PageSize)
	for i := range rom {
		rom[i] = 0xff
	}
	clear(rom[:16])
	copy(rom, []byte{'A', 'B', 0, 0, byte(serviceStatement & 0xff), serviceStatement >> 8})
	rom[serviceStatement&0x3fff] = 0xc9
	return rom
}

// ServiceConsole uses the BIOS console after boot or while native BASIC
// waits for CALL SHELL to return.
type ServiceConsole struct {
	consoleIO
	run             func(CommandConsole) msx.TrapDisposition
	bank            msx.RAMBank
	gate            uint16
	entries         []serviceConsoleEntry
	basic           *statement
	basicStatements Service
	saved           [2]byte
	release         func()
}

// AttachServiceConsole installs the prompt and optionally opens a host
// session each time the prompt takes control.
func AttachServiceConsole(m *msx.Machine, roms msx.ROMSet, codec *msxtext.Codec,
	run func(CommandConsole) msx.TrapDisposition, begin func() ConsoleSession, showTestCard func(int, func()) func()) (*ServiceConsole, error) {
	if m == nil || m.MasterTicks() != 0 || codec == nil || run == nil {
		return nil, localize.Errorf("service console requires a fresh machine, codec and prompt")
	}
	// The console ROM owns its STATEMENT entry without a Disk ROM fallback.
	c := &ServiceConsole{run: run, basicStatements: Service{machine: m, show: showTestCard, standaloneROM: true}}
	handler := c.startFromBASIC
	if roms.CBIOS != nil {
		c.entries = append(c.entries, serviceConsoleEntry{msx.ROMBIOS, roms.CBIOS.DOSBoot})
		if m.Memory.HasNextor() {
			c.entries = append(c.entries, serviceConsoleEntry{msx.ROMBASIC, basicDirectMode})
			if hasNextorCommandJump(roms.Nextor) {
				c.entries = append(c.entries, serviceConsoleEntry{msx.ROMNextor0, nextorCommandJump})
			}
		}
		handler = c.boot
	} else {
		c.entries = append(c.entries, serviceConsoleEntry{msx.ROMConsole, serviceStatement})
	}
	for _, entry := range c.entries {
		if code, present := m.Memory.ROMTrap(entry.page, entry.address&(msx.PageSize-1)); !present || code != 0 {
			return nil, localize.Errorf("service console entry %04X is unavailable", entry.address)
		}
	}
	c.consoleIO = consoleIO{machine: m, bios: c.bios, codec: codec, cbios: roms.CBIOS,
		startSession: begin}
	for _, entry := range c.entries {
		m.Memory.ArmROMTrap(entry.page, entry.address&(msx.PageSize-1), serviceBootFetch)
	}
	m.Traps.RegisterFetch(serviceBootFetch, handler)
	return c, nil
}

func hasNextorCommandJump(rom []byte) bool {
	const jump = nextorCommandJump - 0x4000
	// This tail sets the DOS console vectors' opcodes before entering 0100h.
	return len(rom) >= jump+3 && bytes.Equal(rom[jump-11:jump+3], []byte{
		0x3e, 0xc3, 0x32, 0x68, 0xf3, 0x32, 0x6b, 0xf3, 0x32, 0x6e, 0xf3, 0xc3, 0x00, 0x01,
	})
}

func (c *ServiceConsole) boot(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	if call.Address == nextorCommandJump {
		// DOS now owns the workspace. Discard the pending continuation while
		// leaving the RAM and slot configuration prepared by the kernel intact.
		c.releaseCall()
		c.releaseGate()
		return m.ContinueROMInstruction(msx.ROMNextor0, serviceBootFetch)
	}
	return c.start(m)
}

func (c *ServiceConsole) startFromBASIC(m *msx.Machine, _ msx.TrapCall) msx.TrapDisposition {
	op := basicStatementName(m)
	if c.basicStatements.statement != nil || c.basic == nil && c.consoleIO.statement == nil && op == "TESTCARD" {
		return c.basicStatements.handleStatement()
	}
	if c.basic != nil || op != "SHELL" {
		m.CPU.F |= z80.FlagC
		return msx.TrapReturn
	}
	start := m.CPU.HL()
	r := &statement{
		service: &Service{machine: m}, end: statementEnd(m, start),
		cpu: m.CPU, slots: m.Memory.Mapping(), ppi: *m.PPI,
	}
	cursor := r.skipSpaces(start)
	if cursor != r.end && !(m.Read(cursor) == '(' && r.tail(cursor+1)) {
		r.fail(2)
		return msx.TrapContinue
	}
	c.basic = r
	if result := c.start(m); result != msx.TrapUnhandled {
		return result
	}
	c.basic = nil
	r.fail(7)
	return msx.TrapContinue
}

func (c *ServiceConsole) CanReturnToBASIC() bool { return c.basic != nil }

func (c *ServiceConsole) ReturnToBASIC() msx.TrapDisposition {
	r := c.basic
	if r == nil {
		return msx.TrapUnhandled
	}
	c.basic = nil
	c.releaseGate()
	r.finish()
	return msx.TrapContinue
}

func (c *ServiceConsole) start(m *msx.Machine) msx.TrapDisposition {
	c.releaseCall()
	c.releaseGate()
	if m.CPU.SP < 0xc300 {
		return msx.TrapUnhandled
	}
	gate := m.CPU.SP - 2
	bank, ram := m.Memory.MappedRAM(gate)
	if !ram {
		return msx.TrapUnhandled
	}
	c.bank, c.gate = bank, gate
	release, err := m.Traps.BindROM(c.gate, func(m *msx.Machine, address uint16) bool {
		mapped, ram := m.Memory.MappedRAM(address)
		return ram && mapped == bank
	}, c.resume)
	if err != nil {
		return msx.TrapUnhandled
	}
	c.release = release
	m.Memory.ReadBlock(c.gate, c.saved[:])
	m.Memory.WriteBlock(c.gate, []byte{0xfd, 0x76})
	m.CPU.SP = gate // The service prompt uses its own stack below the original caller.
	c.openHostSession()
	return c.Output([]byte("\r\n"), func() msx.TrapDisposition { return c.run(c) })
}

func (c *ServiceConsole) bios(slot byte, address uint16, next func() msx.TrapDisposition) msx.TrapDisposition {
	if c.release == nil || len(c.biosCalls) != 0 {
		return msx.TrapUnhandled
	}
	return c.biosCalls.enter(c.machine, c.bank, c.gate, c.gate, slot, address, next)
}

func (c *ServiceConsole) resume(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	return c.biosCalls.resume(m, call)
}

func (c *ServiceConsole) releaseGate() {
	c.closeHostSession()
	c.biosCalls.discardFrom(0)
	if c.release == nil {
		return
	}
	c.release()
	c.release = nil
	m := c.machine.Memory
	if c.bank.Read(m, c.gate) == 0xfd && c.bank.Read(m, c.gate+1) == 0x76 {
		for i, value := range c.saved {
			c.bank.Write(m, c.gate+uint16(i), value)
		}
	}
}

func (c *ServiceConsole) Close() error {
	if statement := c.basicStatements.statement; statement != nil {
		statement.release()
	}
	c.cancelCall()
	c.releaseGate()
	m := c.machine
	for _, entry := range c.entries {
		m.Memory.ClearROMTrap(entry.page, entry.address&(msx.PageSize-1))
	}
	m.Traps.RegisterFetch(serviceBootFetch, nil)
	c.basic = nil
	return nil
}
