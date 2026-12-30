// Package basicnum implements the guest numeric representation, without any
// machine state. Values are bounded expression temporaries, never a RAM cache.
package basicnum

import (
	"encoding/binary"
	"fmt"
	"strconv"

	sn "go.one-one.info/sn-go"
)

type Fault struct {
	Code    byte
	Message string
}

func (e *Fault) Error() string              { return fmt.Sprintf("BASIC error %d: %s", e.Code, e.Message) }
func fault(code byte, message string) error { return &Fault{code, message} }

// Value uses the variable-record layout. Integer bytes go at DAC+2 on export;
// BCD bytes start at DAC+0. Strings are owned by a separate descriptor service.
type Value struct {
	Type byte
	Data [8]byte
}

func Integer(n int16) Value {
	v := Value{Type: 2}
	binary.LittleEndian.PutUint16(v.Data[:], uint16(n))
	return v
}
func Decode(typ byte, data []byte) (Value, error) {
	v := Value{Type: typ}
	if typ != 2 && typ != 4 && typ != 8 {
		return v, fault(13, "numeric value required")
	}
	if len(data) < int(typ) {
		return v, fault(5, "short numeric value")
	}
	copy(v.Data[:], data[:typ])
	if _, _, _, err := v.decimal(); err != nil {
		return Value{}, err
	}
	return v, nil
}

func power10(n int) uint64 {
	v := uint64(1)
	for range n {
		v *= 10
	}
	return v
}
func (v Value) decimal() (coefficient uint64, exponent int, negative bool, err error) {
	if v.Type == 2 {
		n := int64(int16(binary.LittleEndian.Uint16(v.Data[:])))
		if n < 0 {
			n = -n
			negative = true
		}
		return uint64(n), 0, negative, nil
	}
	if v.Type != 4 && v.Type != 8 {
		return 0, 0, false, fault(13, "numeric value required")
	}
	if v.Data[0] == 0 {
		return 0, 0, false, nil
	} // a native zero may have stale payload
	if v.Data[0]&127 == 0 {
		return 0, 0, false, fault(5, "undefined negative BCD zero")
	}
	p := 2 * (int(v.Type) - 1)
	for _, b := range v.Data[1:v.Type] {
		if b>>4 > 9 || b&15 > 9 {
			return 0, 0, false, fault(5, "invalid BCD digit")
		}
		coefficient = coefficient*100 + uint64(b>>4)*10 + uint64(b&15)
	}
	if coefficient < power10(p-1) {
		return 0, 0, false, fault(5, "unnormalized BCD value")
	}
	return coefficient, int(v.Data[0]&127) - 64 - p, v.Data[0]&128 != 0, nil
}

// SID512 covers the worst alignment of two canonical guest BCD values:
// 14 coefficient digits + 126 exponent places, below its 154-digit capacity.
type wide [64]byte

func unsigned(n uint64) (v wide) { binary.LittleEndian.PutUint64(v[:], n); return }
func multiply(a, b wide) (wide, error) {
	var product [128]byte
	sn.MulU(a[:], b[:], product[:], sn.SID512)
	var v, high wide
	copy(v[:], product[:64])
	copy(high[:], product[64:])
	if high != (wide{}) {
		return wide{}, fault(6, "decimal coefficient overflow")
	}
	return v, nil
}
func scale10(v wide, n int) (wide, error) {
	ten := unsigned(10)
	if n < 0 || n > 150 {
		return wide{}, fault(6, "decimal scale overflow")
	}
	for range n {
		var err error
		v, err = multiply(v, ten)
		if err != nil {
			return wide{}, err
		}
	}
	return v, nil
}
func length(v wide) int {
	var buf [155]byte
	return len(sn.AppendIntegerDecimal(buf[:0], v[:], sn.SID512, false))
}
func compare(a, b wide) int { return sn.CompareU(a[:], b[:], sn.SID512) }

