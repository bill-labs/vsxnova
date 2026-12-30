package msx

const (
	cmdNone byte = iota
	cmdSearch
	cmdLine
	cmdRectangle
)

const (
	rowNone byte = iota
	rowPixel
	rowByte
	rowYMMM
)

const (
	xferPutPixel byte = iota
	xferCopyPixel
	xferGetPixel
	xferPutByte
	xferCopyByte
	xferCopyByteYMMM
)

const (
	hookDefault byte = iota
	hookLMCM
	hookCPUWrite
)

const (
	commandTR = 0x80
	commandCE = 0x01
)

type commandRate struct {
	gaps  [3]uint16
	row   uint16
	count byte
}

var (
	rateHMMV   = commandRate{gaps: [3]uint16{48}, row: 56, count: 1}
	rateYMMM   = commandRate{gaps: [3]uint16{40, 24}, count: 2}
	rateHMMM   = commandRate{gaps: [3]uint16{64, 24}, row: 64, count: 2}
	rateLMMV   = commandRate{gaps: [3]uint16{72, 24}, row: 64, count: 2}
	rateLMMM   = commandRate{gaps: [3]uint16{64, 32, 24}, row: 64, count: 3}
	rateLine   = commandRate{gaps: [3]uint16{88, 24}, row: 32, count: 2}
	rateSearch = commandRate{gaps: [3]uint16{88}, count: 1}
)

type commandGeometry struct {
	mode                  byte
	width, height, xshift int32
	colorMask             byte
}

type commandEngine struct {
	due  uint64
	rate *commandRate

	x, xLeft, y, yLeft, sourceY, xDifference int32
	xRegister, yRegister                     byte
	hasSource, admittedByR25                 bool
	width                                    int32
	geometry, nextGeometry                   commandGeometry
	lineRemainder, lineStep                  uint32
	row, step, transfer, r44Hook, s7Hook     byte
}

var commandXShift = [11]int32{0, 0, 0, 0, 0, 0, 1, 2, 1, 0, 0}
var commandWidth = [11]int32{256, 256, 256, 256, 256, 256, 256, 512, 512, 256, 256}
var commandHeight = [11]int32{1024, 1024, 1024, 1024, 1024, 1024, 1024, 1024, 512, 512, 512}
var commandColorMask = [11]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x0f, 0x03, 0x0f, 0xff, 0xff}

func (c *commandEngine) init() {
	c.xRegister, c.yRegister = 36, 38
	c.transfer = xferPutByte
	c.r44Hook, c.s7Hook = hookDefault, hookDefault
	c.setMode(ModeBogus)
	c.geometry = c.nextGeometry
}

func (c *commandEngine) setMode(mode byte) {
	if mode >= byte(len(commandWidth)) {
		mode = ModeBogus
	}
	c.nextGeometry = commandGeometry{
		mode: mode, width: commandWidth[mode], height: commandHeight[mode],
		xshift: commandXShift[mode], colorMask: commandColorMask[mode],
	}
}

func commandX(v *VDP, register byte) int32 {
	return int32(v.Registers[register]) | int32(v.Registers[register+1]&1)<<8
}

func commandY(v *VDP, register byte) int32 {
	return int32(v.Registers[register]) | int32(v.Registers[register+1]&3)<<8
}

func writeCommandY(v *VDP, register byte, value int32) {
	v.Registers[register] = byte(value)
	v.Registers[register+1] = byte(value>>8) & 3
}

func (c *commandEngine) rowValue(v *VDP, register byte) int32 {
	return commandY(v, register) & (c.geometry.height - 1)
}

func commandCoordinate(value int32) uint32 { return uint32(value) & 0xffff }

func commandDirectionX(v *VDP) int32 {
	if v.Registers[45]&0x04 != 0 {
		return -1
	}
	return 1
}

func commandDirectionY(v *VDP) int32 {
	if v.Registers[45]&0x08 != 0 {
		return -1
	}
	return 1
}

