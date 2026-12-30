package msx

const VRAMSize = 0x20000

const (
	ModeText1 = iota
	ModeText2
	ModeMulti
	ModeGraphic1
	ModeGraphic2
	ModeGraphic3
	ModeGraphic4
	ModeGraphic5
	ModeGraphic6
	ModeGraphic7
	ModeBogus
)

const (
	valueLatched uint32 = 1 << iota
	paletteLatched
	blinkOn
	longAddress
)

var level3 = [8]byte{0, 36, 72, 109, 145, 182, 218, 255}

var initialPalette = [48]byte{
	0, 0, 0, 0, 0, 0, 1, 6, 1, 3, 7, 3,
	1, 1, 7, 2, 3, 7, 5, 1, 1, 2, 6, 7,
	7, 1, 1, 7, 3, 3, 6, 6, 1, 6, 6, 4,
	1, 4, 1, 6, 2, 5, 5, 5, 5, 7, 7, 7,
}

var registerMask = [64]byte{
	0x7e, 0x7f, 0x7f, 0xff, 0x3f, 0xff, 0x3f, 0xff,
	0xfb, 0xbf, 0x07, 0x03, 0xff, 0xff, 0x07, 0x0f,
	0x0f, 0xbf, 0xff, 0xff, 0x3f, 0x3f, 0x3f, 0xff,
	0x00, 0x7f, 0x3f, 0x07, 0x00, 0x00, 0x00, 0x00,
	0xff, 0x01, 0xff, 0x03, 0xff, 0x01, 0xff, 0x03,
	0xff, 0x03, 0xff, 0x03, 0xff, 0xff, 0xff, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
}

var modeOfBase = [32]byte{
	ModeGraphic1, ModeText1, ModeMulti, ModeBogus,
	ModeGraphic2, ModeBogus, ModeBogus, ModeBogus,
	ModeGraphic3, ModeText2, ModeBogus, ModeBogus,
	ModeGraphic4, ModeBogus, ModeBogus, ModeBogus,
	ModeGraphic5, ModeBogus, ModeBogus, ModeBogus,
	ModeGraphic6, ModeBogus, ModeBogus, ModeBogus,
	ModeBogus, ModeBogus, ModeBogus, ModeBogus,
	ModeGraphic7, ModeBogus, ModeBogus, ModeBogus,
}

type vdpRAM struct {
	VRAM [VRAMSize]byte
}

// VDP is the machine-visible half of the V9938. Rendering and the command
// engine consume this state but cannot bypass its port, timing or VRAM wiring.
type VDP struct {
	*vdpRAM

	Registers [64]byte
	Status    [16]byte
	Palette   [16]uint32

	vmptr      uint32
	flags      uint32
	data       byte
	cpuData    byte
	cpuSlot    uint64
	cpuOverrun uint32

	Mode      byte
	TextTimed bool
	addrLow   [256]uint32
	addrHigh  [512]uint32
	command   commandEngine
	sprites   vdpSprites
	display   *vdpDisplay

	vdpTiming
}

func NewVDP() *VDP {
	return newVDP(nil)
}

func newVDP(vram *vdpRAM) *VDP {
	if vram == nil {
		vram = &vdpRAM{}
	}
	v := &VDP{vdpRAM: vram}
	v.Registers[21] = 0x3b
	v.Registers[22] = 0x05
	v.Status[1] = 0x04 // V9958 identity, as in xzx2026's audited implementation.
	for i, j := 0, 0; i < len(v.Palette); i, j = i+1, j+3 {
		v.Palette[i] = RGB3(initialPalette[j], initialPalette[j+1], initialPalette[j+2])
	}
	v.initTiming()
	v.command.init()
	v.checkMode()
	v.latchField()
	v.lastRenderedLine = v.rasterLine(0, 0) - 1
	return v
}

func RGB3(r, g, b byte) uint32 {
	return uint32(level3[r&7])<<16 | uint32(level3[g&7])<<8 | uint32(level3[b&7])
}

var directPixelColours = func() (table [256]uint32) {
	blue := [4]byte{0, 2, 4, 7}
	for i := range table {
		value := byte(i)
		table[i] = RGB3((value>>2)&7, (value>>5)&7, blue[value&3])
	}
	return
}()

func DirectRGB(value byte) uint32 { return directPixelColours[value] }

func physicalVRAMAddress(address uint32, planar, fullVRAM bool) uint32 {
	if planar {
		address = address>>1 | (address&1)<<16
	}
	if !fullVRAM {
		i := address & 0x7fff
		address = 1 | (i&0x007f)<<1 | (i&0x7fc0)<<2
	}
	return address & (VRAMSize - 1)
}

