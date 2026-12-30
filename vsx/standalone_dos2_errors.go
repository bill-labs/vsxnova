package vsx

import (
	"errors"
	"syscall"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
)

const dos2DiskStack = 0xe700
const dos2AbortSlotOffset = 3
const dos2AbortPCOffset = dos2AbortSlotOffset + msx.SlotCount + 1
const dos2AbortFrameSize = dos2AbortPCOffset + 2

// The three swappable RAM windows and their slot selectors. DOS owns page 3.
type dos2Pages struct {
	banks [3]byte
	slots [msx.SlotCount + 1]byte
}

func (d *dosSession) dos2Pages() dos2Pages {
	m := d.service.machine.Memory
	var pages dos2Pages
	pages.slots[0] = m.SlotRead()
	for primary := range byte(msx.SlotCount) {
		pages.slots[1+primary] = m.SecondarySlots(primary)
	}
	for page := range pages.banks {
		pages.banks[page], _ = m.MapperSegmentForSlot(d.workspaceSlot(), uint16(page*msx.PageSize))
		if len(d.mapper.slots) != 0 {
			shadow := d.ram(3).Read(m, d.residentAddress(dos2MapperBanks)+uint16(page))
			mask := byte(m.RAMSlotCapacity(d.workspaceSlot()) - 1)
			if shadow&mask == pages.banks[page]&mask {
				pages.banks[page] = shadow
			}
		}
	}
	return pages
}

func (d *dosSession) restoreDOS2Pages(pages dos2Pages) {
	m := d.service.machine
	for page, bank := range pages.banks {
		address, shift := uint16(page*msx.PageSize), uint(2*page)
		selected := pages.slots[0] >> shift & 3
		id := selected
		for primary := range byte(msx.SlotCount) {
			if !m.Memory.ExpandedSlot(primary) {
				continue
			}
			subslot := 0x80 | (pages.slots[1+primary]>>shift&3)<<2 | primary
			m.SelectBIOSSlotInRAM(subslot, address, d.ram(3))
			if primary == selected {
				id = subslot
			}
		}
		m.SelectBIOSSlotInRAM(id, address, d.ram(3))
		d.putDOS2Page(page, bank)
	}
}

func (d *dosSession) dos2Exit(result ProgramExit, secondary byte) msx.TrapDisposition {
	primary := result.Status
	if err := d.dos2.files.RecordTermination(primary, secondary); err != nil {
		return msx.TrapUnhandled
	}
	d.mapDOS()
	m := d.service.machine
	entry := d.residentAddress(dosWarmBootEntry)
	if m.Read(0) == 0xc3 && word(m.Read(1), m.Read(2)) == entry &&
		m.Read(entry) == 0xc3 &&
		word(m.Read(entry+1), m.Read(entry+2)) == d.residentAddress(dosWarmBoot) {
		return d.finishTransient(result)
	}
	// A guest loader can install its own warm start and JOIN its child.
	m.CPU.A, m.CPU.B, m.CPU.PC = primary, secondary, 0
	return msx.TrapContinue
}

func (d *dosSession) dos2Terminate(primary, secondary byte) msx.TrapDisposition {
	return d.dos2Abort(ProgramExit{Status: primary}, secondary)
}

func (d *dosSession) dos2Abort(result ProgramExit, secondary byte) msx.TrapDisposition {
	vector := d.dos2.abort
	if vector == 0 {
		return d.dos2Exit(result, secondary)
	}
	m := d.service.machine
	c := &m.CPU
	top := d.dos2TPATop()
	if vector >= top || c.SP < dos2AbortFrameSize+2 || int(c.SP)+2 > int(top) || !d.valid(c.SP, 2) {
		return d.dos2Exit(result, secondary)
	}
	pages := d.dos2Pages()
	ret := word(m.Read(c.SP), m.Read(c.SP+1))
	d.mapDOS()
	// Keep the suspended return in guest RAM. A handler may abandon this
	// stack and still issue BDOS calls without leaving an active host frame.
	c.SP -= dos2AbortFrameSize + 2
	abortReturn, abortResume := d.residentAddress(dos2AbortReturn), d.residentAddress(dos2AbortResume)
	frame := []byte{byte(abortReturn), byte(abortReturn >> 8), byte(abortResume), byte(abortResume >> 8)}
	frame = append(frame, pages.banks[:]...)
	frame = append(frame, pages.slots[:]...)
	m.Memory.WriteBlock(c.SP, append(frame, byte(ret), byte(ret>>8)))
	c.A, c.B, c.PC = result.Status, secondary, vector
	return msx.TrapContinue
}

func (d *dosSession) dos2ResumeAbort() msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	frame, ok := d.ReadBlock(c.SP, dos2AbortFrameSize)
	if !ok {
		return msx.TrapUnhandled
	}
	pages := dos2Pages{banks: [3]byte(frame[:3]), slots: [msx.SlotCount + 1]byte(frame[dos2AbortSlotOffset:dos2AbortPCOffset])}
	d.restoreDOS2Pages(pages)
	c.PC = word(frame[dos2AbortPCOffset], frame[dos2AbortPCOffset+1])
	c.SP += dos2AbortFrameSize
	d.dos2.error = 0 // The guest supplies A when it resumes after the aborted call.
	return msx.TrapContinue
}

type dos2DiskFrame struct {
	cpu    z80.CPU
	pages  dos2Pages
	redir  byte
	code   byte
	drive  byte
	write  bool
	finish func(action byte) msx.TrapDisposition
	abort  func(next func() msx.TrapDisposition) msx.TrapDisposition
}