func (c *commandEngine) point(v *VDP, x, y uint32) byte {
	switch c.geometry.mode {
	case ModeGraphic4:
		position := y<<8 + x
		value := v.VRAM[v.vramAddress(position>>1)]
		if position&1 != 0 {
			return value & 0x0f
		}
		return value >> 4
	case ModeGraphic5:
		position := y<<9 + x
		value := v.VRAM[v.vramAddress(position>>2)]
		return value >> (6 - (x&3)<<1) & 3
	case ModeGraphic6:
		position := y<<9 + x
		value := v.VRAM[v.vramAddress(position>>1)]
		if position&1 != 0 {
			return value & 0x0f
		}
		return value >> 4
	default:
		return v.VRAM[v.vramAddress(y<<8+x)]
	}
}

func (c *commandEngine) setPixel(v *VDP, x, y uint32, color byte) {
	switch c.geometry.mode {
	case ModeGraphic4:
		position := y<<8 + x
		address := v.vramAddress(position >> 1)
		if position&1 != 0 {
			v.VRAM[address] = v.VRAM[address]&0xf0 | color&0x0f
		} else {
			v.VRAM[address] = v.VRAM[address]&0x0f | color<<4
		}
	case ModeGraphic5:
		position := y<<9 + x
		address := v.vramAddress(position >> 2)
		shift := 6 - (x&3)<<1
		v.VRAM[address] = v.VRAM[address]&^byte(3<<shift) | color&3<<shift
	case ModeGraphic6:
		position := y<<9 + x
		address := v.vramAddress(position >> 1)
		if position&1 != 0 {
			v.VRAM[address] = v.VRAM[address]&0xf0 | color&0x0f
		} else {
			v.VRAM[address] = v.VRAM[address]&0x0f | color<<4
		}
	default:
		v.VRAM[v.vramAddress(y<<8+x)] = color
	}
}

func (c *commandEngine) sourcePixel(v *VDP, x, y uint32) byte {
	if v.Registers[45]&0x10 != 0 {
		return 0xff
	}
	return c.point(v, x, y)
}

func (c *commandEngine) destinationPixel(v *VDP, x, y uint32) byte {
	if v.Registers[45]&0x20 != 0 {
		return 0xff
	}
	return c.point(v, x, y)
}

func (c *commandEngine) destinationSet(v *VDP, color byte) {
	if v.Registers[45]&0x20 == 0 {
		c.setPixel(v, commandCoordinate(c.x), commandCoordinate(c.y), color)
	}
}

func (c *commandEngine) combine(v *VDP, source byte) {
	// Logical commands test the mode's pixel colour, not the full CLR byte.
	source &= c.geometry.colorMask
	destination := c.destinationPixel(v, commandCoordinate(c.x), commandCoordinate(c.y))
	var result byte
	write := true
	switch v.Registers[46] & 0x0f {
	case 0:
		result = source
	case 1:
		result = source & destination
	case 2:
		result = source | destination
	case 3:
		result = source ^ destination
	case 4:
		result = ^source & c.geometry.colorMask
	case 8:
		if source == 0 {
			result = destination
		} else {
			result = source
		}
	case 9:
		if source == 0 {
			result = destination
		} else {
			result = source & destination
		}
	case 10:
		if source == 0 {
			result = destination
		} else {
			result = source | destination
		}
	case 11:
		if source == 0 {
			result = destination
		} else {
			result = source ^ destination
		}
	case 12:
		if source == 0 {
			result = destination
		} else {
			result = ^source & c.geometry.colorMask
		}
	default:
		write = false
	}
	if write {
		c.destinationSet(v, result)
	}
}

func (c *commandEngine) charge(v *VDP, newRow bool) {
	if c.rate == nil {
		return
	}
	for i := byte(0); i < c.rate.count; i++ {
		extra := uint64(0)
		if i == 0 && newRow {
			extra = uint64(c.rate.row)
		}
		c.due = v.commandSlot(c.due + uint64(c.rate.gaps[i]) + extra)
	}
}

func (c *commandEngine) slotTaken(v *VDP, slot uint64) {
	if v.Status[2]&commandCE != 0 && c.rate != nil && c.due == slot {
		c.due = v.commandSlot(slot + 1)
	}
}

func (c *commandEngine) finish(v *VDP) {
	c.r44Hook, c.s7Hook = hookDefault, hookDefault
	c.step = cmdNone
	v.Status[2] &^= commandCE
	v.Registers[46] &= 0x0f
}

