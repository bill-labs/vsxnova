package vsx

import (
	"slices"

	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
)

const (
	dos2MapperGates     = 0xe2a0
	dos2MapperPageGates = dos2MapperGates + 6*2
	dos2MapperExtbio    = dos2MapperGates + 16*2
	dos2MapperReturn    = dos2MapperExtbio + 2
	dos2RAMHelperGates  = dos2MapperReturn + 2
	dos2RAMHelperReturn = dos2RAMHelperGates + 4*2
	dos2MapperChain     = dos2RAMHelperReturn + 2
	dos2MapperTable     = 0xe300
	dos2RAMHelperTable  = dos2MapperTable + 16*3
	dos2MapperInfo      = 0xe360
	dos2MapperInfoSize  = 8
	dos2MapperInfoEnd   = dos2MapperInfo + 3*dos2MapperInfoSize // two slot entries and a zero terminator
	dos2MapperBanks     = dos2MapperInfoEnd
	dos2MinMapperBanks  = 128 * 1024 / msx.PageSize
	extbioHook          = 0xffca
	hookValid           = 0xfb20

	mapperSystem   = 0x100
	mapperReserved = 0x101
)

// The owner is a process ID for a user segment, or one of the system values.
// System segments and the EXTBIO chain survive successive COM invocations.
type dos2Mapper struct {
	slots     []dos2MapperSlot
	previous  [5]byte
	hookValid byte
}

type dos2MapperSlot struct {
	id    byte
	owner []uint16
}

func hasDOS2Mapper(m *msx.Memory) bool {
	return dos2PrimaryMapper(m.MapperSlots()) >= 0
}

func dos2PrimaryMapper(slots []msx.MapperSlot) int {
	return slices.IndexFunc(slots, func(slot msx.MapperSlot) bool { return slot.Segments >= dos2MinMapperBanks })
}

func (s dos2MapperSlot) allocate(owner uint16) (byte, bool) {
	for i := range s.owner {
		segment := i
		if owner == mapperSystem {
			segment = len(s.owner) - 1 - i
		}
		if s.owner[segment] == 0 {
			s.owner[segment] = owner
			return byte(segment), true
		}
	}
	return 0, false
}

func (m *dos2Mapper) slot(id byte) *dos2MapperSlot {
	for i := range m.slots {
		if m.slots[i].id == id&0x8f {
			return &m.slots[i]
		}
	}
	return nil
}

func (d *dosSession) bindDOS2Mapper() bool {
	for address := uint16(dos2MapperGates); address <= dos2RAMHelperReturn; address += 2 {
		if !d.bind(address) {
			return false
		}
	}
	return true
}

func (d *dosSession) installDOS2Mapper(previousBanks [4]byte) {
	m := d.service.machine
	workspaceSlot := d.workspaceSlot()
	segments := m.Memory.RAMSlotCapacity(workspaceSlot)
	slots := m.Memory.MapperSlots()
	// DOS2 identifies its page-3 RAM as the primary mapper when that mapper
	// can host DOS2. The native BIOS may have selected an expansion.
	primary := slices.IndexFunc(slots, func(slot msx.MapperSlot) bool {
		return slot.Slot == workspaceSlot && slot.Segments >= dos2MinMapperBanks
	})
	if primary < 0 {
		primary = dos2PrimaryMapper(slots)
	}
	if primary > 0 {
		slots[0], slots[primary] = slots[primary], slots[0]
	}
	for _, slot := range slots {
		d.mapper.slots = append(d.mapper.slots, dos2MapperSlot{
			id: slot.Slot, owner: make([]uint16, min(slot.Segments, 255)),
		})
	}
	workspace := d.mapper.slot(workspaceSlot)
	mask := byte(segments - 1)
	for page, bank := range d.banks {
		if workspace != nil && int(bank) < len(workspace.owner) {
			workspace.owner[bank] = mapperReserved
		}
		previous := int(previousBanks[page] & mask)
		if workspace != nil && previous < len(workspace.owner) {
			workspace.owner[previous] = mapperReserved
		}
		m.Write(d.residentAddress(dos2MapperBanks)+uint16(page), bank)
	}
	if workspace != nil && m.PCM != nil && workspaceSlot == dosRAMSlot {
		// Turbo R keeps the four highest segments for its ROM shadows.
		for bank := segments - 4; bank < len(workspace.owner); bank++ {
			workspace.owner[bank] = mapperReserved
		}
	}
	for i := range 16 {
		netshellJump(m, d.residentAddress(dos2MapperTable)+uint16(i*3), d.residentAddress(dos2MapperGates)+uint16(i*2))
	}
	for i := range 4 {
		netshellJump(m, d.residentAddress(dos2RAMHelperTable)+uint16(i*3), d.residentAddress(dos2RAMHelperGates)+uint16(i*2))
	}
	for address := uint16(dos2MapperGates); address <= dos2RAMHelperReturn; address += 2 {
		m.Memory.WriteBlock(d.residentAddress(address), []byte{0xfd, 0x76})
	}
	m.Memory.ReadBlock(extbioHook, d.mapper.previous[:])
	d.mapper.hookValid = m.Read(hookValid)
	old := d.mapper.previous
	if old[0] != 0xc9 && old[0] != 0xc3 && !(old[0] == 0xf7 && old[4] == 0xc9) {
		// An uninstalled hook may contain uninitialized workspace. It has no
		// chain target. The saved bytes still belong to the BASIC caller.
		old = [5]byte{0xc9}
	}
	m.Memory.WriteBlock(d.residentAddress(dos2MapperChain), old[:])
	extbio := d.residentAddress(dos2MapperExtbio)
	m.Memory.WriteBlock(extbioHook, []byte{0xc3, byte(extbio), byte(extbio >> 8), 0xc9, 0xc9})
	m.Write(hookValid, d.mapper.hookValid|1)
	d.publishDOS2MapperCounts()
}

