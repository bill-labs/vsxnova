package msx

const (
	gfxVRAMSize = 512 * 1024
	gfxVRAMMask = gfxVRAMSize - 1
	gfxNever    = ^uint64(0)

	gfxDisplayEnable = 0x80
	gfxVerticalIRQ   = 1
	gfxHorizontalIRQ = 2
	gfxCommandIRQ    = 4

	gfxHighScan    = 1
	gfxInterlace   = 2
	gfxDoubleLines = 4
	gfxPAL         = 8
	gfxShortLine   = 0x10
	gfxExtraLine   = 0x20
	gfx480Lines    = 0x40

	// Subticks make both XTAL1 (3/8 of master) and the 25.175 MHz B6
	// pixel clock integral. A B6 dot takes 25200/11077 master ticks.
	gfxBeamUnit = 3 * 11 * 1007
	gfxB6Dot    = gfxBeamUnit * MasterClockNumerator / (MasterClockDenominator * 25_175_000)
)

type gfxMode byte

const (
	gfxModeP1 gfxMode = iota
	gfxModeP2
	gfxModeBitmap
	gfxModeStandby
)

// V9990 is the Graphics9000 VDP. Its beam and command deadlines use the
// machine's master clock independently of the built-in VDP.
type V9990 struct {
	vram                                       *[gfxVRAMSize]byte
	reg                                        [64]byte
	palette                                    [256]byte
	index, system, pending                     byte
	readBuffer, pointHigh, fcWrites            byte
	writeAddress, readAddress                  int
	command                                    gfxCommand
	borderFound                                bool
	fieldStart, fieldEnd, vertical, horizontal uint64
	linePeriod, horizontalDisplay              uint64
	fieldPhase, nextFieldPhase                 uint64
	top, displayLines                          int
	adjustX, adjustY                           int
	horizontalAdjust                           int64
	interlaced, odd                            bool
	output, visible, rendering                 bool
	dirty                                      bool
	outputChanged                              uint64
	surface                                    gfxSurface
	raster                                     gfxRaster
	patternScroll                              [2]gfxPatternScroll
}

func newV9990() *V9990 {
	return newV9990WithVRAM(nil)
}

func newV9990WithVRAM(vram *[gfxVRAMSize]byte) *V9990 {
	if vram == nil {
		vram = new([gfxVRAMSize]byte)
	}
	v := &V9990{vram: vram}
	v.reset(0)
	return v
}

func (m *Machine) installGFX9000(vram *[gfxVRAMSize]byte) {
	m.GFX9000 = newV9990WithVRAM(vram)
	const biosResetFetch = 0x183
	if !m.Memory.ArmROMTrap(ROMBIOS, 0, biosResetFetch) {
		return
	}
	m.Traps.RegisterFetch(biosResetFetch, func(m *Machine, _ TrapCall) TrapDisposition {
		// A software reboot enters the BIOS RESET vector without toggling the
		// physical reset line. Reset the expansion as part of that reboot so
		// its old display and IRQ cannot outlive the guest that configured it.
		if now := m.MasterTicks(); now != 0 {
			v := m.GFX9000
			v.system = 0
			v.reset(now)
			m.updateInterruptLine()
		}

		return m.ContinueROMInstruction(ROMBIOS, biosResetFetch)
	})
}

func (v *V9990) reset(tick uint64) {
	v.reg = [64]byte{}
	v.index, v.pending = 0, 0
	v.readBuffer, v.pointHigh, v.fcWrites = 0, 0, 0
	v.writeAddress, v.readAddress = 0, 0
	v.command = gfxCommand{}
	v.borderFound, v.interlaced, v.odd = false, false, false
	v.output, v.visible = false, false
	v.dirty = true
	v.surface.refreshOtherField = false
	v.outputChanged = tick
	v.startField(tick, 0)
	if v.rendering {
		v.present()
		v.raster.row = 0
		v.dirty = false
	}
}

func (v *V9990) updateOutput(tick uint64) {
	if enabled := v.reg[8]&gfxDisplayEnable != 0 && v.mode() != gfxModeStandby; enabled != v.output {
		v.output, v.outputChanged = enabled, tick
	}
}

// ActiveDisplay reports guest video output latched at a complete field. A
// temporary blank between field boundaries does not switch video sources.
func (v *V9990) ActiveDisplay() bool { return v.visible }

