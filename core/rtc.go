package msx

import (
	"time"

	"go.one-one.info/calendar"
	"go.one-one.info/calendar/civil"
	"go.one-one.info/calendar/timescale"
	"go.one-one.info/clock"
	"go.one-one.info/clock/timezone"
	"go.one-one.info/emulation/rtctime"
)

const (
	RTCClockHz      uint64 = 32_768
	RTCBatteryCells        = 26
	RTCYearEpoch    int64  = 1980
)

const (
	rtcSecond  = 0x00
	rtcMinute  = 0x02
	rtcHour    = 0x04
	rtcWeekday = 0x06
	rtcDay     = 0x07
	rtcMonth   = 0x09
	rtcYear    = 0x0b
	rtcMode    = 0x0d
	rtcTest    = 0x0e
	rtcReset   = 0x0f

	rtcAlarmFirst = 0x12
	rtcAlarmLast  = 0x18
	rtcHourMode   = 0x1a
	rtcLeap       = 0x1b
	rtcRAM        = 0x1d
)

const (
	rtcModeBank       = 0x03
	rtcModeTimer      = 0x08
	rtcResetAlarm     = 0x01
	rtcResetDivider   = 0x02
	rtcTicksPerSecond = timescale.TicksPerSecond
)

var rtcMap = [64]byte{
	0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07,
	0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f,
	0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17,
	0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x0d, 0x0e, 0x0f,
	0x1d, 0x1e, 0x1f, 0x20, 0x21, 0x22, 0x23, 0x24,
	0x25, 0x26, 0x27, 0x28, 0x29, 0x0d, 0x0e, 0x0f,
	0x2a, 0x2b, 0x2c, 0x2d, 0x2e, 0x2f, 0x30, 0x31,
	0x32, 0x33, 0x34, 0x35, 0x36, 0x0d, 0x0e, 0x0f,
}

var rtcMask = [55]byte{
	0x0f, 0x07, 0x0f, 0x07, 0x0f, 0x03, 0x07, 0x0f,
	0x03, 0x0f, 0x01, 0x0f, 0x0f, 0x0f, 0x0f, 0x0f,
	0x00, 0x00, 0x0f, 0x07, 0x0f, 0x03, 0x07, 0x0f,
	0x03, 0x00, 0x01, 0x03, 0x00,
	0x0f, 0x0f, 0x0f, 0x0f, 0x0f, 0x0f, 0x0f, 0x0f,
	0x0f, 0x0f, 0x0f, 0x0f, 0x0f,
	0x0f, 0x0f, 0x0f, 0x0f, 0x0f, 0x0f, 0x0f, 0x0f,
	0x0f, 0x0f, 0x0f, 0x0f, 0x0f,
}

// RTCClock is the calendar clock boundary used by the RP5C01. timescale.Ticks
// make the synchroniser deterministic and keep calendar policy outside the
// emulated device.
type RTCClock = rtctime.Clock

// RTC implements the RP5C01 at ports B4/B5. Normal machines synchronise its
// counters to a calendar clock. NewOscillatorRTC exposes the same register file
// and physical counter chain driven directly by its 32768 Hz oscillator.
type RTC struct {
	data [64]byte
	addr byte

	clock       RTCClock
	defaultZone *time.Location
	location    *time.Location
	zoneOffset  int32
	offset      timescale.Ticks
	nextSecond  timescale.Ticks
	firstWrite  timescale.Ticks
	writeOpen   bool

	dirty bool
	carry bool
	frac  uint32
	osc   uint64
}

// CivilTime is the guest clock boundary for firmware-independent DOS calls.
// Its fields describe the RTC's local calendar, in the zone-free form used by DOS.
func (r *RTC) CivilTime() (civil.Time, error) {
	if r.clock != nil {
		r.syncCounters()
	}
	return r.civilRegisters()
}

func (r *RTC) civilRegisters() (civil.Time, error) {
	return rtctime.NewUTC(RTCYearEpoch+int64(r.get2(rtcYear)), byte(r.get2(rtcMonth)), byte(r.get2(rtcDay)), byte(r.getHour()), byte(r.get2(rtcMinute)), byte(r.get2(rtcSecond)), RTCYearEpoch, RTCYearEpoch+99)
}

