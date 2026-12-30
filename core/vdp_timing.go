package msx

const (
	eventLine = iota
	eventDisplayEnd
	eventField
	eventCount
)

const (
	displayLinesShort = 192
	displayLinesLong  = 212
)

// V9958 destructive-read windows, in VDP clocks relative to the IRQ edge.
const (
	frameFlagReadLead = 7
	frameFlagReadLag  = 15
	lineFlagReadLead  = 21
	lineFlagReadLag   = 6
)

var horizontalSource = [4][6]int32{
	{100, 102, 56, 1024, 59, 27},
	{100, 102, 56, 1024, 57, 26},
	{100, 102, 92, 960, 87, 27},
	{100, 102, 92, 960, 85, 26},
}

var verticalSource = [12][6]int32{
	{6, 26, 52, 384, 50, 6}, {6, 26, 52, 384, 51, 6},
	{6, 27, 52, 384, 50, 6}, {6, 26, 32, 424, 30, 6},
	{6, 26, 32, 424, 31, 6}, {6, 27, 32, 424, 30, 6},
	{6, 26, 106, 384, 98, 6}, {6, 26, 106, 384, 97, 6},
	{6, 27, 106, 384, 96, 6}, {6, 26, 86, 424, 78, 6},
	{6, 26, 86, 424, 77, 6}, {6, 27, 86, 424, 76, 6},
}

var verticalSelect = [2][2][2][2]byte{
	{{{0, 0}, {1, 2}}, {{3, 3}, {4, 5}}},
	{{{6, 6}, {7, 8}}, {{9, 9}, {10, 11}}},
}

type vdpTiming struct {
	fieldStart uint64
	events     [eventCount]uint64
	eventMask  byte
	frameFlag  vdpFlagRace
	lineFlag   vdpFlagRace

	horizontal [4][6]int32
	vertical   [12][6]int32
	hTiming    byte
	vTiming    [2]byte

	l0, verticalAdjust, pendingVerticalAdjust int32
	horizontalAdjust, pendingHorizontalAdjust int32
	pendingHorizontalLine                     int32
	family, interlace                         byte
	l0Fixed                                   bool
	blinkLeft                                 uint16
	lastRenderedLine                          int32
	rasterX                                   int
}

type vdpFlagRace struct {
	clearThrough uint64
	readableFrom uint64
}

func (r *vdpFlagRace) read(tick uint64, value, mask byte, lead uint64) byte {
	r.clearThrough = tick + cycleTicks(lead)
	if tick < r.readableFrom {
		value &^= mask
	}
	return value
}

func (r *vdpFlagRace) latch(edge uint64, status *byte, mask byte, lag uint64) bool {
	if edge <= r.clearThrough {
		return false
	}
	if *status&mask == 0 {
		// A flag held over from a previous edge is already readable.
		r.readableFrom = edge + cycleTicks(lag)
	}
	*status |= mask
	return true
}

type VDPPlan struct {
	Next       uint64
	FieldEnded bool
	FrameEnded bool
	Interrupt  bool
}

func prefix(source [6]int32) (result [6]int32) {
	for i, value := range source {
		if i != 0 {
			value += result[i-1]
		}
		result[i] = value
	}
	return
}

func (v *VDP) initTiming() {
	for i := range horizontalSource {
		v.horizontal[i] = prefix(horizontalSource[i])
	}
	for i := range verticalSource {
		v.vertical[i] = prefix(verticalSource[i])
	}
	v.pendingHorizontalLine = -1
}

func (v *VDP) setHorizontalTiming() {
	wide := byte(0)
	if v.Registers[9]>>4&3 != 0 {
		wide = 1
	}
	if v.TextTimed {
		wide += 2
	}
	v.hTiming = wide
}

func (v *VDP) horizontalTable() *[6]int32 { return &v.horizontal[v.hTiming] }
func (v *VDP) verticalTable(field int) *[6]int32 {
	return &v.vertical[v.vTiming[field&1]]
}

func (v *VDP) Field() int {
	if v.Status[2]&0x02 != 0 {
		return 1
	}
	return 0
}

func (v *VDP) imageLines() int32 {
	if v.Registers[9]&0x80 != 0 {
		return displayLinesLong
	}
	return displayLinesShort
}

func cycleTicks(cycles uint64) uint64  { return (cycles*8 + 2) / 3 }
func halfLineTicks(value int32) uint64 { return uint64((value*4 + 2) / 3) }

