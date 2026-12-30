package audio

import sn "go.one-one.info/sn-go"

type oplFMTimers struct {
	control      byte
	flags        byte
	reload       [2]byte
	samplePeriod uint64 // master ticks, zero selects the YMF278B clock
	// Deadlines retain the fractional master tick through every reload.
	deadline [2]uint64
}

// Both timer implementations use fractions of a master tick. The YMF278B
// native FM ratio is reduced so long-running deadlines fit in uint64.
var oplFMTimerDenominator = opl4FMNativeClock.numerator

func (t *oplFMTimers) period(index int) uint64 {
	// Timer 1 counts four FM scans; timer 2 counts sixteen. For
	// MoonSound these correspond to the specified 80.8 and 323.1 µs.
	period := opl4FMNativeClock.denominator
	if t.samplePeriod != 0 {
		period = t.samplePeriod * oplFMTimerDenominator
	}
	return (256 - uint64(t.reload[index])) * (4 << (index * 2)) * period
}

func (t *oplFMTimers) write(reg, value byte, tick uint64) {
	t.advance(tick)
	if reg != 4 {
		t.reload[reg-2] = value
		return
	}
	if value&0x80 != 0 {
		t.flags = 0
		return
	}
	t.flags &^= value & 0x60
	for index := range t.deadline {
		bit := byte(1 << index)
		if value&bit == 0 {
			t.deadline[index] = 0
		} else if t.control&bit == 0 {
			t.deadline[index] = tick*oplFMTimerDenominator + t.period(index)
		}
	}
	t.control = value
}

func (t *oplFMTimers) advance(tick uint64) {
	now := tick * oplFMTimerDenominator
	for index, end := range t.deadline {
		if end == 0 || now < end {
			continue
		}
		flag := byte(0x40 >> index)
		if t.control&flag == 0 {
			t.flags |= flag
		}
		period := t.period(index)
		t.deadline[index] += ((now-end)/period + 1) * period
	}
}

func (t *oplFMTimers) status(tick uint64) byte {
	t.advance(tick)
	if t.flags != 0 {
		return 0x80 | t.flags
	}
	return 0
}

func (t *oplFMTimers) nextIRQ() uint64 {
	next := uint64(sn.MaxUint64)
	for index, end := range t.deadline {
		if end != 0 && (t.control|t.flags)&(0x40>>index) == 0 {
			next = min(next, (end+oplFMTimerDenominator-1)/oplFMTimerDenominator)
		}
	}
	return next
}
