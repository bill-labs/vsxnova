package msx

var slotsBlanked = [...]uint16{
	0, 8, 16, 24, 32, 40, 48, 56, 64, 72,
	80, 88, 96, 104, 112, 120, 164, 172, 180, 188,
	196, 204, 212, 220, 228, 236, 244, 252, 260, 268,
	276, 292, 300, 308, 316, 324, 332, 340, 348, 356,
	364, 372, 380, 388, 396, 404, 420, 428, 436, 444,
	452, 460, 468, 476, 484, 492, 500, 508, 516, 524,
	532, 548, 556, 564, 572, 580, 588, 596, 604, 612,
	620, 628, 636, 644, 652, 660, 676, 684, 692, 700,
	708, 716, 724, 732, 740, 748, 756, 764, 772, 780,
	788, 804, 812, 820, 828, 836, 844, 852, 860, 868,
	876, 884, 892, 900, 908, 916, 932, 940, 948, 956,
	964, 972, 980, 988, 996, 1004, 1012, 1020, 1028, 1036,
	1044, 1060, 1068, 1076, 1084, 1092, 1100, 1108, 1116, 1124,
	1132, 1140, 1148, 1156, 1164, 1172, 1188, 1196, 1204, 1212,
	1220, 1228, 1268, 1276, 1284, 1292, 1300, 1308, 1316, 1324,
	1334, 1344, 1352, 1360,
}

var slotsNoSprites = [...]uint16{
	6, 14, 22, 30, 38, 46, 54, 62, 70, 78,
	86, 94, 102, 110, 118, 162, 170, 182, 188, 214,
	220, 246, 252, 278, 310, 316, 342, 348, 374, 380,
	406, 438, 444, 470, 476, 502, 508, 534, 566, 572,
	598, 604, 630, 636, 662, 694, 700, 726, 732, 758,
	764, 790, 822, 828, 854, 860, 886, 892, 918, 950,
	956, 982, 988, 1014, 1020, 1046, 1078, 1084, 1110, 1116,
	1142, 1148, 1174, 1206, 1212, 1266, 1274, 1282, 1290, 1298,
	1306, 1314, 1322, 1332, 1342, 1350, 1358, 1366,
}

var slotsSprites = [...]uint16{
	28, 92, 162, 170, 188, 220, 252, 316, 348, 380,
	444, 476, 508, 572, 604, 636, 700, 732, 764, 828,
	860, 892, 956, 988, 1020, 1084, 1116, 1148, 1212, 1264,
	1330,
}

const noVRAMSlot = ^uint16(0)

type vramSlots [1368]uint16 // Longest VDP line, in VDP clocks.

func indexVRAMSlots(slots []uint16) (next vramSlots) {
	for cycle := range next {
		for len(slots) != 0 && int(slots[0]) < cycle {
			slots = slots[1:]
		}
		next[cycle] = noVRAMSlot
		if len(slots) != 0 {
			next[cycle] = slots[0]
		}
	}
	return next
}

var (
	nextBlankedVRAMSlot   = indexVRAMSlots(slotsBlanked[:])
	nextNoSpritesVRAMSlot = indexVRAMSlots(slotsNoSprites[:])
	nextSpritesVRAMSlot   = indexVRAMSlots(slotsSprites[:])
)

func vdpCycle(tick uint64) uint64 {
	return tick>>3*3 + (tick&7)*3>>3
}

func (v *VDP) accessSlots(line int32) *vramSlots {
	if v.Registers[1]&0x40 == 0 {
		return &nextBlankedVRAMSlot
	}
	first := v.firstDisplayLine(v.Field())
	if line < first || line >= first+v.imageLines() {
		return &nextBlankedVRAMSlot
	}
	if v.Registers[8]&0x02 == 0 && v.Mode >= ModeMulti && v.Mode <= ModeGraphic7 {
		return &nextSpritesVRAMSlot
	}
	return &nextNoSpritesVRAMSlot
}

func (v *VDP) slotAt(want uint64) uint64 {
	lineLength := uint64(v.horizontalTable()[5])
	span := lineLength * uint64(v.fieldLines(v.Field()))
	base := vdpCycle(v.fieldStart)
	var distance uint64
	if want >= base {
		distance = (want - base) % span
	} else {
		distance = span - 1 - (base-want-1)%span
	}
	for {
		cycle := distance % lineLength
		if slot := v.accessSlots(int32(distance / lineLength))[cycle]; slot != noVRAMSlot {
			return want + uint64(slot) - cycle
		}
		advance := lineLength - cycle
		want += advance
		distance = (distance + advance) % span
	}
}

func (v *VDP) commandSlot(want uint64) uint64 {
	got := v.slotAt(want)
	if got == v.cpuSlot {
		got = v.slotAt(got + 1)
	}
	return got
}

func (v *VDP) cpuAccess(tick uint64) {
	now := vdpCycle(tick)
	if v.cpuSlot > now {
		// The data port has a single access buffer. Another access while
		// that buffer is pending does not reserve a second VRAM slot.
		v.cpuOverrun++
		return
	}
	v.cpuSlot = v.slotAt(now + 16)
	v.command.slotTaken(v, v.cpuSlot)
}
