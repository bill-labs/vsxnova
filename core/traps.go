package msx

import (
	"go.one-one.info/emulation/z80"
	"go.one-one.info/vsxnova/internal/localize"
)

type TrapDisposition uint8

const (
	TrapUnhandled TrapDisposition = iota
	TrapContinue
	TrapReturn
)

type TrapCall struct {
	Kind               uint16
	Address            uint16
	Category, Function uint32
}

type TrapHandler func(*Machine, TrapCall) TrapDisposition

// ROMTrapMatch identifies the mapping in which a registered FD 76 is a trap.
// It must only observe machine state.
type ROMTrapMatch func(*Machine, uint16) bool

type romBinding struct {
	match   ROMTrapMatch
	handler TrapHandler
}

// ROMBindingGroup identifies one service's actual doorway leases. It grants no
// ownership of guest RAM and cannot adopt a replacement registered by another
// owner. All operations belong to the machine lane.
type ROMBindingGroup struct {
	dispatcher *TrapDispatcher
	leases     map[*romBinding]uint16
}

func (d *TrapDispatcher) NewROMBindingGroup() *ROMBindingGroup {
	return &ROMBindingGroup{dispatcher: d, leases: make(map[*romBinding]uint16)}
}

func (g *ROMBindingGroup) Bind(address uint16, match ROMTrapMatch, handler TrapHandler) (func(), error) {
	return g.dispatcher.bindROM(address, match, handler, g)
}

// Exclusive reports that every outstanding lease belongs to this group and
// that each doorway still has its original identity. Counting addresses alone
// would miss replacements and displaced, still outstanding leases.
func (g *ROMBindingGroup) Exclusive() bool {
	if g == nil || len(g.leases) != g.dispatcher.ownedBindings {
		return false
	}
	for binding, address := range g.leases {
		if g.dispatcher.rom[address] != binding {
			return false
		}
	}
	return true
}

// TrapDispatcher owns physical fetch hooks and instruction-stream services
// separately from the CPU. Only the two inherited xzx markers consume guest
// bytes; physical hooks leave the original instruction unexecuted.
type TrapDispatcher struct {
	categories map[uint32]TrapHandler
	rom        map[uint16]*romBinding
	fetch      map[uint16]TrapHandler

	disk TrapHandler

	ownedBindings int // actual outstanding BindROM capabilities, including replaced ones

}

func NewTrapDispatcher() *TrapDispatcher {
	return &TrapDispatcher{
		categories: make(map[uint32]TrapHandler),
		rom:        make(map[uint16]*romBinding),
		fetch:      make(map[uint16]TrapHandler),
	}
}

// RegisterFetch handles a code armed on a physical ROM page. Unlike the
// instruction-stream services, entry PC has not advanced and no guest bytes
// are consumed. CPU marker codes cannot acquire fetch-handler meanings.
func (d *TrapDispatcher) RegisterFetch(code uint16, handler TrapHandler) bool {
	if code == 0 || code == z80.TrapTTRAP || code == z80.TrapROMTRAP {
		return false
	}
	if handler == nil {
		delete(d.fetch, code)
	} else {
		d.fetch[code] = handler
	}
	return true
}

func (d *TrapDispatcher) RegisterCategory(category uint32, handler TrapHandler) {
	if handler == nil {
		delete(d.categories, category)
		return
	}
	d.categories[category] = handler
}

func (d *TrapDispatcher) RegisterROM(address uint16, match ROMTrapMatch, handler TrapHandler) {
	if handler == nil {
		delete(d.rom, address)
		return
	}
	d.rom[address] = &romBinding{match: match, handler: handler}
}

// BindROM claims a previously unused doorway. Releasing this host capability
// cannot unregister a later replacement installed by another owner.
func (d *TrapDispatcher) BindROM(address uint16, match ROMTrapMatch, handler TrapHandler) (func(), error) {
	return d.bindROM(address, match, handler, nil)
}

func (d *TrapDispatcher) bindROM(address uint16, match ROMTrapMatch, handler TrapHandler, group *ROMBindingGroup) (func(), error) {
	if match == nil || handler == nil || d.rom[address] != nil {
		return nil, localize.Errorf("MSX trap %04X is unavailable", address)
	}
	binding := &romBinding{match: match, handler: handler}
	d.rom[address] = binding
	d.ownedBindings++
	if group != nil {
		group.leases[binding] = address
	}
	released := false
	return func() {
		if released {
			return
		}
		released = true
		d.ownedBindings--
		if group != nil {
			delete(group.leases, binding)
		}
		if d.rom[address] == binding {
			delete(d.rom, address)
		}
	}, nil
}