func (v *VDP) fieldTime(tick uint64) uint32 {
	return uint32((tick - v.fieldStart) * 3 / 8)
}

func (v *VDP) lineAndCycle(tick uint64) (int32, int32) {
	time := int32(v.fieldTime(tick))
	length := v.horizontalTable()[5]
	return time / length, time % length
}

func (v *VDP) currentHorizontalAdjust(tick uint64) int32 {
	if v.pendingHorizontalLine >= 0 {
		line, _ := v.lineAndCycle(tick)
		if line >= v.pendingHorizontalLine {
			v.horizontalAdjust = v.pendingHorizontalAdjust
			v.pendingHorizontalLine = -1
		}
	}
	return v.horizontalAdjust
}

func (v *VDP) selectVerticalTables() [2]byte {
	family := int(v.family)
	height := 0
	if v.Registers[9]&0x80 != 0 {
		height = 1
	}
	return verticalSelect[family][height][int(v.interlace)]
}

func (v *VDP) latchField() {
	if v.Registers[9]&0x02 != 0 {
		v.family = 1
	} else {
		v.family = 0
	}
	if v.Registers[9]&0x08 != 0 {
		v.interlace = 1
	} else {
		v.interlace = 0
	}
	v.verticalAdjust = v.pendingVerticalAdjust
	v.l0Fixed = false
	if v.pendingHorizontalLine >= 0 {
		v.horizontalAdjust = v.pendingHorizontalAdjust
		v.pendingHorizontalLine = -1
	}
	v.vTiming = v.selectVerticalTables()
}

func (v *VDP) firstDisplayLineFor(field int, lines212 bool) int32 {
	height := 0
	if lines212 {
		height = 1
	}
	selection := verticalSelect[int(v.family)][height][int(v.interlace)]
	return v.vertical[selection[field&1]][2]/2 + v.verticalAdjust
}

func (v *VDP) firstDisplayLine(field int) int32 {
	if v.l0Fixed {
		return v.l0
	}
	return v.firstDisplayLineFor(field, v.Registers[9]&0x80 != 0)
}

func (v *VDP) fieldLines(field int) int32 { return v.verticalTable(field)[5] / 2 }

func (v *VDP) matchLine(field int) int32 {
	offset := int32(byte(v.Registers[19] - v.Registers[23]))
	// At 60 Hz the line counter continues into the top blanking area
	// of the next field. Its last match is 234 (192 lines) or 244 (212).
	// The height at the end of the display determines this limit.
	if v.family == 0 {
		last := int32(234)
		if v.imageLines() == displayLinesLong {
			last = 244
		}
		if offset > last {
			return -1
		}
	}
	line := v.firstDisplayLine(field) + offset
	if lines := v.fieldLines(field); line >= lines {
		line -= lines
	}
	return line
}

func (v *VDP) armLineIRQ(tick uint64) {
	v.eventMask &^= 1 << eventLine
	if v.Registers[0]&0x10 == 0 {
		return
	}
	line := v.matchLine(v.Field())
	if line < 0 {
		return
	}
	h := v.horizontalTable()
	when := v.fieldStart + cycleTicks(uint64(line*h[5]+h[3]+v.currentHorizontalAdjust(tick)))
	if when <= tick {
		return
	}
	v.events[eventLine] = when
	v.eventMask |= 1 << eventLine
}

func (v *VDP) armVerticalIRQ(tick uint64) {
	v.eventMask &^= 1 << eventDisplayEnd
	h := v.horizontalTable()
	line := v.firstDisplayLine(v.Field()) + v.imageLines()
	when := v.fieldStart + cycleTicks(uint64(line*h[5]+h[1]))
	if when <= tick {
		return
	}
	v.events[eventDisplayEnd] = when
	v.eventMask |= 1 << eventDisplayEnd
}

func (v *VDP) adjustWritten(tick uint64, value byte) {
	horizontal := (int32(value&15^7) - 7) * 4
	current := v.currentHorizontalAdjust(tick)
	line, cycle := v.lineAndCycle(tick)
	v.pendingVerticalAdjust = int32(value>>4&15^7) - 7
	if cycle < 144+current {
		v.horizontalAdjust = horizontal
		v.pendingHorizontalLine = -1
	} else {
		v.pendingHorizontalAdjust = horizontal
		v.pendingHorizontalLine = line + 1
	}
}

