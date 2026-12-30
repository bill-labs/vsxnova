package audio

import sn "go.one-one.info/sn-go"

const (
	y8950End    = 0x10
	y8950Ready  = 0x08
	y8950Start  = 0x80
	y8950Record = 0x40
	y8950Memory = 0x20
	y8950Repeat = 0x10
	y8950SPOff  = 0x08
	y8950Reset  = 0x01

	y8950DeltaUnit     = 1 << 16
	y8950TransferTicks = 16 * 16 // sixteen chip clocks per byte of serial DRAM
)

type y8950ADPCM struct {
	ram         []byte
	regs        [0x12 - 8 + 1]byte
	control     byte
	flags, mask byte
	readyAt     uint64
	transferEnd bool
	transfer    uint32
	primed      bool
	dummyReads  byte

	active    bool
	nibble    uint32
	phase     uint32
	predictor int
	previous  int
	stepSize  int
	data      byte
	pending   bool
	stream    byte
}

func (a *y8950ADPCM) writeFlags(value byte) {
	if value&0x80 != 0 {
		// Acknowledging an interrupt does not consume an available byte
		// or fill the input buffer. DATA access lowers BUF.RDY.
		a.flags &^= y8950End
		return
	}
	a.mask = value & (y8950End | y8950Ready)
}

func (a *y8950ADPCM) writeControl(value byte, tick uint64) {
	changed := a.control ^ value
	a.control = value
	// SP-OFF drives a pin independently of the memory controller.
	// A live change of REPEAT also preserves the current sample.
	if changed == y8950SPOff || a.active && changed != 0 && changed&^(y8950Repeat|y8950SPOff) == 0 {
		return
	}
	a.active, a.pending, a.primed, a.transferEnd = false, false, false, false
	a.phase, a.readyAt, a.flags = 0, 0, 0
	a.dummyReads = 2
	a.resetDecoder()
	if value&y8950Reset != 0 {
		return
	}
	switch value & (y8950Start | y8950Record | y8950Memory) {
	case y8950Start, y8950Start | y8950Memory:
		a.active = true
	case y8950Memory, y8950Memory | y8950Record:
		a.readyAt = tick + y8950TransferTicks
	}
}

func (a *y8950ADPCM) resetDecoder() {
	a.nibble = 2 * a.startAddress()
	a.predictor, a.previous, a.stepSize = 0, 0, 127
}

func (a *y8950ADPCM) addressShift() uint {
	if a.regs[0]&1 != 0 {
		return 5 // external ROM uses 32-byte blocks
	}
	return 2 // serial DRAM uses 32-bit blocks
}

func (a *y8950ADPCM) startAddress() uint32 {
	return (uint32(a.regs[1]) | uint32(a.regs[2])<<8) << a.addressShift()
}

func (a *y8950ADPCM) endAddress() uint32 {
	return ((uint32(a.regs[3]) | uint32(a.regs[4])<<8) + 1) << a.addressShift()
}

func (a *y8950ADPCM) memoryByte(address uint32) byte {
	if address >= uint32(len(a.ram)) || a.regs[0]&1 != 0 {
		return 0xff // no additional DRAM bank or ADPCM ROM populated
	}
	return a.ram[address]
}

func (a *y8950ADPCM) beginTransfer(tick uint64) {
	if !a.primed {
		a.transfer = a.startAddress()
		a.primed = true
	}
	a.flags &^= y8950Ready
	a.readyAt = tick + y8950TransferTicks
	a.transferEnd = false
}

func (a *y8950ADPCM) advanceTransfer(tick uint64) {
	if a.readyAt != 0 && tick >= a.readyAt {
		a.readyAt = 0
		a.flags |= y8950Ready
		if a.transferEnd {
			a.flags |= y8950End
		}
	}
}