func gfxDisplayAdjust(nibble byte) int {
	steps := int(nibble & 15)
	if steps >= 8 {
		steps -= 16
	}
	return -steps // Positive register values move the picture left or up.
}

func (v *V9990) startField(tick, phase uint64) {
	scan := v.reg[7]
	highScan := v.highScan()
	interlaced := !highScan && scan&gfxInterlace != 0
	v.dirty = v.dirty || interlaced != v.interlaced
	v.odd = interlaced && v.interlaced && !v.odd
	v.interlaced = interlaced
	_, height := v.fieldSize()
	v.displayLines = height
	v.fieldStart = tick
	v.fieldPhase = phase
	v.raster.row = 0
	adjustX, adjustY := gfxDisplayAdjust(v.reg[16]), gfxDisplayAdjust(v.reg[16]>>4)
	v.dirty = v.dirty || adjustX != v.adjustX || adjustY != v.adjustY
	v.adjustX, v.adjustY = adjustX, adjustY
	// An ADJH step spans four XTAL1 clocks or four MCKIN clocks.
	adjustPeriod := uint64(gfxBeamUnit * 32 / 3)
	if v.system&1 != 0 {
		adjustPeriod = 16 * gfxBeamUnit
	}

	var halfLines uint64
	if highScan {
		if scan&gfx480Lines == 0 {
			// B5 uses XTAL1, with 640 display dots out of 848.
			const dot = gfxBeamUnit * 8 / 3
			v.linePeriod, v.horizontalDisplay = 848*dot, 640*dot
			v.top, halfLines = 25, 2*440
		} else {
			// B6 uses the 25.175 MHz dot clock, with 640 of 800 dots.
			v.linePeriod, v.horizontalDisplay = 800*gfxB6Dot, 640*gfxB6Dot
			v.top, halfLines = 33, 2*525
			adjustPeriod = 4 * gfxB6Dot
		}
	} else {
		lineTicks := uint64(3648)
		if scan&gfxShortLine != 0 {
			lineTicks = 3640
		}
		v.linePeriod, v.horizontalDisplay = lineTicks*gfxBeamUnit, (lineTicks*4/5)*gfxBeamUnit
		halfLines = 2 * 262
		switch {
		case scan&gfxPAL != 0 && interlaced:
			halfLines = 625
		case scan&gfxPAL != 0:
			halfLines = 2 * 313
		case interlaced:
			halfLines = 525
		case scan&gfxExtraLine != 0:
			halfLines = 2 * 263
		}
		v.top = (int((halfLines+1)/2) - height) / 2
	}
	v.top += v.adjustY
	v.horizontalAdjust = int64(v.adjustX) * int64(adjustPeriod)
	period := halfLines * v.linePeriod / 2
	v.fieldEnd = v.beamTick(period)
	v.nextFieldPhase = (phase + gfxBeamUnit - period%gfxBeamUnit) % gfxBeamUnit
	v.vertical = v.lineStart(v.top + v.displayLines)
	v.scheduleHorizontal(tick)
}

// Convert a beam offset to the first whole master tick at or after it.
func (v *V9990) beamTick(offset uint64) uint64 {
	return v.fieldStart + (offset+gfxBeamUnit-1-v.fieldPhase)/gfxBeamUnit
}

func (v *V9990) lineStart(line int) uint64 {
	return v.beamTick(uint64(line) * v.linePeriod)
}

func (v *V9990) activeLineStart(line int) uint64 {
	return v.beamTick(uint64(int64(line)*int64(v.linePeriod) + v.horizontalAdjust))
}

func (v *V9990) beamElapsed(tick uint64) uint64 {
	return (tick-v.fieldStart)*gfxBeamUnit + v.fieldPhase
}

func (v *V9990) scheduleHorizontal(tick uint64) {
	position := int64(v.reg[12]&15) * 64 * gfxBeamUnit
	// XTAL1 is 3/8 of the machine clock and MCKIN is 1/4 of it.
	position = position * 8 / 3
	if v.system&1 != 0 {
		position = int64(v.reg[12]&15) * 256 * gfxBeamUnit
	}
	period := int64(v.linePeriod)
	v.horizontal = gfxNever
	if position >= period {
		return
	}
	position += v.horizontalAdjust
	line := int64(v.top + v.word(10, 0x3ff))
	if v.reg[11]&0x80 != 0 {
		position = (position + period) % period
		line = int64(v.beamElapsed(tick) / v.linePeriod)
		if v.beamTick(uint64(line*period+position)) < tick {
			line++
		}
	}
	when := v.beamTick(uint64(line*period + position))
	if when >= tick && when < v.fieldEnd {
		v.horizontal = when
	}
}