func (c *commandEngine) startSearch(v *VDP) {
	c.yRegister = 34
	c.x = commandX(v, 32)
	c.y = c.rowValue(v, 34)
	c.rate = &rateSearch
	// BD remains pending until S9 is read, even across a subsequent search.
	c.step = cmdSearch
}

func (c *commandEngine) stepSearch(v *VDP) bool {
	color := v.Registers[44] & c.geometry.colorMask
	if c.x < 0 || c.x >= c.geometry.width {
		v.Status[8] = byte(c.x)
		v.Status[9] = byte(c.x >> 8 & 1)
		c.finish(v)
		return false
	}
	got := c.sourcePixel(v, commandCoordinate(c.x), commandCoordinate(c.y))
	match := got == color
	if v.Registers[45]&0x02 != 0 {
		match = !match
	}
	if match {
		v.Status[2] |= 0x10
		v.Status[8] = byte(c.x)
		v.Status[9] = byte(c.x >> 8 & 1)
		c.finish(v)
		return false
	}
	c.x += commandDirectionX(v)
	c.charge(v, false)
	return true
}

func (c *commandEngine) lineCarry(nx, ny int32) bool {
	c.lineRemainder += uint32(ny)
	if c.lineRemainder < uint32(nx) {
		return false
	}
	for {
		c.lineRemainder -= uint32(nx)
		if c.lineRemainder < uint32(nx) {
			break
		}
	}
	return true
}

func (c *commandEngine) startLine(v *VDP) {
	c.yRegister = 38
	c.x = commandX(v, 36)
	c.y = c.rowValue(v, 38)
	c.lineRemainder = uint32(commandY(v, 40) >> 1)
	c.lineStep = 0
	c.rate = &rateLine
	c.step = cmdLine
}

func (c *commandEngine) stepLine(v *VDP) bool {
	nx, ny := commandY(v, 40), commandY(v, 42)
	if c.x < 0 || c.x >= c.geometry.width || c.y < 0 {
		c.finish(v)
		return false
	}
	c.combine(v, v.Registers[44])
	c.lineStep++
	if c.lineStep > uint32(nx) {
		c.finish(v)
		return false
	}
	minor := false
	if v.Registers[45]&0x01 != 0 {
		c.y += commandDirectionY(v)
		minor = c.lineCarry(nx, ny)
		if minor {
			c.x += commandDirectionX(v)
		}
	} else {
		c.x += commandDirectionX(v)
		minor = c.lineCarry(nx, ny)
		if minor {
			c.y += commandDirectionY(v)
		}
	}
	c.charge(v, minor)
	return true
}

func (c *commandEngine) rowPixel(v *VDP) {
	count := commandY(v, 40)
	c.x = commandX(v, c.xRegister)
	if count == 0 {
		c.xLeft = 1024
	} else {
		c.xLeft = count
	}
	if c.hasSource {
		c.xDifference = commandX(v, 32) - commandX(v, 36)
	}
}

func (c *commandEngine) rowByte(v *VDP) {
	count := commandY(v, 40)
	bytes := count >> c.geometry.xshift
	if bytes == 0 && count != 0 {
		bytes = c.width
	}
	c.x = commandX(v, c.xRegister) >> c.geometry.xshift
	if bytes == 0 {
		c.xLeft = 1024
	} else {
		c.xLeft = bytes
	}
	if c.hasSource {
		c.xDifference = commandX(v, 32)>>c.geometry.xshift - commandX(v, 36)>>c.geometry.xshift
	}
}

func (c *commandEngine) rowYMMM(v *VDP) {
	c.x = commandX(v, 36) >> c.geometry.xshift
	c.xLeft = c.width
}

func (c *commandEngine) beginRow(v *VDP) {
	switch c.row {
	case rowPixel:
		c.rowPixel(v)
	case rowByte:
		c.rowByte(v)
	case rowYMMM:
		c.rowYMMM(v)
	}
}

func (c *commandEngine) beginRectangle(v *VDP, xRegister, yRegister, row byte) {
	c.xRegister, c.yRegister = xRegister, yRegister
	count := commandY(v, 42)
	if count == 0 {
		c.yLeft = 1024
	} else {
		c.yLeft = count
	}
	c.y = c.rowValue(v, yRegister)
	c.sourceY = c.rowValue(v, 34)
	c.xDifference = 0
	c.row = row
	c.beginRow(v)
	c.step = cmdRectangle
}

