package audio

// The Yamaha floating DACs have a signed ten-bit mantissa and seven
// exponent steps. Figure 3-4 of the Y8950 application manual specifies
// how the signed accumulator becomes the serial word for YM3014.
var yamahaDACShifts = func() (shifts [64]uint8) {
	for i := 1; i < len(shifts); i++ {
		shifts[i] = shifts[i>>1] + 1
	}
	return
}()

// Reconstruct the quantized DAC code in signed-16 units. Model saturation
// at the digital output before any external analog mix.
func yamahaFloatingDACSample(value int) int16 {
	value = max(-32768, min(32767, value))
	magnitude := value
	if value < 0 {
		magnitude = ^value
	}
	shift := yamahaDACShifts[magnitude>>9]
	return int16(value >> shift << shift)
}