func (v *VDP) rebuildWiring() {
	planar := v.Mode == ModeGraphic6 || v.Mode == ModeGraphic7
	fullVRAM := v.Registers[8]&0x08 != 0
	for i := range v.addrLow {
		v.addrLow[i] = physicalVRAMAddress(uint32(i), planar, fullVRAM)
	}
	for i := range v.addrHigh {
		v.addrHigh[i] = physicalVRAMAddress(uint32(i)<<8, planar, fullVRAM)
	}
}

func (v *VDP) vramAddress(address uint32) uint32 {
	return v.addrLow[address&0xff] | v.addrHigh[(address>>8)&0x1ff]
}

func textTiming(base byte) bool { return base == 0x01 || base == 0x05 || base == 0x09 }

func (v *VDP) checkMode() {
	base := (v.Registers[0]&0x0e)<<1 |
		(v.Registers[1]&0x08)>>2 |
		(v.Registers[1]&0x10)>>4
	v.Mode = modeOfBase[base]
	v.TextTimed = textTiming(base)
	if v.Mode == ModeText1 || v.Mode == ModeMulti ||
		v.Mode == ModeGraphic1 || v.Mode == ModeGraphic2 {
		v.flags &^= longAddress
	} else {
		v.flags |= longAddress
	}
	v.rebuildWiring()
	v.setHorizontalTiming()
	if v.Mode != ModeBogus {
		v.command.setMode(v.Mode)
	}
}

func (v *VDP) cpuAddress() uint32 {
	return uint32(v.Registers[14]&7)<<14 | v.vmptr
}

func (v *VDP) incrementAddress() {
	v.vmptr = (v.vmptr + 1) & 0x3fff
	if v.vmptr == 0 && v.flags&longAddress != 0 {
		v.Registers[14] = (v.Registers[14] + 1) & 7
	}
}

func (v *VDP) cpuRead(tick uint64) {
	v.cpuAccess(tick)
	if v.Registers[45]&0x40 != 0 {
		v.cpuData = 0xff
	} else {
		v.cpuData = v.VRAM[v.vramAddress(v.cpuAddress())]
	}
	v.incrementAddress()
}

func (v *VDP) cpuWrite(tick uint64, value byte) {
	v.renderCheck(tick)
	v.cpuAccess(tick)
	v.cpuData = value
	if v.Registers[45]&0x40 == 0 {
		v.VRAM[v.vramAddress(v.cpuAddress())] = value
	}
	v.incrementAddress()
}

// ReadData implements IN 98h, including the VDP's one-byte read-ahead.
func (v *VDP) ReadData(tick uint64) byte {
	v.command.run(v, tick)
	v.flags &^= valueLatched
	value := v.cpuData
	v.cpuRead(tick)
	return value
}

// WriteData implements OUT 98h. A data access aborts only the control pair.
func (v *VDP) WriteData(tick uint64, value byte) {
	v.command.run(v, tick)
	v.flags &^= valueLatched
	v.cpuWrite(tick, value)
}

// WriteControl implements the shared two-byte address/register protocol on 99h.
func (v *VDP) WriteControl(tick uint64, value byte) {
	v.command.run(v, tick)
	if v.flags&valueLatched == 0 {
		v.flags |= valueLatched
		v.data = value
		return
	}
	v.flags &^= valueLatched
	switch {
	case value&0x80 == 0:
		v.vmptr = uint32(v.data) | uint32(value&0x3f)<<8
		if value&0x40 == 0 {
			v.cpuRead(tick)
		}
	case value&0x40 == 0:
		v.setRegister(tick, value&0x3f, v.data)
	}
}

func (v *VDP) WritePalette(tick uint64, value byte) {
	v.command.run(v, tick)
	if v.flags&paletteLatched == 0 {
		v.data = value
		v.flags |= paletteLatched
		return
	}
	index := v.Registers[16] & 0x0f
	v.renderCheck(tick)
	v.Palette[index] = RGB3((v.data>>4)&7, value&7, v.data&7)
	v.Registers[16] = (index + 1) & 0x0f
	v.flags &^= paletteLatched
}

func (v *VDP) WriteIndirect(tick uint64, value byte) {
	v.command.run(v, tick)
	v.data = value
	old := v.Registers[17]
	index := old & 0x3f
	// Indirect access cannot overwrite its own pointer.
	if index != 17 {
		v.setRegister(tick, index, value)
	}
	if old&0x80 == 0 {
		v.Registers[17] = (index + 1) & 0x3f
	}
}

