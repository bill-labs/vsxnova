package main

import (
	"strings"

	sn "go.one-one.info/sn-go"
)

func dosEvalFormatOf(p *dosEvalParser, args []any) (any, error) {
	x, err := p.real(args[0])
	if err != nil {
		return nil, err
	}
	return dosEvalFormatNames[x.format], nil
}

func dosEvalFormatText(minimum int32, format func(*sn.Context, []byte, []byte, sn.Format, int) ([]byte, sn.Status)) dosEvalCall {
	return dosEvalCall{2, func(p *dosEvalParser, args []any) (any, error) {
		digits, err := p.count(args[1])
		if err != nil {
			return nil, err
		}
		// Bound the formatted result by the shell's expansion limit before allocating.
		if digits < minimum || digits > maxBatchSize {
			return nil, errDOSEvalRange
		}
		if n, ok := args[0].(dosEvalInteger); minimum == 0 && ok {
			text := n.decimal()
			if digits == 0 {
				return text, nil
			}
			if len(text)+1+int(digits) > maxBatchSize {
				return nil, errDOSEvalRange
			}
			return text + "." + strings.Repeat("0", int(digits)), nil
		}
		x, err := p.real(args[0])
		if err != nil {
			return nil, err
		}
		size := sn.DecimalCharacterBufferBytes(x.format, int(digits))
		if minimum == 0 {
			size = sn.DecimalFixedBufferBytes(x.bytes(), x.format, int(digits))
		}
		if size == 0 || size > maxBatchSize {
			return nil, errDOSEvalRange
		}
		text, status := format(&p.ctx, nil, x.bytes(), x.format, int(digits))
		return string(text), dosEvalStatus(status)
	}}
}

func dosEvalFormatHex(p *dosEvalParser, args []any) (any, error) {
	x, err := p.real(args[0])
	if err != nil {
		return nil, err
	}
	text, status := sn.AppendFloatHexContext(&p.ctx, nil, x.bytes(), x.format, -1)
	return string(text), dosEvalStatus(status)
}

func dosEvalBinaryTo(op func(*sn.Context, []byte, []byte, []byte, sn.Format, sn.Format, sn.Format) sn.Status) dosEvalCall {
	return dosEvalCall{3, func(p *dosEvalParser, args []any) (any, error) {
		x, err := p.realOperands(args[:2])
		if err != nil {
			return nil, err
		}
		format, err := dosEvalFormatArg(args[2])
		if err != nil {
			return nil, err
		}
		result := dosEvalNumber{format: format}
		status := op(&p.ctx, x[0].bytes(), x[1].bytes(), result.bytes(), x[0].format, x[1].format, format)
		return result, dosEvalStatus(status)
	}}
}

func dosEvalDivideTo(ctx *sn.Context, x, y, result []byte, xFormat, yFormat, format sn.Format) sn.Status {
	if sn.FIsZero(y, yFormat) {
		return sn.StatusFDBZ
	}
	return sn.FDivToContext(ctx, x, y, result, xFormat, yFormat, format)
}

func dosEvalSqrtTo(p *dosEvalParser, args []any) (any, error) {
	x, err := p.real(args[0])
	if err != nil {
		return nil, err
	}
	format, err := dosEvalFormatArg(args[1])
	if err != nil {
		return nil, err
	}
	result := dosEvalNumber{format: format}
	status := sn.FSqrtToContext(&p.ctx, x.bytes(), result.bytes(), x.format, format)
	return result, dosEvalStatus(status)
}

func dosEvalFMATo(p *dosEvalParser, args []any) (any, error) {
	x, err := p.realOperands(args[:3])
	if err != nil {
		return nil, err
	}
	format, err := dosEvalFormatArg(args[3])
	if err != nil {
		return nil, err
	}
	result := dosEvalNumber{format: format}
	status := sn.FFMAToContext(&p.ctx, x[0].bytes(), x[1].bytes(), x[2].bytes(), result.bytes(), x[0].format, x[1].format, x[2].format, format)
	return result, dosEvalStatus(status)
}

func dosEvalToInteger(exact, hasWidth, unsigned bool) dosEvalCall {
	arity := 2
	if hasWidth {
		arity = 3
	}
	return dosEvalCall{arity, func(p *dosEvalParser, args []any) (any, error) {
		direction, ok := args[1].(string)
		if !ok {
			return nil, errDOSEvalType
		}
		mode, ok := dosEvalRoundingModes[direction]
		if !ok {
			return nil, errDOSEvalType
		}
		if !exact {
			mode |= sn.RoundQuiet
		}
		width := int32(dosIntegerBits)
		if hasWidth {
			count, err := p.count(args[2])
			if err != nil {
				return nil, err
			}
			if count < 1 || count > width {
				return nil, errDOSEvalRange
			}
			width = count
		}
		result, err := p.integer(args[0], mode)
		if err != nil {
			return nil, err
		}
		if !result.fits(width, unsigned) {
			return nil, errDOSEvalRange
		}
		return result, nil
	}}
}

func (p *dosEvalParser) integer(value any, mode sn.RoundingMode) (dosEvalInteger, error) {
	switch x := value.(type) {
	case dosEvalInteger:
		return x, nil
	case dosEvalNumber:
		if !sn.FIsFinite(x.bytes(), x.format) {
			return dosEvalInteger{}, errDOSEvalDomain
		}
		status := sn.FRoundContext(&p.ctx, x.bytes(), x.bytes(), mode, x.format)
		if err := dosEvalStatus(status); err != nil {
			return dosEvalInteger{}, err
		}
		negative := sn.FIsSignMinus(x.bytes(), x.format)
		sn.FAbs(x.bytes(), x.bytes(), x.format)
		var result dosEvalInteger
		status = sn.FToUIntegerContext(&p.ctx, x.bytes(), result.magnitude[:], sn.RoundTowardZero, x.format, dosIntegerSID)
		if status&sn.StatusInvalidOp != 0 {
			return dosEvalInteger{}, errDOSEvalRange
		}
		result.negative = negative && !result.isZero()
		return result, dosEvalStatus(status)
	default:
		return dosEvalInteger{}, errDOSEvalType
	}
}

var dosEvalRoundingModes = map[string]sn.RoundingMode{
	"nearest_even": sn.RoundNearestEven,
	"nearest_away": sn.RoundHalfAway,
	"upward":       sn.RoundUp,
	"downward":     sn.RoundDown,
	"toward_zero":  sn.RoundTowardZero,
}