func (d *dosSession) removeDOS2Mapper() {
	if len(d.mapper.slots) == 0 {
		return
	}
	m := d.service.machine.Memory
	bank := d.ram(3)
	for i, b := range d.mapper.previous {
		bank.Write(m, extbioHook+uint16(i), b)
	}
	current := bank.Read(m, hookValid)
	bank.Write(m, hookValid, current&^1|d.mapper.hookValid&1)
	d.mapper = dos2Mapper{}
}

func (d *dosSession) publishDOS2MapperCounts() {
	var table [dos2MapperInfoEnd - dos2MapperInfo]byte
	for i, slot := range d.mapper.slots {
		entry := table[i*dos2MapperInfoSize:]
		entry[0], entry[1] = slot.id, byte(len(slot.owner))
		for _, owner := range slot.owner {
			switch {
			case owner == 0:
				entry[2]++
			case owner >= mapperSystem:
				entry[3]++
			default:
				entry[4]++
			}
		}
	}
	for i, value := range table {
		d.ram(3).Write(d.service.machine.Memory, d.residentAddress(dos2MapperInfo)+uint16(i), value)
	}
}

func (d *dosSession) releaseDOS2Segments(pid byte) {
	for _, slot := range d.mapper.slots {
		for i, owner := range slot.owner {
			if pid == 0 && owner < mapperSystem || owner == uint16(pid) {
				slot.owner[i] = 0
			}
		}
	}
	if len(d.mapper.slots) != 0 {
		d.publishDOS2MapperCounts()
	}
}

func (d *dosSession) allocateDOS2Segment(kind, selector byte) (byte, byte, bool) {
	slot := selector & 0x8f
	if slot == 0 {
		slot = d.mapper.slots[0].id
	}
	pref := selector >> 4 & 7
	if kind > 1 || pref > 3 {
		return 0, 0, false
	}
	owner := uint16(mapperSystem)
	if kind == 0 {
		if d.dos2 == nil {
			return 0, 0, false
		}
		pid, err := d.dos2.files.CurrentProcess()
		if err != nil {
			return 0, 0, false
		}
		owner = uint16(pid)
	}
	for _, specified := range [2]bool{pref&1 == 0, pref&1 != 0} {
		for _, candidate := range d.mapper.slots {
			if (candidate.id == slot) != specified {
				continue
			}
			segment, ok := candidate.allocate(owner)
			if !ok {
				continue
			}
			d.publishDOS2MapperCounts()
			if selector == 0 {
				return segment, 0, true
			}
			return segment, candidate.id, true
		}
		if pref < 2 {
			break
		}
	}
	return 0, 0, false
}

func (d *dosSession) freeDOS2Segment(segment, slot byte) bool {
	if slot == 0 {
		slot = d.mapper.slots[0].id
	}
	mapper := d.mapper.slot(slot)
	if mapper == nil || int(segment) >= len(mapper.owner) {
		return false
	}
	if owner := mapper.owner[segment]; owner == 0 || owner == mapperReserved {
		return false
	}
	mapper.owner[segment] = 0
	d.publishDOS2MapperCounts()
	return true
}

func (d *dosSession) putDOS2Page(page int, segment byte) {
	d.putDOS2PageIn(d.ram(3), page, segment)
}