func (v *VDP) setRegister(tick uint64, index, value byte) {
	i := index & 0x3f
	old := v.Registers[i]
	next := value & registerMask[i]
	if registerDraws(i) && (next != old || i == 13) {
		v.renderCheck(tick)
	}
	v.Registers[i] = next

	switch i {
	case 0:
		if old&0x0e != next&0x0e {
			v.checkMode()
		}
		if (old^next)&0x10 != 0 {
			if next&0x10 == 0 {
				v.eventMask &^= 1 << eventLine
				v.Status[1] &^= 1
			} else {
				v.armLineIRQ(tick)
			}
		}
	case 1:
		if old&0x5b != next&0x5b {
			v.checkMode()
		}
	case 8:
		if old&0x23 != next&0x23 {
			v.checkMode()
		} else if (old^next)&0x08 != 0 {
			v.rebuildWiring()
		}
	case 9:
		if old&0xbe != next&0xbe {
			v.checkMode()
		}
		if (old^next)&0x80 != 0 {
			v.heightWritten(tick, old)
		}
	case 13:
		v.restartBlink()
	case 16:
		if old != next {
			v.flags &^= paletteLatched
		}
	case 18:
		v.adjustWritten(tick, next)
	case 19, 23:
		v.armLineIRQ(tick)
	case 25:
		v.command.permissionWritten(v)
	case 34, 35, 38, 39, 42, 43:
		v.command.registerWritten(v, i)
	case 44:
		v.command.r44Written(v)
	case 46:
		v.renderCheck(tick)
		v.command.start(v, tick, next)
	}
}

func (v *VDP) restartBlink() {
	on := uint16(v.Registers[13] >> 4)
	if on == 0 {
		v.flags &^= blinkOn
		v.blinkLeft = 0
		return
	}
	v.flags |= blinkOn
	v.blinkLeft = on * 10
}

func (v *VDP) blinkField() {
	if v.blinkLeft == 0 {
		return
	}
	v.blinkLeft--
	if v.blinkLeft != 0 {
		return
	}
	var next uint16
	if v.flags&blinkOn != 0 {
		next = uint16(v.Registers[13] & 0x0f)
	} else {
		next = uint16(v.Registers[13] >> 4)
	}
	if next != 0 {
		v.flags ^= blinkOn
		v.blinkLeft = next * 10
	}
}

// ReadStatus implements IN 99h and its destructive acknowledge reads.
func (v *VDP) ReadStatus(tick uint64) byte {
	v.command.run(v, tick)
	index := v.Registers[15] & 0x0f
	var value byte
	if index == 0 || index >= 3 && index <= 6 {
		// Sprite status reads advance the evaluator. In text and other
		// sprite-less modes they need no raster work or field split.
		if v.spritesEnabled() {
			v.renderCheck(tick)
		} else if tick >= v.fieldStart {
			v.currentHorizontalAdjust(tick)
		}
	}
	switch index {
	case 0:
		value = v.frameFlag.read(tick, v.Status[0], 0x80, frameFlagReadLead)
		v.Status[0] = value & 0x1f
	case 1:
		if v.Registers[0]&0x10 == 0 {
			value = v.Status[1]&0xfe | byte(v.linePosition(tick))
		} else {
			value = v.lineFlag.read(tick, v.Status[1], 1, lineFlagReadLead)
			v.Status[1] = value & 0xfe
		}
	case 2:
		v.updateRetrace(tick)
		value = 0x0c | v.Status[2]
	case 3:
		value = v.Status[3]
	case 4:
		value = v.Status[4] | 0xfe
	case 5:
		value = v.Status[5]
		v.Status[3], v.Status[4], v.Status[5], v.Status[6] = 0, 0, 0, 0
	case 6:
		value = v.Status[6] | 0xfc
	case 7:
		value = v.Status[7]
		v.command.s7Read(v)
	case 8:
		value = v.Status[8]
	case 9:
		v.Status[2] &^= 0x10
		value = v.Status[9] | 0xfe
	default:
		value = 0xff
	}
	v.flags &^= valueLatched
	return value
}

func (v *VDP) ReadWriteOnly(tick uint64) byte {
	v.command.run(v, tick)
	v.flags &^= valueLatched
	return 0xff
}

func (v *VDP) Register(index byte) byte { return v.Registers[index&0x3f] }
func (v *VDP) Address() uint32          { return v.cpuAddress() }

func registerDraws(index byte) bool {
	switch index {
	case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 18, 23, 25, 26, 27, 44:
		return true
	default:
		return false
	}
}
