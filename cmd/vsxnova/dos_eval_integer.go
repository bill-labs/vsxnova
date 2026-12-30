package main

import (
	"encoding/binary"
	"strconv"
	"strings"

	sn "go.one-one.info/sn-go"
)

const (
	dosIntegerSID   = sn.SID1024
	dosIntegerBits  = 1024
	dosIntegerBytes = dosIntegerBits / 8
)

// The separate sign allows both signed values and the full unsigned FROMFP range.
type dosEvalInteger struct {
	magnitude [dosIntegerBytes]byte
	negative  bool
}

func dosSmallInteger(value uint64) dosEvalInteger {
	var integer dosEvalInteger
	binary.LittleEndian.PutUint64(integer.magnitude[:], value)
	return integer
}

func (n dosEvalInteger) isZero() bool {
	return n.magnitude == [dosIntegerBytes]byte{}
}

func (n dosEvalInteger) negate() dosEvalInteger {
	n.negative = !n.negative && !n.isZero()
	return n
}

func dosParseInteger(digits string) (dosEvalInteger, error) {
	digits = strings.TrimLeft(digits, "0")
	// A 1024-bit magnitude has at most 309 decimal digits.
	if len(digits) > 309 {
		return dosEvalInteger{}, errDOSEvalRange
	}
	var result dosEvalInteger
	for i := range len(digits) {
		digit := dosSmallInteger(uint64(digits[i] - '0'))
		status := sn.Mul10(result.magnitude[:], result.magnitude[:], dosIntegerSID)
		status |= sn.AddU(result.magnitude[:], digit.magnitude[:], result.magnitude[:], dosIntegerSID)
		if status&sn.StatusICarry != 0 {
			return dosEvalInteger{}, errDOSEvalRange
		}
	}
	return result, nil
}

func (n dosEvalInteger) decimal() string {
	if n.isZero() {
		return "0"
	}
	const groupDigits = 19
	base := dosSmallInteger(10_000_000_000_000_000_000)
	var groups []uint64
	for !n.isZero() {
		var remainder dosEvalInteger
		sn.RemDivU(n.magnitude[:], base.magnitude[:], n.magnitude[:], remainder.magnitude[:], dosIntegerSID)
		groups = append(groups, binary.LittleEndian.Uint64(remainder.magnitude[:]))
	}
	var text strings.Builder
	if n.negative {
		text.WriteByte('-')
	}
	last := len(groups) - 1
	text.WriteString(strconv.FormatUint(groups[last], 10))
	for i := last - 1; i >= 0; i-- {
		digits := strconv.FormatUint(groups[i], 10)
		text.WriteString(strings.Repeat("0", groupDigits-len(digits)))
		text.WriteString(digits)
	}
	return text.String()
}

func (n dosEvalInteger) compare(other dosEvalInteger) int {
	if n.negative != other.negative {
		if n.negative {
			return -1
		}
		return 1
	}
	order := sn.CompareU(n.magnitude[:], other.magnitude[:], dosIntegerSID)
	if n.negative {
		return -order
	}
	return order
}

func (n dosEvalInteger) add(other dosEvalInteger) (dosEvalInteger, error) {
	result := dosEvalInteger{negative: n.negative}
	if n.negative == other.negative {
		if sn.AddU(n.magnitude[:], other.magnitude[:], result.magnitude[:], dosIntegerSID)&sn.StatusICarry != 0 {
			return dosEvalInteger{}, errDOSEvalRange
		}
		return result, nil
	}
	if sn.CompareU(n.magnitude[:], other.magnitude[:], dosIntegerSID) < 0 {
		n, other = other, n
	}
	sn.SubU(n.magnitude[:], other.magnitude[:], result.magnitude[:], dosIntegerSID)
	result.negative = n.negative && !result.isZero()
	return result, nil
}

func (n dosEvalInteger) multiply(other dosEvalInteger) (dosEvalInteger, error) {
	var product [2 * dosIntegerBytes]byte
	if sn.MulU(n.magnitude[:], other.magnitude[:], product[:], dosIntegerSID)&sn.StatusIMulBig != 0 {
		return dosEvalInteger{}, errDOSEvalRange
	}
	result := dosEvalInteger{magnitude: [dosIntegerBytes]byte(product[:dosIntegerBytes])}
	result.negative = n.negative != other.negative && !result.isZero()
	return result, nil
}