// ROMTrapAt admits an instruction-stream trap only in its registered mapping.
func (m *Machine) ROMTrapAt(address uint16) bool {
	return m.Traps.romBindingAt(m, address) != nil
}

func (d *TrapDispatcher) romBindingAt(m *Machine, address uint16) *romBinding {
	binding := d.rom[address]
	if binding == nil || binding.match == nil || !binding.match(m, address) {
		return nil
	}
	return binding
}

// HasROMBindings reports live doorway leases, not guest memory or CPU state.
func (d *TrapDispatcher) HasROMBindings() bool { return d.ownedBindings > 0 }

func (d *TrapDispatcher) installBuiltins() {
	d.RegisterCategory(1, d.handleDiskService)
}

// SetDiskHandler connects the platform-owned disk service to trap category 1.
// Function zero remains machine hardware: it switches the Nextor ROM bank.
func (d *TrapDispatcher) SetDiskHandler(handler TrapHandler) { d.disk = handler }

func readUint32(machine *Machine, address uint16) uint32 {
	return uint32(machine.Read(address)) |
		uint32(machine.Read(address+1))<<8 |
		uint32(machine.Read(address+2))<<16 |
		uint32(machine.Read(address+3))<<24
}

func (m *Machine) popPC() {
	m.CPU.PC = uint16(m.Read(m.CPU.SP)) | uint16(m.Read(m.CPU.SP+1))<<8
	m.CPU.SP += 2
}

func finishTrap(machine *Machine, disposition TrapDisposition) bool {
	switch disposition {
	case TrapContinue:
		return true
	case TrapReturn:
		machine.popPC()
		return true
	default:
		return false
	}
}

func (d *TrapDispatcher) Handle(machine *Machine, trap z80.Trap) bool {
	switch trap.Code {
	case z80.TrapTTRAP:
		payload := machine.CPU.PC
		call := TrapCall{
			Kind: z80.TrapTTRAP, Address: payload - 4,
			Category: readUint32(machine, payload),
			Function: readUint32(machine, payload+4),
		}
		machine.CPU.PC += 8
		handler := d.categories[call.Category]
		if handler == nil {
			machine.popPC() // xzx2026 diagnoses unknown categories and limps on.
			return true
		}
		disposition := handler(machine, call)
		if disposition == TrapUnhandled {
			machine.CPU.PC = payload
			return false
		}
		return finishTrap(machine, disposition)

	case z80.TrapROMTRAP:
		call := TrapCall{Kind: z80.TrapROMTRAP, Address: machine.CPU.PC - 2}
		binding := d.romBindingAt(machine, call.Address)
		if binding == nil {
			return false
		}
		return finishTrap(machine, binding.handler(machine, call))
	default:
		if handler := d.fetch[trap.Code]; handler != nil {
			// A prefix fetch can stop the CPU at the instruction's first byte.
			// Never dispatch the prefix's hook as authority for a different PC.
			if machine.Memory.romFetchCode(trap.PC) != trap.Code {
				return false
			}
			if machine.Memory.validateDRAMTraps() {
				if machine.Memory.romFetchCode(trap.PC) != trap.Code {
					// Validation removed this shadow hook. The CPU has not consumed
					// any byte or cycle; retry the guest instruction without it.
					return true
				}
			}
			return finishTrap(machine, handler(machine, TrapCall{Kind: trap.Code, Address: trap.PC}))
		}
		return false
	}
}

func (d *TrapDispatcher) handleDiskService(machine *Machine, call TrapCall) TrapDisposition {
	// Category 1 belongs to whichever disk ROM occupies the one disk socket.
	// Only Nextor's function zero is machine hardware rather than disk service:
	// it switches the kernel's own ROM bank and needs no mounted medium.
	if machine.Memory.HasNextor() && call.Function == 0 {
		machine.Memory.SetNextorBank(machine.CPU.A)
	} else if d.disk != nil {
		return d.disk(machine, call)
	}
	return TrapReturn
}