func (v *VDP) heightWritten(tick uint64, old byte) {
	field := v.Field()
	oldStart := v.firstDisplayLineFor(field, old&0x80 != 0)
	line, _ := v.lineAndCycle(tick)
	if !v.l0Fixed && line >= oldStart {
		v.l0 = oldStart
		v.l0Fixed = true
	}
	v.armVerticalIRQ(tick)
	v.armLineIRQ(tick)
}

func (v *VDP) updateRetrace(tick uint64) {
	time := int32(v.fieldTime(tick))
	h := v.horizontalTable()
	horizontal := v.currentHorizontalAdjust(tick)
	line0 := v.firstDisplayLine(v.Field())
	cycle := time % h[5]
	if time < (line0-1)*h[5]+h[1] || time >= (line0+v.imageLines())*h[5]+h[1] {
		v.Status[2] |= 0x40
	} else {
		v.Status[2] &^= 0x40
	}
	low := int32(226)
	if v.TextTimed {
		low = 290
	}
	if cycle < low+horizontal || cycle >= h[3]+horizontal {
		v.Status[2] |= 0x20
	} else {
		v.Status[2] &^= 0x20
	}
}

func (v *VDP) linePosition(tick uint64) int {
	h := v.horizontalTable()
	line := v.matchLine(v.Field())
	if line < 0 {
		return 0
	}
	horizontal := v.currentHorizontalAdjust(tick)
	time := int32(v.fieldTime(tick))
	if time >= line*h[5]+h[3]+horizontal && time < (line+1)*h[5]+h[1]+horizontal {
		return 1
	}
	return 0
}

func (v *VDP) Interrupted() bool {
	return v.Registers[0]&0x10 != 0 && v.Status[1]&1 != 0 ||
		v.Registers[1]&0x20 != 0 && v.Status[0]&0x80 != 0
}

func (v *VDP) soonest(tick uint64) uint64 {
	next := ^uint64(0)
	for i, event := range v.events {
		if v.eventMask&(1<<i) != 0 && event > tick && event < next {
			next = event
		}
	}
	return next
}

func (v *VDP) NextEvent(tick uint64) uint64 { return v.soonest(tick) }

func (v *VDP) eventDue(tick uint64) bool {
	return tick >= v.events[eventField] ||
		v.eventMask&(1<<eventDisplayEnd) != 0 && tick >= v.events[eventDisplayEnd] ||
		v.eventMask&(1<<eventLine) != 0 && tick >= v.events[eventLine]
}

func (v *VDP) Plan(tick uint64) VDPPlan {
	plan := VDPPlan{}
	// Close at most one field. Its geometry applies until the boundary at
	// which the next field's events are armed.
	tick = min(tick, v.events[eventField])
	v.command.run(v, tick)
	fired := false
	if v.eventMask&(1<<eventLine) != 0 && tick >= v.events[eventLine] {
		v.eventMask &^= 1 << eventLine
		fired = v.lineFlag.latch(v.events[eventLine], &v.Status[1], 1, lineFlagReadLag)
	}
	if v.eventMask&(1<<eventDisplayEnd) != 0 && tick >= v.events[eventDisplayEnd] {
		v.eventMask &^= 1 << eventDisplayEnd
		fired = v.frameFlag.latch(v.events[eventDisplayEnd], &v.Status[0], 0x80, frameFlagReadLag) || fired
	}
	if tick >= v.events[eventField] {
		fieldEnd := v.events[eventField]
		v.eventMask = 0
		v.renderCheck(fieldEnd)
		v.Status[2] ^= 0x02
		v.fieldStart = fieldEnd
		v.latchField()
		v.lastRenderedLine = v.rasterLine(v.Field(), 0) - 1
		v.rasterX = 0
		v.blinkField()
		plan.FieldEnded = true
		plan.FrameEnded = v.Status[2]&0x02 != 0
		v.publishClosedField()
		v.armLineIRQ(tick)
		v.armVerticalIRQ(tick)
		field := v.Field()
		v.events[eventField] = fieldEnd + halfLineTicks(v.verticalTable(field)[5]*v.horizontalTable()[5])
		v.eventMask |= 1 << eventField
	}
	plan.Interrupt = fired && v.Interrupted()
	plan.Next = v.soonest(tick)
	return plan
}