func (n dosEvalInteger) divide(other dosEvalInteger, remainderOnly bool) (dosEvalInteger, error) {
	var quotient, remainder dosEvalInteger
	status := sn.RemDivU(n.magnitude[:], other.magnitude[:], quotient.magnitude[:], remainder.magnitude[:], dosIntegerSID)
	if status&sn.StatusIDivideCheck != 0 {
		return dosEvalInteger{}, errDOSEvalZero
	}
	if remainderOnly {
		remainder.negative = n.negative && !remainder.isZero()
		return remainder, nil
	}
	quotient.negative = n.negative != other.negative && !quotient.isZero()
	return quotient, nil
}

func (n dosEvalInteger) power(exponent dosEvalInteger) (dosEvalInteger, error) {
	one := dosSmallInteger(1)
	if exponent.isZero() {
		return one, nil
	}
	if n.isZero() || n.magnitude == one.magnitude {
		n.negative = n.negative && exponent.magnitude[0]&1 != 0
		return n, nil
	}
	// A base whose magnitude is at least two needs over 1024 bits at this exponent.
	limit := dosSmallInteger(dosIntegerBits)
	if exponent.compare(limit) >= 0 {
		return dosEvalInteger{}, errDOSEvalRange
	}
	power := binary.LittleEndian.Uint16(exponent.magnitude[:])
	result := one
	for {
		var err error
		if power&1 != 0 {
			result, err = result.multiply(n)
			if err != nil {
				return dosEvalInteger{}, err
			}
		}
		power >>= 1
		if power == 0 {
			return result, nil
		}
		n, err = n.multiply(n)
		if err != nil {
			return dosEvalInteger{}, err
		}
	}
}

func (n dosEvalInteger) fits(width int32, unsigned bool) bool {
	bits := dosIntegerBits - int32(sn.LeadingZeros(n.magnitude[:], dosIntegerSID))
	if unsigned {
		return !n.negative && bits <= width
	}
	return bits < width || n.negative && bits == width &&
		int32(sn.TrailingZeros(n.magnitude[:], dosIntegerSID)) == width-1
}

func dosEvalIntegerOrder(left, right any, magnitude bool) (int, bool) {
	x, ok := left.(dosEvalInteger)
	if !ok {
		if _, ok := right.(dosEvalInteger); ok {
			order, comparable := dosEvalIntegerOrder(right, left, magnitude)
			return -order, comparable
		}
		return 0, false
	}
	if magnitude {
		x.negative = false
	}
	switch y := right.(type) {
	case dosEvalInteger:
		if magnitude {
			y.negative = false
		}
		return x.compare(y), true
	case dosEvalNumber:
		if sn.FIsNaN(y.bytes(), y.format) {
			return 0, false
		}
		negative := !magnitude && sn.FIsSignMinus(y.bytes(), y.format)
		sn.FAbs(y.bytes(), y.bytes(), y.format)
		var truncated dosEvalInteger
		var probe sn.Context
		status := sn.FToUIntegerContext(&probe, y.bytes(), truncated.magnitude[:], sn.RoundTowardZero, y.format, dosIntegerSID)
		// A finite overflow, like infinity, lies outside the integer range.
		if status&sn.StatusInvalidOp != 0 {
			if negative {
				return 1, true
			}
			return -1, true
		}
		truncated.negative = negative && !truncated.isZero()
		order := x.compare(truncated)
		if order == 0 && status&sn.StatusFInexact != 0 {
			if negative {
				return 1, true
			}
			return -1, true
		}
		return order, true
	default:
		return 0, false
	}
}

func dosEvalSignMinus(value any) bool {
	switch n := value.(type) {
	case dosEvalInteger:
		return n.negative
	case dosEvalNumber:
		return sn.FIsSignMinus(n.bytes(), n.format)
	}
	return false
}
