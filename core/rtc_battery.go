package msx

import (
	"go.one-one.info/calendar/timescale"
	"go.one-one.info/vsxnova/internal/localize"
)

// RTCBattery holds battery-backed settings and the elapsed-time offset from
// the clock source. The live counters are regenerated from that source.
type RTCBattery struct {
	RAM      [RTCBatteryCells]byte
	Alarm    [7]byte
	HourMode byte
	Offset   int64
}

func (r *RTC) Battery() RTCBattery {
	if r.clock != nil && r.writeOpen {
		r.applyWrite()
	}
	state := RTCBattery{HourMode: r.data[rtcHourMode], Offset: int64(r.offset)}
	copy(state.RAM[:], r.data[rtcRAM:rtcRAM+RTCBatteryCells])
	copy(state.Alarm[:], r.data[rtcAlarmFirst:rtcAlarmLast+1])
	return state
}

func (r *RTC) LoadBattery(state RTCBattery) error {
	for _, value := range state.RAM {
		if value > 15 {
			return localize.Errorf("msx: invalid RTC battery cell")
		}
	}
	for i, value := range state.Alarm {
		if value&^rtcMask[rtcAlarmFirst+i] != 0 {
			return localize.Errorf("msx: invalid RTC alarm cell")
		}
	}
	if state.HourMode > 1 {
		return localize.Errorf("msx: invalid RTC hour format")
	}
	copy(r.data[rtcRAM:rtcRAM+RTCBatteryCells], state.RAM[:])
	copy(r.data[rtcAlarmFirst:rtcAlarmLast+1], state.Alarm[:])
	r.data[rtcHourMode] = state.HourMode
	r.offset = timescale.Ticks(state.Offset)
	r.nextSecond, r.writeOpen = 0, false
	return nil
}

// SyncToHost removes any guest clock adjustment. Battery RAM and alarm
// settings belong to the machine and survive a clock synchronization.
func (r *RTC) SyncToHost() error {
	if r.clock == nil {
		return localize.Errorf("msx: RTC has no host clock source")
	}
	if c, ok := r.clock.(*machineRTCClock); ok {
		c.sync()
	}
	r.offset, r.nextSecond, r.writeOpen = 0, 0, false
	mode := r.data[rtcMode]
	r.data[rtcMode] |= rtcModeTimer
	r.syncCounters()
	r.data[rtcMode] = mode
	return nil
}
