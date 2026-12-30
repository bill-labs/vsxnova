// SPDX-License-Identifier: GPL-2.0-or-later

package pattgen

// Unsigned Q33.31 arithmetic from PattGen. Keeping the original rounding
// makes the grating and antialiasing pixels reproducible.
const (
	fractionBits = 31
	fractionMask = 1<<fractionBits - 1
	pi           = 0x1921fb544
	halfPi       = 0xc90fdaa2
	twoPi        = 0x3243f6a89
)

func fixed(v int) uint64         { return uint64(v) << fractionBits }
func roundFixed(v uint64) uint64 { return v>>fractionBits + (v>>(fractionBits-1))&1 }

func multiply(x, y uint64) uint64 {
	xi, xf := x>>fractionBits, x&fractionMask
	yi, yf := y>>fractionBits, y&fractionMask
	return xi*yi<<fractionBits + xi*yf + xf*yi + roundFixed(xf*yf)
}

func divide(x, y uint64) uint64 { return multiply(x, (uint64(1)<<(2*fractionBits))/y) }

func squareRoot(x, previous uint64) uint64 {
	v := x >> 1
	if previous != 0 {
		v = previous << 1
	}
	v = min(v, fixed(65536))
	for step := v >> 1; step != 0; step >>= 1 {
		square := multiply(v, v)
		switch {
		case square == x:
			return v
		case square > x:
			v -= step
		default:
			v += step
		}
	}
	return v
}

func sine(x uint64, scale, shift int) int {
	term := x % twoPi
	negative := term > pi
	if negative {
		term = twoPi - term
	}
	if term > halfPi {
		term = pi - term
	}
	square := multiply(term, term)
	var result uint64
	for order := uint64(0); term != 0; order++ {
		if order&1 == 0 {
			result += term
		} else {
			result -= term
		}
		term = multiply(term, square) / (2*order + 2) / (2*order + 3)
	}
	value := int(roundFixed(result * uint64(scale)))
	if negative {
		value = -value
	}
	return value + shift
}