// rounded performs one exact decimal nearest/ties-to-even rounding. Keeping
// quotient AND remainder avoids a binary approximation choosing the wrong
// side of a decimal half-way point. No host floating point or math/big.
func rounded(num, den wide, exponent int, negative bool, typ byte) (Value, error) {
	v := Value{Type: typ}
	if num == (wide{}) {
		return v, nil
	}
	k := length(num) - length(den)
	a, b := num, den
	var err error
	if k >= 0 {
		b, err = scale10(b, k)
	} else {
		a, err = scale10(a, -k)
	}
	if err != nil {
		return Value{}, err
	}
	if compare(a, b) < 0 {
		k--
	}
	p := 2 * (int(typ) - 1)
	shift := p - 1 - k
	a, b = num, den
	if shift >= 0 {
		a, err = scale10(a, shift)
	} else {
		b, err = scale10(b, -shift)
	}
	if err != nil {
		return Value{}, err
	}
	var q, r, twice wide
	sn.RemDivU(a[:], b[:], q[:], r[:], sn.SID512)
	sn.AddU(r[:], r[:], twice[:], sn.SID512)
	cmp := compare(twice, b)
	if cmp > 0 || cmp == 0 && q[0]&1 != 0 {
		one := unsigned(1)
		sn.AddU(q[:], one[:], q[:], sn.SID512)
	}
	coefficient := binary.LittleEndian.Uint64(q[:])
	e := exponent + k + 1
	if coefficient == power10(p) {
		coefficient /= 10
		e++
	}
	if e < -63 {
		return v, nil
	}
	if e > 63 {
		return Value{}, fault(6, "BCD exponent overflow")
	}
	v.Data[0] = byte(e + 64)
	if negative {
		v.Data[0] |= 128
	}
	for i := int(typ) - 1; i > 0; i-- {
		v.Data[i] = byte(coefficient % 10)
		coefficient /= 10
		v.Data[i] |= byte(coefficient%10) << 4
		coefficient /= 10
	}
	return v, nil
}

// Decimal accepts a bounded ASCII significand and a decimal exponent.
func Decimal(digits []byte, exponent int, negative bool, typ byte) (Value, error) {
	if typ != 2 && typ != 4 && typ != 8 {
		return Value{}, fault(13, "invalid numeric type")
	}
	if len(digits) == 0 || len(digits) > 128 {
		return Value{}, fault(5, "numeric literal exceeds bound")
	}
	var num wide
	ten := unsigned(10)
	for _, c := range digits {
		if c < '0' || c > '9' {
			return Value{}, fault(2, "invalid numeric literal")
		}
		var err error
		num, err = multiply(num, ten)
		if err != nil {
			return Value{}, err
		}
		d := unsigned(uint64(c - '0'))
		sn.AddU(num[:], d[:], num[:], sn.SID512)
	}
	if typ == 2 {
		n, err := truncateWide(num, exponent, negative, -32768, 32767)
		if err != nil {
			return Value{}, err
		}
		return Integer(int16(n)), nil
	}
	return rounded(num, unsigned(1), exponent, negative, typ)
}

func truncateWide(num wide, exponent int, negative bool, minimum, maximum int64) (int64, error) {
	if num == (wide{}) {
		return 0, nil
	}
	e := length(num) + exponent
	if e <= 0 {
		return 0, nil
	}
	// Disk record numbers and offsets can exceed BASIC's 16-bit integers.
	if e > 19 {
		return 0, fault(6, "integer conversion overflow")
	}
	var err error
	if exponent >= 0 {
		num, err = scale10(num, exponent)
	} else {
		den, e := scale10(unsigned(1), -exponent)
		if e != nil {
			return 0, e
		}
		var rem wide
		sn.RemDivU(num[:], den[:], num[:], rem[:], sn.SID512)
	}
	if err != nil {
		return 0, err
	}
	limit := maximum
	if negative {
		limit = -minimum
	}
	if compare(num, unsigned(uint64(limit))) > 0 {
		return 0, fault(6, "integer conversion overflow")
	}
	n := int64(binary.LittleEndian.Uint64(num[:]))
	if negative {
		n = -n
	}
	return n, nil
}

func (v Value) Truncate(minimum, maximum int64) (int64, error) {
	c, e, n, err := v.decimal()
	if err != nil {
		return 0, err
	}
	return truncateWide(unsigned(c), e, n, minimum, maximum)
}

// ExactInteger converts a whole number within the inclusive bounds.
func (v Value) ExactInteger(minimum, maximum int64) (int64, error) {
	c, e, negative, err := v.decimal()
	if err != nil {
		return 0, err
	}
	// A BASIC BCD coefficient has at most 14 digits.
	if c != 0 && e < 0 && (-e > 14 || c%power10(-e) != 0) {
		return 0, fault(5, "integer value required")
	}
	n, err := truncateWide(unsigned(c), e, negative, minimum, maximum)
	if err != nil {
		return 0, err
	}
	if n < minimum || n > maximum {
		return 0, fault(5, "integer out of range")
	}
	return n, nil
}

// Convert changes the numeric representation without an intermediate binary
// floating-point conversion.
func (v Value) Convert(typ byte) (Value, error) {
	coefficient, exponent, negative, err := v.decimal()
	if err != nil {
		return Value{}, err
	}
	return Decimal(strconv.AppendUint(nil, coefficient, 10), exponent, negative, typ)
}
func (v Value) Negate() (Value, error) {
	if v.Type == 2 {
		n := int16(binary.LittleEndian.Uint16(v.Data[:]))
		if n != -32768 {
			return Integer(-n), nil
		}
		return Decimal([]byte("32768"), 0, false, 8)
	}
	c, _, _, err := v.decimal()
	if err != nil {
		return Value{}, err
	}
	if c != 0 {
		v.Data[0] ^= 128
	}
	return v, nil
}