func (d *dosSession) putDOS2PageIn(workspace msx.RAMBank, page int, segment byte) {
	if page != 3 {
		m := d.service.machine.Memory
		m.SetMapperSegmentForSlot(d.workspaceSlot(), uint16(page*msx.PageSize), segment)
		if len(d.mapper.slots) != 0 {
			workspace.Write(m, d.residentAddress(dos2MapperBanks)+uint16(page), segment)
		}
	}
}

// A loader can copy page 3 into a segment in use by DOS or the application.
// The DOS2 entry points identify the copy independently of the allocation type.
func (d *dosSession) isCopiedDOS2Bank(bank msx.RAMBank) bool {
	if !d.active || !d.dos2Mode || d.dos2 == nil || bank == d.ram(3) || bank.Slot != d.workspaceSlot() {
		return false
	}
	mapper := d.mapper.slot(bank.Slot)
	if mapper == nil || int(bank.Segment) >= len(mapper.owner) || mapper.owner[bank.Segment] == 0 {
		return false
	}
	m := d.service.machine
	entry, gate := d.dos2TPATop(), d.residentAddress(dos2BDOS)
	return m.Read(entry) == 0xc3 && m.Memory.ReadWord(entry+1) == gate && m.Memory.ReadWord(gate) == 0x76fd
}

func (d *dosSession) copiedDOS2BDOS() (msx.RAMBank, bool) {
	m := d.service.machine
	gate := d.residentAddress(dos2BDOS)
	if m.CPU.PC != gate+2 {
		return msx.RAMBank{}, false
	}
	bank, ram := m.Memory.MappedRAM(gate)
	return bank, ram && d.isCopiedDOS2Bank(bank)
}

func (d *dosSession) copiedDOS2Trap(address uint16) msx.TrapDisposition {
	if address >= dos2MapperPageGates && address < dos2MapperExtbio {
		return d.dos2MapperCall(address)
	}
	m := d.service.machine
	if address == dos2BDOS && m.CPU.C >= 0x48 && m.CPU.C <= 0x4a && d.stackInRAM(m.CPU.SP, 2, -1) {
		// The disk loader uses handles already opened by the running DOS2
		// program. Other services need the original kernel and its stacks.
		return d.dos2Handle(m.CPU.C)
	}
	return msx.TrapUnhandled
}

func (d *dosSession) dos2MapperStack(start uint16, size int, replaced int) bool {
	end := int(start) + size
	base, top := d.biosStackBounds()
	if end > int(d.dos2TPATop()) && (start < base || end > int(top)) {
		// A resident can lower HIMSAV and put a private stack in the RAM it
		// just claimed, above the DOS stacks and below the original disk area.
		diskStart := d.diskWorkspace()
		if diskStart < d.residentAddress(dos2DiskStack) || start < diskStart || end > int(d.residentTop) {
			return false
		}
	}
	return d.stackInRAM(start, size, replaced)
}