func (v *V9990) nextEvent() uint64 {
	if v.system&2 != 0 {
		return gfxNever
	}
	return min(v.fieldEnd, v.vertical, v.horizontal, v.command.deadline())
}

func (v *V9990) advance(tick uint64) {
	for next := v.nextEvent(); next != gfxNever && next <= tick; next = v.nextEvent() {
		v.advanceFill(next)
		if next == v.command.deadline() {
			v.syncRaster(next)
			v.executeCommand()
		}
		if next == v.vertical {
			v.pending |= gfxVerticalIRQ
			v.vertical = gfxNever
		}
		if next == v.horizontal {
			v.pending |= gfxHorizontalIRQ
			v.horizontal = gfxNever
			if v.reg[11]&0x80 != 0 {
				v.scheduleHorizontal(next + 1)
			}
		}
		if next == v.fieldEnd {
			if v.outputChanged <= v.fieldStart {
				v.visible = v.output
			}
			if v.rendering && (v.dirty || v.surface.refreshOtherField) {
				// A mutation after some rows were drawn also affects the next field.
				redraw := v.raster.row != 0
				v.present()
				v.surface.refreshOtherField = v.dirty && v.doubleHeight()
				v.dirty = redraw
			}
			v.startField(next, v.nextFieldPhase)
		}
	}
	v.advanceFill(tick)
}

func (v *V9990) interrupted() bool { return v.system&2 == 0 && v.pending&v.reg[9]&7 != 0 }

func (v *V9990) status(tick uint64) byte {
	status := (v.system & 1) << 2
	if v.system&2 != 0 {
		return status
	}
	// Beam status is meaningful even when output is blanked.
	delta := v.beamElapsed(tick)
	line, column := int(delta/v.linePeriod), delta%v.linePeriod
	if line < v.top || line >= v.top+v.displayLines {
		status |= 0x40
	}
	if v.horizontalAdjust != 0 {
		column = uint64((int64(column) - v.horizontalAdjust + int64(v.linePeriod)) % int64(v.linePeriod))
	}
	if column >= v.horizontalDisplay {
		status |= 0x20
	}
	if v.borderFound {
		status |= 0x10
	}
	if v.odd {
		status |= 2
	}
	if v.command.op != 0 {
		status |= 1
	}
	if v.command.stream() {
		status |= 0x80
	}
	return status
}

func (v *V9990) word(reg byte, mask int) int {
	return (int(v.reg[reg]) | int(v.reg[reg+1])<<8) & mask
}

func (v *V9990) linear(reg byte) int {
	return int(v.reg[reg]) | int(v.reg[reg+2])<<8 | int(v.reg[reg+3]&7)<<16
}

func (v *V9990) advancePalette() {
	pointer := v.reg[14]
	if pointer&3 >= 2 {
		pointer |= 3
	}
	v.reg[14] = pointer + 1
}

// readAddress points to the byte that will be fetched next into the latch.
func (v *V9990) prefetchVRAM() {
	v.readBuffer = v.vram[v.physical(v.readAddress)]
	if v.reg[5]&0x80 == 0 {
		v.readAddress = (v.readAddress + 1) & gfxVRAMMask
	}
}

func (v *V9990) in(tick uint64, port byte) byte {
	v.advance(tick)
	switch port {
	case 0:
		data := v.readBuffer
		v.prefetchVRAM()
		return data
	case 1:
		data := v.palette[v.reg[14]]
		if v.reg[13]&0x10 == 0 {
			v.advancePalette()
		}
		return data
	case 2:
		return v.readCommandData()
	case 3:
		index := v.index & 63
		if v.index&0x40 == 0 {
			v.index = v.index&0xc0 | (index+1)&63
		}
		if v.mode() == gfxModeP1 && (index == 53 || index == 54) {
			// In P1 the border coordinate registers expose the live SX pointer.
			return byte(v.word(32, 0x7ff) >> (8 * (index - 53)))
		}
		// Only registers with read access drive the bus. The other reads see FF.
		if index >= 6 && index <= 12 || index >= 15 && index <= 27 || index == 53 || index == 54 {
			return v.reg[index]
		}
	case 5:
		return v.status(tick)
	case 6:
		return v.pending
	}
	return 0xff
}

