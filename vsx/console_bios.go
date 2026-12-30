package vsx

import msx "go.one-one.info/vsxnova/core"

// The console adapters choose the stack top and own the return instruction.
// A frame records the physical RAM bank and context needed to return through it.
type biosContinuation struct {
	mapping       msx.MemoryMapping
	ppi           msx.PPI
	bank          msx.RAMBank
	sp, top, gate uint16
	next          func() msx.TrapDisposition
}

type biosContinuations []biosContinuation

func (s *biosContinuations) enter(m *msx.Machine, bank msx.RAMBank, top, gate uint16, slot byte, address uint16,
	next func() msx.TrapDisposition) msx.TrapDisposition {
	*s = append(*s, biosContinuation{mapping: m.Memory.Mapping(), ppi: *m.PPI,
		bank: bank, sp: m.CPU.SP, top: top, gate: gate, next: next})
	m.SelectBIOSSlotInRAM(slot, address, bank)
	m.CPU.SP, m.CPU.PC, m.CPU.Halted = top, address, false
	push(m, gate)
	return msx.TrapContinue
}

func (s *biosContinuations) resume(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	if len(*s) == 0 {
		return msx.TrapUnhandled
	}
	last := len(*s) - 1
	frame := (*s)[last]
	bank, ram := m.Memory.MappedRAM(call.Address)
	if call.Address != frame.gate || !ram || bank != frame.bank || m.CPU.SP != frame.top {
		return msx.TrapUnhandled
	}
	s.discardFrom(last)
	frame.restore(m)
	return frame.next()
}

// unwind restores the caller of the oldest abandoned frame. Any outer call
// remains available to resume. Abandoned callbacks have no completion result.
func (s *biosContinuations) unwind(m *msx.Machine, depth int) {
	if depth < len(*s) {
		(*s)[depth].restore(m)
		s.discardFrom(depth)
	}
}

// discardFrom drops callbacks without changing the guest context at a reset
// or handoff, where the firmware can already own the stack and mapping.
func (s *biosContinuations) discardFrom(depth int) {
	clear((*s)[depth:])
	*s = (*s)[:depth]
}

func (f *biosContinuation) restore(m *msx.Machine) {
	m.RestoreBIOSSlotSelectionInRAM(f.mapping, f.ppi, f.bank)
	m.CPU.SP = f.sp
}
