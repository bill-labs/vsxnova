package basicnum

import "strconv"

// ParseVAL reads the MSX numeric-prefix grammar, not a BASIC expression. The
// caller supplies one byte-string snapshot during an atomic host operation.
// It never changes the source or borrows bytes beyond the descriptor length.
func ParseVAL(src []byte) (Value, error) {
	if len(src) > 255 {
		return Value{}, fault(5, "VAL input exceeds string bound")
	}
	blank := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' }
	upper := func(c byte) byte {
		if c >= 'a' && c <= 'z' {
			return c - 32
		}
		return c
	}
	i := 0
	for i < len(src) && blank(src[i]) {
		i++
	}
	if i < len(src) && src[i] == '&' {
		i++
		for i < len(src) && blank(src[i]) {
			i++
		}
		base := uint32(0)
		if i < len(src) {
			switch upper(src[i]) {
			case 'H':
				base = 16
			case 'O':
				base = 8
			case 'B':
				base = 2
			}
		}
		if base == 0 {
			return Value{}, fault(2, "invalid VAL radix prefix")
		}
		i++
		for i < len(src) && blank(src[i]) {
			i++
		}
		var n uint32
		for ; i < len(src); i++ {
			c := upper(src[i])
			digit := uint32(256)
			if c >= '0' && c <= '9' {
				digit = uint32(c - '0')
			} else if c >= 'A' && c <= 'F' {
				digit = uint32(c - 'A' + 10)
			}
			if digit >= base {
				break
			}
			n = n*base + digit
			if n > 65535 {
				return Value{}, fault(6, "VAL radix overflow")
			}
		}
		return Integer(int16(uint16(n))), nil
	}
	var text [255]byte
	ntext := 0
	for ; i < len(src) && src[i] != 0; i++ {
		if !blank(src[i]) {
			text[ntext] = src[i]
			ntext++
		}
	}
	peek := func(i int) byte {
		if i < ntext {
			return text[i]
		}
		return 0
	}
	i = 0
	negative := false
	if c := peek(i); c == '+' || c == '-' {
		negative = c == '-'
		i++
	}
	var digits [255]byte
	n, fraction, leading := 0, 0, 0
	dot := false
	for {
		c := peek(i)
		if c >= '0' && c <= '9' {
			digits[n] = c
			n++
			if dot {
				fraction++
			}
		} else if c == '.' && !dot {
			dot = true
		} else {
			break
		}
		i++
	}
	for leading < n && digits[leading] == '0' {
		leading++
	}
	typ := byte(0)
	exponent := 0
	if c := upper(peek(i)); c == 'E' || c == 'D' {
		typ = 4
		if c == 'D' || n-leading > 6 {
			typ = 8
		}
		i++
		neg := false
		if c := peek(i); c == '+' || c == '-' {
			neg = c == '-'
			i++
		}
		for c := peek(i); c >= '0' && c <= '9'; c = peek(i) {
			exponent = min(10000, exponent*10+int(c-'0'))
			i++
		}
		if neg {
			exponent = -exponent
		}
	} else {
		switch peek(i) {
		case '%':
			typ = 2
		case '!':
			typ = 4
		case '#':
			typ = 8
		}
	}
	if typ == 0 && !dot {
		if leading == n {
			return Integer(0), nil
		}
		if n-leading <= 5 {
			if v, err := Decimal(digits[leading:n], 0, negative, 2); err == nil {
				return v, nil
			}
		}
	}
	if typ == 0 {
		typ = 4
		if n-leading > 6 {
			typ = 8
		}
	}
	if leading == n {
		return Value{Type: typ}, nil
	}
	exponent -= fraction
	order := n - leading + exponent
	// Native FIN treats a nonzero value below the exponent-zero boundary as
	// overflow too; this lexical range check is separate from SN arithmetic's
	// canonical underflow. Exactly order -64 converts to canonical zero.
	if order > 63 || order < -64 {
		return Value{}, fault(6, "VAL exponent out of range")
	}
	data := digits[leading:n]
	if len(data) > 128 {
		// Keep the leading digits plus a sticky tail for the shared exact BCD
		// rounding, without overflowing its bounded 128-digit coefficient.
		sticky := byte('0')
		for _, c := range data[127:] {
			if c != '0' {
				sticky = '1'
				break
			}
		}
		data[127] = sticky
		exponent += len(data) - 128
		data = data[:128]
	}
	return Decimal(data, exponent, negative, typ)
}

// AppendSTR formats the exact canonical integer/BCD value. STR$ uses a leading
// sign column and MSX's fixed/scientific thresholds, independent of host locale
// or binary floating point. No rounding of an already canonical value is needed.
func (v Value) AppendSTR(dst []byte) ([]byte, error) {
	c, e, negative, err := v.decimal()
	if err != nil {
		return dst, err
	}
	if negative {
		dst = append(dst, '-')
	} else {
		dst = append(dst, ' ')
	}
	if c == 0 {
		return append(dst, '0'), nil
	}
	for c%10 == 0 {
		c /= 10
		e++
	}
	var buf [20]byte
	digits := strconv.AppendUint(buf[:0], c, 10)
	order := len(digits) + e
	if order < -1 || order > 14 {
		dst = append(dst, digits[0])
		if len(digits) > 1 {
			dst = append(dst, '.')
			dst = append(dst, digits[1:]...)
		}
		exponent := order - 1
		dst = append(dst, 'E')
		if exponent < 0 {
			dst = append(dst, '-')
			exponent = -exponent
		} else {
			dst = append(dst, '+')
		}
		dst = append(dst, byte('0'+exponent/10), byte('0'+exponent%10))
		return dst, nil
	}
	if order <= 0 {
		dst = append(dst, '.')
		for range -order {
			dst = append(dst, '0')
		}
		return append(dst, digits...), nil
	}
	for i := 0; i < max(order, len(digits)); i++ {
		if i == order {
			dst = append(dst, '.')
		}
		if i < len(digits) {
			dst = append(dst, digits[i])
		} else {
			dst = append(dst, '0')
		}
	}
	return dst, nil
}