func (c *commandEngine) byteAddress(x, y int32) uint32 {
	return uint32(y*c.width + x)
}

func (c *commandEngine) putByte(v *VDP, address uint32, value byte) {
	if v.Registers[45]&0x20 == 0 {
		v.VRAM[v.vramAddress(address)] = value
	}
}

func (c *commandEngine) transferOne(v *VDP) {
	switch c.transfer {
	case xferPutPixel:
		c.combine(v, v.Registers[44])
	case xferCopyPixel:
		value := c.sourcePixel(v, commandCoordinate(c.x+c.xDifference), commandCoordinate(c.sourceY))
		c.combine(v, value)
	case xferGetPixel:
		v.Status[7] = c.sourcePixel(v, commandCoordinate(c.x), commandCoordinate(c.y))
		v.Status[2] |= commandTR
	case xferPutByte:
		c.putByte(v, c.byteAddress(c.x, c.y), v.Registers[44])
	case xferCopyByte:
		value := byte(0xff)
		if v.Registers[45]&0x10 == 0 {
			value = v.VRAM[v.vramAddress(c.byteAddress(c.x+c.xDifference, c.sourceY))]
		}
		c.putByte(v, c.byteAddress(c.x, c.y), value)
	case xferCopyByteYMMM:
		value := v.VRAM[v.vramAddress(c.byteAddress(c.x, c.sourceY))]
		c.putByte(v, c.byteAddress(c.x, c.y), value)
	}
}

func (c *commandEngine) inRow() bool {
	if c.x < 0 || c.x >= c.width {
		return false
	}
	if c.hasSource {
		sourceX := c.x + c.xDifference
		return sourceX >= 0 && sourceX < c.width
	}
	return true
}

func (c *commandEngine) stepRectangle(v *VDP) bool {
	if c.yLeft <= 0 {
		c.finish(v)
		return false
	}
	if c.xLeft > 0 {
		c.transferOne(v)
		c.xLeft--
		c.x += commandDirectionX(v)
		if c.xLeft > 0 && c.inRow() {
			c.charge(v, false)
			return true
		}
	}
	// Commit each completed row so a new command can reuse the parameters after STOP.
	direction := commandDirectionY(v)
	c.yLeft--
	c.y += direction
	writeCommandY(v, c.yRegister, commandY(v, c.yRegister)+direction)
	writeCommandY(v, 42, c.yLeft)
	if c.hasSource {
		c.sourceY = (c.sourceY + direction) & (c.geometry.height - 1)
		writeCommandY(v, 34, commandY(v, 34)+direction)
	}
	if c.yLeft == 0 || c.y < 0 {
		c.finish(v)
		return false
	}
	c.y &= c.geometry.height - 1
	c.beginRow(v)
	c.charge(v, true)
	return true
}

func (c *commandEngine) startRectangle(v *VDP, command byte) {
	switch command {
	case 8: // LMMV
		c.width, c.hasSource, c.rate, c.transfer = c.geometry.width, false, &rateLMMV, xferPutPixel
		c.beginRectangle(v, 36, 38, rowPixel)
	case 9: // LMMM
		c.width, c.hasSource, c.rate, c.transfer = c.geometry.width, true, &rateLMMM, xferCopyPixel
		c.beginRectangle(v, 36, 38, rowPixel)
	case 10: // LMCM
		c.width, c.hasSource, c.rate, c.transfer = c.geometry.width, false, nil, xferGetPixel
		c.beginRectangle(v, 32, 34, rowPixel)
		c.step = cmdNone
		c.r44Hook, c.s7Hook = hookLMCM, hookLMCM
		c.stepRectangle(v)
	case 11: // LMMC
		c.width, c.transfer = c.geometry.width, xferPutPixel
		c.startCPUWrite(v, rowPixel)
	case 12: // HMMV
		c.width, c.hasSource, c.rate, c.transfer = c.geometry.width>>c.geometry.xshift, false, &rateHMMV, xferPutByte
		c.beginRectangle(v, 36, 38, rowByte)
	case 13: // HMMM
		c.width, c.hasSource, c.rate, c.transfer = c.geometry.width>>c.geometry.xshift, true, &rateHMMM, xferCopyByte
		c.beginRectangle(v, 36, 38, rowByte)
	case 14: // YMMM
		c.width, c.hasSource, c.rate, c.transfer = c.geometry.width>>c.geometry.xshift, true, &rateYMMM, xferCopyByteYMMM
		c.beginRectangle(v, 36, 38, rowYMMM)
	case 15: // HMMC
		c.width, c.transfer = c.geometry.width>>c.geometry.xshift, xferPutByte
		c.startCPUWrite(v, rowByte)
	}
}

