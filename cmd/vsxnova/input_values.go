package main

import sn "go.one-one.info/sn-go"

// fixedDelta preserves subpixel host motion until the MSX mouse samples it.
func fixedDelta(value float64) (int64, bool) {
	if sn.FloatIsNaN(value) || value < -(1<<31) || value >= 1<<31 {
		return 0, false
	}
	return int64(sn.FloatRound(value * (1 << 32))), true
}

// Keep the engage and release thresholds from the MSX applet adapter.
func digitalAxis(previous int8, value int16) int8 {
	switch {
	case value >= 16_384:
		return 1
	case value <= -16_384:
		return -1
	case previous == 1 && value > 12_288:
		return 1
	case previous == -1 && value < -12_288:
		return -1
	default:
		return 0
	}
}