func (a *y8950ADPCM) readData(tick uint64) byte {
	if a.control&(y8950Start|y8950Record|y8950Memory|y8950Reset) != y8950Memory {
		return 0xff
	}
	a.beginTransfer(tick)
	if a.dummyReads != 0 {
		a.dummyReads--
		return 0
	}
	if a.transfer >= a.endAddress() {
		a.transferEnd = true
		return 0xff
	}
	value := a.memoryByte(a.transfer)
	a.transfer++
	if a.transfer == a.endAddress() {
		a.transferEnd = true
	}
	return value
}

func (a *y8950ADPCM) writeData(value byte, tick uint64) {
	switch a.control & (y8950Start | y8950Record | y8950Memory | y8950Reset) {
	case y8950Start:
		a.data, a.pending = value, true
		a.flags &^= y8950Ready
	case y8950Record | y8950Memory:
		a.beginTransfer(tick)
		if a.transfer < a.endAddress() {
			if a.transfer < uint32(len(a.ram)) && a.regs[0]&1 == 0 {
				a.ram[a.transfer] = value
			}
			a.transfer++
		}
		if a.transfer >= a.endAddress() {
			a.transferEnd = true
		}
	}
}

func (a *y8950ADPCM) delta() uint32 {
	return uint32(a.regs[8]) | uint32(a.regs[9])<<8
}

func (a *y8950ADPCM) advancePlayback() bool {
	if !a.active {
		return false
	}
	fromMemory := a.control&y8950Memory != 0
	if !fromMemory && a.nibble&1 == 0 && !a.pending {
		return false
	}
	a.phase += a.delta()
	if a.phase >= y8950DeltaUnit {
		a.phase -= y8950DeltaUnit
		if fromMemory {
			if a.control&y8950Repeat != 0 && a.nibble >= 2*a.endAddress() {
				a.resetDecoder()
			}
			a.stream = a.memoryByte(a.nibble >> 1)
		} else if a.nibble&1 == 0 {
			a.stream, a.pending = a.data, false
			a.flags |= y8950Ready
		}
		code := a.stream & 15
		if a.nibble&1 == 0 {
			code = a.stream >> 4
		}
		a.decode(code)
		a.nibble++
		if fromMemory && a.control&y8950Repeat == 0 && a.nibble >= 2*a.endAddress() {
			a.active = false
			a.flags |= y8950End
		}
	}
	return true
}

func (a *y8950ADPCM) step() int {
	if !a.advancePlayback() {
		return 0
	}
	interpolated := a.previous + ((a.predictor - a.previous) * int(a.phase) >> 16)
	return interpolated * int(a.regs[10]) >> 8
}

func (a *y8950ADPCM) decode(code byte) {
	magnitude := int(code & 7)
	difference := (2*magnitude + 1) * a.stepSize / 8
	if code&8 != 0 {
		difference = -difference
	}
	a.previous = a.predictor
	a.predictor = max(-32768, min(32767, a.predictor+difference))
	scale := [...]int{57, 57, 57, 57, 77, 102, 128, 153}[magnitude]
	a.stepSize = max(127, min(24576, a.stepSize*scale/64))
}

func (a *y8950ADPCM) nextIRQ(tick uint64) uint64 {
	next := uint64(sn.MaxUint64)
	if a.readyAt != 0 {
		unmasked := ^(a.mask | a.flags)
		if unmasked&y8950Ready != 0 || a.transferEnd && unmasked&y8950End != 0 {
			next = a.readyAt
		}
	}
	delta := uint64(a.delta())
	if !a.active || delta == 0 {
		return next
	}
	var nibbles uint64
	if a.control&y8950Memory != 0 {
		if a.control&y8950Repeat != 0 || (a.mask|a.flags)&y8950End != 0 {
			return next
		}
		nibbles = uint64(max(1, int(2*a.endAddress())-int(a.nibble)))
	} else {
		if !a.pending || (a.mask|a.flags)&y8950Ready != 0 {
			return next
		}
		nibbles = 1 + uint64(a.nibble&1)
	}
	remaining := nibbles*y8950DeltaUnit - uint64(a.phase)
	samples := (remaining + delta - 1) / delta
	return min(next, tick-tick%y8950SampleTicks+samples*y8950SampleTicks)
}