// Time returns an instant in the RTC's time zone for host-side consumers.
func (r *RTC) Time() (time.Time, error) {
	value, err := r.CivilTime()
	if err != nil {
		return time.Time{}, err
	}
	return r.resolveCivil(value)
}

func (r *RTC) TimeZone() *time.Location {
	if r.location != nil {
		return r.location
	}
	if r.defaultZone != nil {
		return r.defaultZone
	}
	return timezone.UTC
}

// SetDefaultTimeZone selects the machine's zone and clears any guest override.
func (r *RTC) SetDefaultTimeZone(location *time.Location) {
	if r.writeOpen {
		r.applyWrite()
	}
	r.defaultZone = location
	r.SetTimeZone(nil)
}

// SetTimeZone sets a guest override. Nil selects the machine's default zone.
// The guest's clock adjustment is preserved until SyncToHost is called.
func (r *RTC) SetTimeZone(location *time.Location) {
	if r.writeOpen {
		r.applyWrite()
	}
	r.location = location
	r.nextSecond = 0
}

func (r *RTC) resolveCivil(value civil.Time) (time.Time, error) {
	wall, err := rtctime.UTCFileTime(value, RTCYearEpoch, RTCYearEpoch+99)
	if err != nil {
		return time.Time{}, err
	}
	location := r.TimeZone()
	// Keep the same occurrence of a repeated local hour when the current
	// offset still fits. This also handles the usual fixed-zone case.
	candidate := wall.Add(-time.Duration(r.zoneOffset) * time.Second).In(location)
	if _, offset := candidate.Zone(); offset == int(r.zoneOffset) {
		return candidate, nil
	}
	local := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), location)
	_, offset := local.Zone()
	if !local.Add(time.Duration(offset) * time.Second).Equal(wall) {
		return time.Time{}, rtctime.ErrCivilTime
	}
	return local, nil
}

// SetCivilTime changes only this emulated RTC; it never adjusts a host clock.
func (r *RTC) SetCivilTime(value civil.Time) error {
	// RP5C01 counters represent seconds 0 through 59.
	if value.Seconds > 59 {
		return rtctime.ErrCivilTime
	}
	if r.clock != nil {
		target, err := r.resolveCivil(value)
		if err != nil {
			return err
		}
		ticks, err := timescale.FromTime(target)
		if err != nil {
			return err
		}
		r.offset = ticks - r.clock.NowTicks()
		_, offset := target.Zone()
		r.zoneOffset = int32(offset)
		r.nextSecond = ticks
		r.writeOpen = false
		r.set2(rtcSecond, uint32(value.Seconds))
		r.set2(rtcMinute, uint32(value.Minutes))
		r.putHour(uint32(value.Hours))
		r.set2(rtcDay, uint32(value.Date.Day()))
		r.set2(rtcMonth, uint32(value.Date.Month()))
		r.set2(rtcYear, uint32(value.Date.Year()-RTCYearEpoch))
		r.data[rtcWeekday] = byte((value.Weekday() + 1) % 7)
		r.data[rtcLeap] = byte(value.Date.Year() & 3)
		r.syncCounters()
	} else {
		if _, err := rtctime.ValidateUTC(value, RTCYearEpoch, RTCYearEpoch+99); err != nil {
			return err
		}
		osc := r.osc
		r.Seed(uint32(value.Date.Year()-RTCYearEpoch), uint32(value.Date.Year()&3), uint32(value.Date.Month()), uint32(value.Date.Day()), uint32((value.Weekday()+1)%7), uint32(value.Hours), uint32(value.Minutes), uint32(value.Seconds))
		r.osc = osc
	}
	return nil
}

func NewRTC(source RTCClock) *RTC {
	var location *time.Location
	if source == nil {
		source = rtctime.WallClock{Source: clock.System()}
		location = timezone.Local()
	}
	r := &RTC{clock: source, defaultZone: location}
	r.Reset()
	return r
}

func NewOscillatorRTC() *RTC {
	r := &RTC{}
	r.Reset()
	return r
}

func (r *RTC) Reset() {
	*r = RTC{clock: r.clock, defaultZone: r.defaultZone, location: r.location}
	r.data[rtcMode] = rtcModeTimer
}

func (r *RTC) get2(index int) uint32 {
	return uint32(r.data[index]) + uint32(r.data[index+1])*10
}