func (d *dosSession) dos2MapperCall(address uint16) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	switch address {
	case dos2MapperExtbio:
		if c.DE() == 0x2222 && c.A == 0xff && c.HL() == 0 {
			if !d.stackInRAM(c.SP, 2, -1) {
				return msx.TrapUnhandled
			}
			c.A, c.B, c.C = 4, 0, 0
			setBasicFilePair(&c.H, &c.L, d.residentAddress(dos2RAMHelperTable))
			return msx.TrapReturn
		}
		if c.D != 4 || c.E != 1 && c.E != 2 {
			c.PC = d.residentAddress(dos2MapperChain)
			return msx.TrapContinue
		}
		if !d.stackInRAM(c.SP, 2, -1) {
			return msx.TrapUnhandled
		}
		d.publishDOS2MapperCounts()
		primary := d.mapper.slots[0]
		c.A = primary.id
		info := d.residentAddress(dos2MapperInfo)
		setBasicFilePair(&c.H, &c.L, info)
		if c.E == 2 {
			c.A, c.B, c.C = byte(len(primary.owner)), primary.id, m.Read(info+2)
			setBasicFilePair(&c.H, &c.L, d.residentAddress(dos2MapperTable))
		}
		return msx.TrapReturn
	case dos2MapperReturn, dos2RAMHelperReturn:
		return d.dos2MapperReturned(address == dos2RAMHelperReturn)
	}
	if address >= dos2RAMHelperGates && address < dos2RAMHelperReturn && address%2 == 0 {
		return d.dos2RAMHelper(int(address-dos2RAMHelperGates) / 2)
	}
	if address < dos2MapperGates || address >= dos2MapperExtbio || (address-dos2MapperGates)%2 != 0 || !d.stackInRAM(c.SP, 2, -1) {
		return msx.TrapUnhandled
	}
	entry := int(address-dos2MapperGates) / 2
	switch entry {
	case 0, 1:
		if !d.stackInRAM(c.SP, 2, 0) || !d.stackInRAM(c.SP, 2, 2) {
			return msx.TrapUnhandled
		}
		ok := false
		if entry == 0 {
			var segment, slot byte
			segment, slot, ok = d.allocateDOS2Segment(c.A, c.B)
			if ok {
				c.A, c.B = segment, slot
			}
		} else {
			ok = d.freeDOS2Segment(c.A, c.B)
		}
		c.F &^= z80.FlagC
		if !ok {
			c.F |= z80.FlagC
		}
	case 2, 3:
		if !d.stackInRAM(c.SP, 2, 2) {
			return msx.TrapUnhandled
		}
		slot := m.Memory.SelectedSlot(0x8000)
		if d.mapper.slot(slot) == nil {
			return msx.TrapUnhandled
		}
		segment, offset := c.A, c.HL()%msx.PageSize
		if slot == d.workspaceSlot() {
			if _, ram := m.Memory.MappedRAM(0x8000); !ram {
				return msx.TrapUnhandled
			}
			segment &= byte(m.Memory.RAMSlotCapacity(slot) - 1)
			if entry == 3 && !d.dos2MapperCanWrite(segment, offset) {
				return msx.TrapUnhandled
			}
		}
		if entry == 2 {
			c.A = m.Memory.ReadMapperSlotRAM(slot, segment, offset)
		} else {
			m.Memory.WriteMapperSlotRAM(slot, segment, offset, c.E)
		}
		c.IFF1, c.IFF2, c.PendingEI = false, false, false
	case 4, 5:
		return d.dos2MapperEnter(entry == 5)
	default:
		page := int(c.H >> 6)
		if entry >= 8 {
			page = (entry - 8) / 2
		}
		primary := d.mapper.slots[0].id
		window := uint16(page * msx.PageSize)
		if entry&1 != 0 && primary == d.workspaceSlot() {
			c.A = m.Read(d.residentAddress(dos2MapperBanks) + uint16(page))
		} else if entry&1 != 0 {
			c.A, _ = m.Memory.MapperSegmentForSlot(primary, window)
		} else if page != 3 {
			if !d.stackInRAM(c.SP, 2, page) {
				return msx.TrapUnhandled
			}
			if primary == d.workspaceSlot() {
				workspace, _ := m.Memory.MappedRAM(d.residentAddress(address))
				d.putDOS2PageIn(workspace, page, c.A)
			} else {
				m.Memory.SetMapperSegmentForSlot(primary, window, c.A)
				m.SelectBIOSSlotInRAM(primary, window, d.ram(3))
			}
		}
	}
	return msx.TrapReturn
}

func (d *dosSession) dos2MapperCanWrite(segment byte, offset uint16) bool {
	m := d.service.machine
	return (m.PCM == nil || d.workspaceSlot() != dosRAMSlot || int(segment) < m.Memory.MapperSegments()-4) &&
		(segment != d.banks[3] || offset < d.dos2TPATop()%msx.PageSize)
}

func (d *dosSession) dos2RAMHelper(entry int) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	if !d.stackInRAM(c.SP, 2, -1) {
		return msx.TrapUnhandled
	}
	switch entry {
	case 1, 3: // RD_MAP, WR_MAP
		slot := c.A & 0x8f
		mapper := d.mapper.slot(slot)
		if mapper == nil || int(c.B) >= len(mapper.owner) {
			if entry == 1 {
				c.A = 0xff
			}
			return msx.TrapReturn
		}
		offset := c.HL() % msx.PageSize
		if entry == 1 {
			c.A = m.Memory.ReadMapperSlotRAM(slot, c.B, offset)
		} else if slot != d.workspaceSlot() || d.dos2MapperCanWrite(c.B, offset) {
			m.Memory.WriteMapperSlotRAM(slot, c.B, offset, c.E)
		}
		return msx.TrapReturn
	case 0, 2: // CALL_MAP, CALL_MAPI
		slot, segment, target := byte(c.IY>>8), byte(c.IY), c.IX
		ret := word(m.Read(c.SP), m.Read(c.SP+1))
		if entry == 2 {
			if ret == 0xffff || !d.dos2MapperStack(c.SP, 4, 1) {
				return msx.TrapUnhandled
			}
			selector := m.Read(ret)
			index := int(selector >> 6)
			if index >= len(d.mapper.slots) {
				return msx.TrapUnhandled
			}
			slot, segment = d.mapper.slots[index].id, m.Read(ret+1)
			target = 0x4000 + 3*uint16(selector&0x3f)
		}
		slot &= 0x8f
		mapper := d.mapper.slot(slot)
		if mapper == nil || int(segment) >= len(mapper.owner) || target>>14 != 1 {
			return msx.TrapUnhandled
		}
		if entry == 2 {
			// CALL_MAPI replaces the inline stub's frame, like RST 30h.
			if c.SP < 6 || !d.dos2MapperStack(c.SP-6, 10, 1) {
				return msx.TrapUnhandled
			}
			c.SP += 2
			ret = word(m.Read(c.SP), m.Read(c.SP+1))
			c.IX, c.IY = target, uint16(slot)<<8|uint16(segment)
		}
		return d.dos2EnterMapperSegment(segment, target, ret, slot)
	}
	return msx.TrapUnhandled
}