func (v *V9990) out(tick uint64, port, value byte) {
	v.advance(tick)
	if port == 7 {
		old := v.system
		width, height := v.fieldSize()
		v.system = value & 3
		if newWidth, newHeight := v.fieldSize(); width != newWidth || height != newHeight {
			v.raster.row = 0
		}
		v.dirty = v.dirty || old != v.system
		if value&2 != 0 || old&2 != 0 {
			v.reset(tick)
		}
		return
	}
	if v.system&2 != 0 {
		return
	}
	switch port {
	case 0:
		address := v.physical(v.writeAddress)
		if v.vram[address] != value {
			v.syncRaster(tick)
			v.storeVRAM(address, value)
		}
		if v.reg[2]&0x80 == 0 {
			v.writeAddress = (v.writeAddress + 1) & gfxVRAMMask
		}
	case 1:
		ptr := v.reg[14]
		mask := byte(0x1f)
		if ptr&3 == 0 {
			mask |= 0x80
		}
		value &= mask
		if v.palette[ptr] != value {
			v.syncRaster(tick)
			v.dirty = true
			v.palette[ptr] = value
		}
		v.advancePalette()
	case 2:
		if v.command.op == gfxLMMC || v.command.op == gfxCMMC {
			v.syncRaster(tick)
		}
		v.writeCommandData(value)
	case 3:
		index := v.index & 63
		v.writeRegister(tick, index, value)
		if v.index&0x80 == 0 {
			v.index = v.index&0xc0 | (index+1)&63
		}
	case 4:
		v.index = value
	case 6:
		v.pending &^= value & 7
	}
}

func (v *V9990) writeRegister(tick uint64, index, value byte) {
	if index >= 53 || index >= 29 && index < 32 {
		return
	}
	old := v.reg[index]
	visualChange := old != value && (index >= 6 && index <= 8 || index == 13 || index == 15 || index >= 17 && index <= 28)
	verticalScroll := v.patternMode() && (index == 17 || v.mode() == gfxModeP1 && index == 21)
	if visualChange || verticalScroll {
		v.syncRaster(tick)
		if verticalScroll && v.raster.row > 0 {
			v.patternScroll[(index-17)/4].restart(value)
			visualChange = true
		}
		v.dirty = v.dirty || visualChange
	}
	if index == 6 || index == 7 {
		width, height := v.fieldSize()
		mode, double := v.mode(), v.doubleHeight()
		v.reg[index] = value
		newWidth, newHeight := v.fieldSize()
		if mode != v.mode() || width != newWidth || height != newHeight || double != v.doubleHeight() {
			v.raster.row = 0
		}
	} else {
		v.reg[index] = value
	}
	switch index {
	case 0, 1, 2:
		v.writeAddress = v.word(0, 0xffff) | int(v.reg[2]&7)<<16
	case 3, 4, 5:
		v.readAddress = v.word(3, 0xffff) | int(v.reg[5]&7)<<16
		if index == 5 {
			v.prefetchVRAM()
		}
	case 6:
		v.updateOutput(tick)
	case 8:
		v.updateOutput(tick)
	case 10, 11, 12:
		v.scheduleHorizontal(tick + 1)
	case 48, 49:
		if v.mode() == gfxModeP1 && v.borderFound {
			// The P1 hardware probe wrote both FC bytes before checking BD.
			v.fcWrites |= 1 << (index - 48)
			if v.fcWrites == 3 {
				v.borderFound = false
				v.fcWrites = 0
			}
		}
	case 52:
		v.startCommand(tick, value)
	}
}

func (v *V9990) storeVRAM(address int, value byte) {
	if v.vram[address] != value {
		v.vram[address] = value
		v.dirty = true
	}
}

func (v *V9990) mode() gfxMode { return gfxMode(v.reg[6] >> 6) }

func (v *V9990) patternMode() bool { return v.mode() < gfxModeBitmap }

func (v *V9990) physical(address int) int {
	return v.mode().physical(address)
}

func (mode gfxMode) physical(address int) int {
	switch mode {
	case gfxModeP1:
		return gfxP1Address(address)
	case gfxModeP2:
		return gfxP2Address(address)
	}
	return address & gfxVRAMMask
}
