package main

import (
	"slices"
	"strconv"
	"strings"

	sn "go.one-one.info/sn-go"
)

func parseDOSPrintInteger(text string) (dosEvalInteger, error) {
	text = strings.TrimSpace(text)
	negative := strings.HasPrefix(text, "-")
	if negative || strings.HasPrefix(text, "+") {
		text = text[1:]
	}
	if prefix, digits, ok := dosPrintBase(text); ok {
		value, err := parseDOSPrintRadix(digits, prefix)
		value.negative = negative && !value.isZero()
		return value, err
	}
	if text == "" {
		return dosEvalInteger{}, errDOSEvalSyntax
	}
	for i := range len(text) {
		if !dosDecimalDigit(text[i]) {
			return dosEvalInteger{}, errDOSEvalSyntax
		}
	}
	value, err := dosParseInteger(text)
	value.negative = negative && !value.isZero()
	return value, err
}

func dosPrintBase(text string) (shift uint32, digits string, ok bool) {
	if len(text) >= 2 && text[0] == '0' {
		switch text[1] {
		case 'b', 'B':
			return 1, text[2:], true
		case 'o', 'O':
			return 3, text[2:], true
		case 'x', 'X':
			return 4, text[2:], true
		}
	}
	return 0, "", false
}

func parseDOSPrintRadix(digits string, shift uint32) (dosEvalInteger, error) {
	var result dosEvalInteger
	if digits == "" {
		return result, errDOSEvalSyntax
	}
	digits = strings.TrimLeft(digits, "0")
	for i := range len(digits) {
		digit := strings.IndexByte("0123456789abcdef", digits[i]|0x20)
		if digit < 0 || digit >= 1<<shift {
			return dosEvalInteger{}, errDOSEvalSyntax
		}
		if sn.LeadingZeros(result.magnitude[:], dosIntegerSID) < shift {
			return dosEvalInteger{}, errDOSEvalRange
		}
		sn.ShiftLeft(result.magnitude[:], result.magnitude[:], shift, dosIntegerSID)
		result.magnitude[0] |= byte(digit)
	}
	return result, nil
}

func dosPrintRadixText(value dosEvalInteger, shift uint32, upper bool) string {
	const lowerDigits = "0123456789abcdef"
	const upperDigits = "0123456789ABCDEF"
	digits := lowerDigits
	if upper {
		digits = upperDigits
	}
	mask := byte(1<<shift - 1)
	var text []byte
	for {
		text = append(text, digits[value.magnitude[0]&mask])
		sn.ShiftRightU(value.magnitude[:], value.magnitude[:], shift, dosIntegerSID)
		if value.isZero() {
			break
		}
	}
	slices.Reverse(text)
	return string(text)
}

func (s dosPrintSpec) renderInteger(value dosEvalInteger) (string, error) {
	prefix := s.numericSign(value.negative)
	value.negative = false
	var shift uint32
	base := ""
	switch s.kind {
	case "b":
		shift, base = 1, "0b"
	case "o":
		shift, base = 3, "0o"
	case "x", "X":
		shift, base = 4, "0x"
	}
	if s.alternate {
		prefix += base
	}
	if shift == 0 {
		return s.pad(prefix, value.decimal(), true)
	}
	return s.pad(prefix, dosPrintRadixText(value, shift, s.kind == "X"), true)
}

func (s dosPrintSpec) numericSign(negative bool) string {
	if negative {
		return "-"
	}
	if s.sign {
		return "+"
	}
	return ""
}

func (s dosPrintSpec) renderReal(p *dosEvalParser, value dosEvalNumber) (string, error) {
	prefix := s.numericSign(sn.FIsSignMinus(value.bytes(), value.format))
	sn.FAbs(value.bytes(), value.bytes(), value.format)
	var text []byte
	switch {
	case !sn.FIsFinite(value.bytes(), value.format):
		text = sn.AppendFloatShortest(nil, value.bytes(), value.format)
	case s.kind == "e" || s.kind == "E":
		if s.precision < 0 {
			text = dosPrintShortestScientific(value)
		} else {
			size := sn.DecimalCharacterBufferBytes(value.format, s.precision+1)
			if size == 0 || size > maxBatchSize {
				return "", errDOSPrintLimit
			}
			text, _ = sn.AppendFloatDecimalContext(&p.ctx, nil, value.bytes(), value.format, s.precision+1)
		}
	case s.precision >= 0:
		size := sn.DecimalFixedBufferBytes(value.bytes(), value.format, s.precision)
		if size == 0 || size > maxBatchSize {
			return "", errDOSPrintLimit
		}
		text, _ = sn.AppendFloatFixedContext(&p.ctx, nil, value.bytes(), value.format, s.precision)
	default:
		text = sn.AppendFloatShortest(nil, value.bytes(), value.format)
	}
	formatted := strings.Replace(string(text), "e+", "e", 1)
	if s.kind == "E" && sn.FIsFinite(value.bytes(), value.format) {
		formatted = strings.ToUpper(formatted)
	}
	return s.pad(prefix, formatted, true)
}

func dosPrintShortestScientific(value dosEvalNumber) []byte {
	if sn.FIsZero(value.bytes(), value.format) {
		return []byte("0e0")
	}
	digits, exponent, _ := sn.FShortestDecimal(value.bytes(), value.format)
	text := []byte{digits[0]}
	if len(digits) > 1 {
		text = append(text, '.')
		text = append(text, digits[1:]...)
	}
	return strconv.AppendInt(append(text, 'e'), int64(exponent)+int64(len(digits))-1, 10)
}