func (c *commandEngine) startCPUWrite(v *VDP, row byte) {
	c.hasSource, c.rate = false, nil
	c.beginRectangle(v, 36, 38, row)
	c.step = cmdNone
	c.r44Hook = hookCPUWrite
	if v.Status[2]&commandTR == 0 {
		v.Status[7] = v.Registers[44]
		c.stepRectangle(v)
		v.Status[2] |= commandTR
	}
}

func (c *commandEngine) start(v *VDP, tick uint64, value byte) {
	c.admittedByR25 = v.Mode < ModeGraphic4
	if c.admittedByR25 && v.Registers[25]&0x40 == 0 {
		return
	}
	c.geometry = c.nextGeometry
	c.r44Hook, c.s7Hook = hookDefault, hookDefault
	c.row, c.step = rowNone, cmdNone
	c.rate = nil
	c.due = vdpCycle(tick)
	v.Status[2] |= commandCE

	command := value >> 4
	switch command {
	case 0, 1, 2, 3:
		c.finish(v)
	case 4:
		v.Status[7] = c.sourcePixel(v, commandCoordinate(commandX(v, 32)), commandCoordinate(c.rowValue(v, 34)))
		c.finish(v)
	case 5:
		c.x, c.y = commandX(v, 36), c.rowValue(v, 38)
		c.combine(v, v.Registers[44])
		c.finish(v)
	case 6:
		c.startSearch(v)
	case 7:
		c.startLine(v)
	default:
		c.startRectangle(v, command)
	}
	c.charge(v, c.row != rowNone)
}

func (c *commandEngine) run(v *VDP, tick uint64) {
	if v.Status[2]&commandCE == 0 || c.step == cmdNone {
		return
	}
	now := vdpCycle(tick)
	for c.due <= now {
		if c.step != cmdSearch && c.transfer != xferGetPixel {
			v.renderCheck(cycleTicks(c.due))
		}
		var more bool
		switch c.step {
		case cmdSearch:
			more = c.stepSearch(v)
		case cmdLine:
			more = c.stepLine(v)
		case cmdRectangle:
			more = c.stepRectangle(v)
		}
		if !more {
			return
		}
	}
}

func (c *commandEngine) r44Written(v *VDP) {
	// Accessing CLR acknowledges the transfer-ready latch even after CE clears.
	v.Status[2] &^= commandTR
	v.Status[7] = v.Registers[44]
	switch c.r44Hook {
	case hookLMCM:
		c.stepRectangle(v)
	case hookCPUWrite:
		c.stepRectangle(v)
		v.Status[2] |= commandTR
	}
}

func (c *commandEngine) s7Read(v *VDP) {
	v.Status[2] &^= commandTR
	if c.s7Hook == hookLMCM {
		c.stepRectangle(v)
	}
}

func (c *commandEngine) permissionWritten(v *VDP) {
	if v.Status[2]&commandCE != 0 && c.admittedByR25 && v.Registers[25]&0x40 == 0 {
		c.finish(v)
	}
}

func (c *commandEngine) registerWritten(v *VDP, register byte) {
	if v.Status[2]&commandCE == 0 {
		return
	}
	switch register {
	case 34, 35:
		if c.yRegister == 34 {
			c.y = c.rowValue(v, 34)
		} else if c.hasSource {
			c.sourceY = c.rowValue(v, 34)
		}
	case 38, 39:
		if c.yRegister == 38 {
			c.y = c.rowValue(v, 38)
		}
	case 42, 43:
		if c.row != rowNone {
			count := commandY(v, 42)
			if count == 0 {
				c.yLeft = 1024
			} else {
				c.yLeft = count
			}
		}
	}
}

func (v *VDP) CommandBusy() bool { return v.Status[2]&commandCE != 0 }