func (r *RTC) set2(index int, value uint32) {
	r.data[index] = byte(value % 10)
	r.data[index+1] = byte(value / 10)
}

func (r *RTC) putHour(hour uint32) {
	pm := uint32(0)
	if r.data[rtcHourMode]&1 == 0 {
		if hour >= 12 {
			pm = 1
		}
		hour %= 12
		if hour == 0 {
			hour = 12
		}
	}
	r.data[rtcHour] = byte(hour % 10)
	r.data[rtcHour+1] = byte(hour/10 | pm<<1)
}

func (r *RTC) getHour() uint32 {
	if r.data[rtcHourMode]&1 != 0 {
		return r.get2(rtcHour)
	}
	hour := uint32(r.data[rtcHour]) + uint32(r.data[rtcHour+1]&1)*10
	if hour == 12 {
		hour = 0
	}
	if r.data[rtcHour+1]&2 != 0 {
		hour += 12
	}
	return hour
}

func (r *RTC) applyWrite() {
	value, err := r.civilRegisters()
	if err == nil && value.Seconds < 60 {
		if local, err := r.resolveCivil(value); err == nil {
			if target, err := timescale.FromTime(local); err == nil {
				r.offset = target - r.firstWrite
			}
		}
	}
	r.writeOpen = false
	r.nextSecond = 0
}

func (r *RTC) syncCounters() {
	if r.data[rtcMode]&rtcModeTimer == 0 {
		return
	}
	if r.writeOpen {
		r.applyWrite()
	}
	guest := r.clock.NowTicks() + r.offset
	if rtctime.CachedSecond(guest, r.nextSecond) {
		return
	}
	_, offset := time.Unix(guest.Unix(), 0).In(r.TimeZone()).Zone()
	r.zoneOffset = int32(offset)
	instant := civil.FromTicks(guest, civil.ScaleUTC(r.zoneOffset))
	r.nextSecond = guest - timescale.Ticks(instant.Dus) + rtcTicksPerSecond
	seconds := instant.Seconds
	if seconds > 59 {
		seconds = 59
	}
	r.set2(rtcSecond, uint32(seconds))
	r.set2(rtcMinute, uint32(instant.Minutes))
	r.putHour(uint32(instant.Hours))
	r.set2(rtcDay, uint32(instant.Date.Day()))
	r.set2(rtcMonth, uint32(instant.Date.Month()))
	year := instant.Date.Year()
	if instant.Date.Era() != calendar.AnnoDomini || year < RTCYearEpoch {
		year = RTCYearEpoch
	}
	r.set2(rtcYear, uint32((year-RTCYearEpoch)%100))
	r.data[rtcLeap] = byte(year & 3)
	r.data[rtcWeekday] = byte((uint32(instant.Weekday()) + 1) % 7)
}

func (r *RTC) monthLength() uint32 {
	month := r.get2(rtcMonth)
	if month == 2 {
		if r.data[rtcLeap]&3 == 0 {
			return 29
		}
		return 28
	}
	if month == 4 || month == 6 || month == 9 || month == 11 {
		return 30
	}
	return 31
}

func (r *RTC) carryDay() {
	r.data[rtcWeekday] = (r.data[rtcWeekday] + 1) % 7
	day := r.get2(rtcDay) + 1
	if day <= r.monthLength() {
		r.set2(rtcDay, day)
		return
	}
	r.set2(rtcDay, 1)
	month := r.get2(rtcMonth) + 1
	if month <= 12 {
		r.set2(rtcMonth, month)
		return
	}
	r.set2(rtcMonth, 1)
	year := r.get2(rtcYear) + 1
	if year > 99 {
		year = 0
	}
	r.set2(rtcYear, year)
	r.data[rtcLeap] = (r.data[rtcLeap] + 1) & 3
}

func (r *RTC) carryHour() {
	if r.data[rtcHourMode]&1 != 0 {
		hour := r.get2(rtcHour) + 1
		if hour < 24 {
			r.set2(rtcHour, hour)
			return
		}
		r.set2(rtcHour, 0)
	} else {
		hour := uint32(r.data[rtcHour]) + uint32(r.data[rtcHour+1]&1)*10
		pm := uint32(r.data[rtcHour+1]>>1) & 1
		hour++
		if hour > 12 {
			hour = 1
		}
		if hour == 12 {
			pm ^= 1
		}
		r.data[rtcHour] = byte(hour % 10)
		r.data[rtcHour+1] = byte(hour/10 | pm<<1)
		if hour != 12 || pm != 0 {
			return
		}
	}
	r.carryDay()
}