func diskHandlerAllows(fn byte) bool {
	return fn >= 1 && fn <= 0x0c || fn == 0x18 || fn == 0x19 ||
		fn >= 0x2a && fn <= 0x31 || fn == 0x57 || fn == 0x58 || fn == 0x5d ||
		fn == 0x65 || fn == 0x66 || fn >= 0x6a && fn <= 0x70
}

// Hardware I/O faults, media protection and changed media are critical errors.
// Ordinary errors such as missing files and EOF are direct BDOS results.
func (d *dosSession) dos2DiskIO(err error, drive byte, write bool, finish func(byte) msx.TrapDisposition) msx.TrapDisposition {
	return d.dos2DiskIOAt(err, drive, write, 0, 0, finish, nil)
}

func (d *dosSession) dos2DiskIOAt(err error, drive byte, write bool, flags byte, sector uint32, finish func(byte) msx.TrapDisposition,
	abort func(next func() msx.TrapDisposition) msx.TrapDisposition) msx.TrapDisposition {
	if !d.active || d.dos2 == nil || d.dos2.diskFrame != nil {
		return finish(0)
	}
	var code byte
	switch {
	case errors.Is(err, diskfs.ErrMediaChanged):
		code = byte(dos2.WrongDiskForFile)
		flags |= 2 // Ignoring the change cannot make the open file valid.
	case errors.Is(err, diskfs.ErrNoMedium):
		code = byte(dos2.DiskNotReady)
	case write && errors.Is(err, diskfs.ErrWriteProtected):
		code = byte(dos2.WriteProtected)
	case !errors.Is(err, syscall.EIO):
		return finish(0)
	case write:
		code = byte(dos2.DiskWriteError)
	default:
		code = byte(dos2.GeneralDiskError)
	}
	if write {
		flags |= 1
	}
	vector := d.dos2.diskError
	m := d.service.machine
	c := &m.CPU
	frame := &dos2DiskFrame{
		cpu: *c, pages: d.dos2Pages(), redir: d.dos2.redirection,
		code: code, drive: drive, write: write, finish: finish, abort: abort,
	}
	d.dos2.diskFrame, d.dos2.redirection = frame, 0
	d.mapDOS()
	c.SP = d.residentAddress(dos2DiskStack)
	if vector == 0 || vector >= d.dos2TPATop() {
		return d.dos2DefaultDiskError(frame)
	}
	push(m, d.residentAddress(dos2DiskReturn))
	c.A, c.B, c.C = code, drive+1, flags
	setBasicFilePair(&c.D, &c.E, uint16(sector))
	if flags&0x10 != 0 {
		setBasicFilePair(&c.H, &c.L, uint16(sector>>16))
	}
	c.PC = vector
	return msx.TrapContinue
}

func (d *dosSession) dos2FinishDiskError() msx.TrapDisposition {
	if d.dos2 == nil || d.dos2.diskFrame == nil {
		return msx.TrapUnhandled
	}
	c := &d.service.machine.CPU
	if c.SP != d.residentAddress(dos2DiskStack) {
		return msx.TrapUnhandled
	}
	frame := d.dos2.diskFrame
	if c.A == 0 {
		return d.dos2DefaultDiskError(frame)
	}
	return d.dos2DiskAction(frame, c.A)
}

func (d *dosSession) dos2DefaultDiskError(frame *dos2DiskFrame) msx.TrapDisposition {
	operation := d.text("reading")
	if frame.write {
		operation = d.text("writing")
	}
	message := d.encodeMessage(d.format("\r\n%s %s drive %c:\r\n",
		d.text(dos2.Status(frame.code).Description()), operation, 'A'+frame.drive))
	prompt := d.text("Abort, Retry or Ignore (A/R/I)? ")
	if frame.code == byte(dos2.WrongDiskForFile) {
		prompt = d.text("Abort or Retry (A/R)? ")
	}
	var ask func() msx.TrapDisposition
	ask = func() msx.TrapDisposition {
		return d.Output(d.encodeMessage(prompt), func() msx.TrapDisposition {
			return d.ReadKey(func(key byte) msx.TrapDisposition {
				var action byte
				switch key {
				case 'a', 'A':
					action = 1
				case 'r', 'R':
					action = 2
				case 'i', 'I':
					if frame.code == byte(dos2.WrongDiskForFile) {
						return ask()
					}
					action = 3
				default:
					return ask()
				}
				return d.Output([]byte("\r\n"), func() msx.TrapDisposition {
					return d.dos2DiskAction(frame, action)
				})
			})
		})
	}
	return d.Output(message, ask)
}

func (d *dosSession) dos2DiskAction(frame *dos2DiskFrame, action byte) msx.TrapDisposition {
	c := &d.service.machine.CPU
	d.dos2.diskFrame, d.dos2.redirection = nil, frame.redir
	d.restoreDOS2Pages(frame.pages)
	before := frame.cpu
	c.A, c.F, c.B, c.C, c.D, c.E, c.H, c.L = before.A, before.F, before.B, before.C, before.D, before.E, before.H, before.L
	c.A1, c.F1, c.B1, c.C1, c.D1, c.E1, c.H1, c.L1 = before.A1, before.F1, before.B1, before.C1, before.D1, before.E1, before.H1, before.L1
	c.IX, c.IY, c.SP = before.IX, before.IY, before.SP
	if action != 2 && action != 3 {
		terminate := func() msx.TrapDisposition { return d.dos2Terminate(byte(dos2.DiskError), frame.code) }
		if frame.abort != nil {
			return frame.abort(terminate)
		}
		return terminate()
	}
	return frame.finish(action)
}