func (d *dosSession) dos2MapperEnter(inline bool) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	segment, address := byte(c.IY>>8), c.IX
	ret := word(m.Read(c.SP), m.Read(c.SP+1))
	if inline {
		if ret > 0xfffc {
			return msx.TrapUnhandled
		}
		segment, address = m.Read(ret), word(m.Read(ret+1), m.Read(ret+2))
		ret += 3
	}
	return d.dos2EnterMapperSegment(segment, address, ret, 0)
}

func (d *dosSession) dos2EnterMapperSegment(segment byte, address, ret uint16, slot byte) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	page := int(address >> 14)
	replaced := page
	if page == 3 {
		replaced = -1
	}
	frameSize, returnGate := uint16(6), uint16(dos2MapperReturn)
	if slot == 0 && d.mapper.slots[0].id != d.workspaceSlot() && page != 3 {
		slot = d.mapper.slots[0].id
	}
	if slot != 0 {
		frameSize, returnGate = 10, dos2RAMHelperReturn
	}
	if c.SP < frameSize || !d.dos2MapperStack(c.SP-frameSize, int(frameSize)+2, replaced) {
		return msx.TrapUnhandled
	}
	writeWord(m, c.SP, ret)
	oldBank := m.Read(d.residentAddress(dos2MapperBanks) + uint16(page))
	if slot != 0 {
		previous := m.Memory.SelectedSlot(address)
		mask := byte(3 << (page * 2))
		mapperSlot := slot&0x83 | (m.Memory.SecondarySlots(slot&3)&mask)>>(page*2)<<2
		push(m, uint16(slot))
		push(m, uint16(previous)|uint16(mapperSlot)<<8)
		if slot == d.workspaceSlot() {
			oldBank = d.dos2Pages().banks[page]
			d.putDOS2Page(page, segment)
		} else {
			oldBank, _ = m.Memory.MapperSegmentForSlot(slot, address)
			m.Memory.SetMapperSegmentForSlot(slot, address, segment)
		}
		m.SelectBIOSSlotInRAM(slot, address, d.ram(3))
	} else {
		d.putDOS2Page(page, segment)
	}
	push(m, uint16(page)|uint16(oldBank)<<8)
	push(m, 0x4d53)
	push(m, d.residentAddress(returnGate))
	c.PC = address
	return msx.TrapContinue
}

func (d *dosSession) dos2MapperReturned(helper bool) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	frameSize := 6
	if helper {
		frameSize = 10
	}
	if !d.dos2MapperStack(c.SP, frameSize, -1) || word(m.Read(c.SP), m.Read(c.SP+1)) != 0x4d53 {
		return msx.TrapUnhandled
	}
	page, segment := int(m.Read(c.SP+2)), m.Read(c.SP+3)
	if page > 3 || helper && page == 3 || page != 3 && !d.dos2MapperStack(c.SP, frameSize, page) {
		return msx.TrapUnhandled
	}
	if helper {
		previous, previousMapper := m.Read(c.SP+4), m.Read(c.SP+5)
		slot := m.Read(c.SP + 6)
		address := uint16(page * msx.PageSize)
		if slot == d.workspaceSlot() {
			d.putDOS2Page(page, segment)
		} else {
			m.Memory.SetMapperSegmentForSlot(slot, address, segment)
		}
		m.SelectBIOSSlotInRAM(previousMapper, address, d.ram(3))
		m.SelectBIOSSlotInRAM(previous, address, d.ram(3))
	} else {
		d.putDOS2Page(page, segment)
	}
	c.SP += uint16(frameSize - 2)
	return msx.TrapReturn
}