func (r *RTC) carrySecond() {
	second := r.get2(rtcSecond) + 1
	if second < 60 {
		r.set2(rtcSecond, second)
		return
	}
	r.set2(rtcSecond, 0)
	minute := r.get2(rtcMinute) + 1
	if minute < 60 {
		r.set2(rtcMinute, minute)
		return
	}
	r.set2(rtcMinute, 0)
	r.carryHour()
}

func (r *RTC) oscillatorSecond() {
	if r.data[rtcMode]&rtcModeTimer != 0 {
		r.carrySecond()
	} else {
		r.carry = true
	}
}

// Tick clocks the standalone oscillator up to an absolute count.
func (r *RTC) Tick(oscillator uint64) {
	if r.clock != nil {
		return
	}
	if oscillator <= r.osc {
		r.osc = oscillator
		return
	}
	delta := oscillator - r.osc
	r.osc = oscillator
	if r.carry && r.data[rtcMode]&rtcModeTimer != 0 {
		r.carry = false
		r.carrySecond()
	}
	for delta >= RTCClockHz {
		delta -= RTCClockHz
		r.oscillatorSecond()
	}
	r.frac += uint32(delta)
	if r.frac >= uint32(RTCClockHz) {
		r.frac -= uint32(RTCClockHz)
		r.oscillatorSecond()
	}
}

func (r *RTC) Seed(year, leap, month, day, weekday, hours, minutes, seconds uint32) {
	r.data[rtcHourMode] = 1
	r.set2(rtcSecond, seconds%60)
	r.set2(rtcMinute, minutes%60)
	r.putHour(hours % 24)
	r.data[rtcWeekday] = byte(weekday % 7)
	if day == 0 {
		day = 1
	}
	if month == 0 {
		month = 1
	}
	r.set2(rtcDay, day)
	r.set2(rtcMonth, month)
	r.set2(rtcYear, year%100)
	r.data[rtcLeap] = byte(leap & 3)
	r.frac, r.osc = 0, 0
	r.carry = false
	r.offset, r.firstWrite, r.nextSecond = 0, 0, 0
	r.writeOpen = false
}

func (r *RTC) AddressWrite(value byte) { r.addr = value & 0x0f }

func (r *RTC) dataIndex() int {
	return int(rtcMap[int(r.data[rtcMode]&rtcModeBank)<<4|int(r.addr)])
}

func (r *RTC) DataRead() byte {
	if r.addr == rtcTest || r.addr == rtcReset {
		return 0xff
	}
	if r.clock != nil {
		r.syncCounters()
	}
	index := r.dataIndex()
	return r.data[index] & rtcMask[index]
}

func (r *RTC) DataWrite(value byte) {
	index := r.dataIndex()
	value &= 0x0f
	if index == rtcReset {
		if value&rtcResetAlarm != 0 {
			for i := rtcAlarmFirst; i <= rtcAlarmLast; i++ {
				r.data[i] = 0
			}
		}
		if value&rtcResetDivider != 0 {
			r.frac = 0
			r.carry = false
			if r.clock != nil {
				r.nextSecond = r.clock.NowTicks() + r.offset + rtcTicksPerSecond
			}
		}
		r.data[rtcReset] = value
		return
	}

	r.data[index] = value & rtcMask[index]
	if index >= rtcRAM {
		r.dirty = true
	} else if r.clock != nil {
		switch index {
		case rtcWeekday, rtcLeap, rtcHourMode:
			r.nextSecond = 0
		default:
			if index <= rtcYear+1 && !r.writeOpen {
				r.firstWrite = r.clock.NowTicks()
				r.writeOpen = true
			}
		}
	}
}

func (r *RTC) Cell(index int) byte {
	if index < 0 || index >= RTCBatteryCells {
		return 0
	}
	return r.data[rtcRAM+index] & 0x0f
}

func (r *RTC) SetCell(index int, value byte) {
	if index >= 0 && index < RTCBatteryCells {
		r.data[rtcRAM+index] = value & 0x0f
	}
}

func (r *RTC) TakeDirty() bool {
	dirty := r.dirty
	r.dirty = false
	return dirty
}
