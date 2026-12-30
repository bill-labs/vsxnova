package main

import (
	"encoding/binary"
	"strings"

	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

type dosEvalCall struct {
	arity int
	run   func(*dosEvalParser, []any) (any, error)
}

type dosUnaryMath func(*sn.Context, []byte, []byte, sn.Format) sn.Status
type dosBinaryMath func(*sn.Context, []byte, []byte, []byte, sn.Format) sn.Status
type dosTernaryMath func(*sn.Context, []byte, []byte, []byte, []byte, sn.Format) sn.Status
type dosIntegerMath func(*sn.Context, []byte, []byte, int32, sn.Format) sn.Status

var dosEvalCalls = map[string]dosEvalCall{
	"PI":          dosEvalConstant(sn.FConstPiContext),
	"E":           dosEvalConstant(sn.FConstEContext),
	"ABS":         {1, dosEvalAbs},
	"SQRT":        dosEvalUnary(sn.FSqrtContext),
	"RSQRT":       dosEvalUnary(sn.FRSqrtContext),
	"CBRT":        dosEvalUnary(sn.FCbrtContext),
	"ROOT":        dosEvalBinary(sn.FRootContext),
	"ROOTN":       dosEvalWithCount(sn.FRootNContext),
	"POW":         dosEvalBinary(sn.FPowContext),
	"POWR":        dosEvalBinary(sn.FPowRContext),
	"POWN":        dosEvalWithCount(sn.FPowIContext),
	"COMPOUND":    dosEvalWithCount(sn.FCompoundNContext),
	"EXP":         dosEvalUnary(sn.FExpEContext),
	"EXPM1":       dosEvalUnary(sn.FExpM1Context),
	"EXP2":        dosEvalUnary(sn.FExpBContext),
	"EXP2M1":      dosEvalUnary(sn.FExp2M1Context),
	"EXP10":       dosEvalUnary(sn.FExpTContext),
	"EXP10M1":     dosEvalUnary(sn.FExp10M1Context),
	"LOG":         dosEvalUnary(sn.FLogEContext),
	"LOG2":        dosEvalUnary(sn.FLogBContext),
	"LOG10":       dosEvalUnary(sn.FLogTContext),
	"LOGP1":       dosEvalUnary(sn.FLog1PContext),
	"LOG2P1":      dosEvalUnary(sn.FLog2P1Context),
	"LOG10P1":     dosEvalUnary(sn.FLog10P1Context),
	"LOG_BASE":    dosEvalBinary(sn.FLogContext),
	"SIN":         dosEvalUnary(sn.FSinContext),
	"COS":         dosEvalUnary(sn.FCosContext),
	"TAN":         dosEvalUnary(sn.FTanContext),
	"COT":         dosEvalUnary(sn.FCotContext),
	"ASIN":        dosEvalUnary(sn.FAsinContext),
	"ACOS":        dosEvalUnary(sn.FAcosContext),
	"ATAN":        dosEvalUnary(sn.FAtanContext),
	"ACOT":        dosEvalUnary(sn.FAcotContext),
	"ATAN2":       dosEvalBinary(sn.FAtan2Context),
	"SINH":        dosEvalUnary(sn.FSinhContext),
	"COSH":        dosEvalUnary(sn.FCoshContext),
	"TANH":        dosEvalUnary(sn.FTanhContext),
	"ASINH":       dosEvalUnary(sn.FAsinhContext),
	"ACOSH":       dosEvalUnary(sn.FAcoshContext),
	"ATANH":       dosEvalUnary(sn.FAtanhContext),
	"SIN_PI":      dosEvalUnary(sn.FSinPiContext),
	"COS_PI":      dosEvalUnary(sn.FCosPiContext),
	"TAN_PI":      dosEvalUnary(sn.FTanPiContext),
	"ASIN_PI":     dosEvalUnary(sn.FAsinPiContext),
	"ACOS_PI":     dosEvalUnary(sn.FAcosPiContext),
	"ATAN_PI":     dosEvalUnary(sn.FAtanPiContext),
	"ACOT_PI":     dosEvalUnary(sn.FAcotPiContext),
	"ATAN2_PI":    dosEvalBinary(sn.FAtan2PiContext),
	"HYPOT":       dosEvalBinary(sn.FHypotContext),
	"FMA":         dosEvalTernary(sn.FFMAContext),
	"FDIM":        dosEvalBinary(sn.FDimContext),
	"FMOD":        dosEvalBinary(sn.FModContext),
	"MOD":         {2, dosEvalMod},
	"REMAINDER":   dosEvalBinary(sn.FRemContext),
	"COPYSIGN":    dosEvalBinary(dosEvalCopySign),
	"NEXT_UP":     dosEvalUnary(sn.FNextUpContext),
	"NEXT_DOWN":   dosEvalUnary(sn.FNextDownContext),
	"NEXTAFTER":   dosEvalBinary(sn.FNextAfterContext),
	"SCALEB":      dosEvalWithCount(sn.FScaleContext),
	"LOGB":        dosEvalUnary(sn.FILogBFPContext),
	"ILOGB":       {1, dosEvalILogB},
	"FLOOR":       dosEvalRound(sn.RoundDown),
	"CEIL":        dosEvalRound(sn.RoundUp),
	"TRUNC":       dosEvalRound(sn.RoundTowardZero),
	"ROUND":       dosEvalRound(sn.RoundHalfAway),
	"ROUND_EVEN":  dosEvalRound(sn.RoundNearestEven),
	"ROUND_EXACT": dosEvalUnary(sn.FRoundToIntegralContext),

	"MINIMUM":                  dosEvalMinMax(0),
	"MAXIMUM":                  dosEvalMinMax(sn.MinMaxMaximum),
	"MINIMUM_NUMBER":           dosEvalMinMax(sn.MinMaxNumber),
	"MAXIMUM_NUMBER":           dosEvalMinMax(sn.MinMaxMaximum | sn.MinMaxNumber),
	"MINIMUM_MAGNITUDE":        dosEvalMinMax(sn.MinMaxMagnitude),
	"MAXIMUM_MAGNITUDE":        dosEvalMinMax(sn.MinMaxMaximum | sn.MinMaxMagnitude),
	"MINIMUM_MAGNITUDE_NUMBER": dosEvalMinMax(sn.MinMaxMagnitude | sn.MinMaxNumber),
	"MAXIMUM_MAGNITUDE_NUMBER": dosEvalMinMax(sn.MinMaxMaximum | sn.MinMaxMagnitude | sn.MinMaxNumber),
	"IS_ZERO":                  dosEvalPredicate(sn.FIsZero),
	"IS_NORMAL":                dosEvalPredicate(sn.FIsNormal),
	"IS_SUBNORMAL":             dosEvalPredicate(sn.FIsSubnormal),
	"IS_FINITE":                dosEvalPredicate(sn.FIsFinite),
	"IS_INF":                   dosEvalPredicate(sn.FIsInf),
	"IS_NAN":                   dosEvalPredicate(sn.FIsNaN),
	"IS_SIGNALING":             dosEvalPredicate(sn.FIsSignalingNaN),
	"IS_SIGN_MINUS":            dosEvalPredicate(sn.FIsSignMinus),
	"IS_CANONICAL":             dosEvalPredicate(sn.FIsCanonical),
	"CLASS":                    {1, dosEvalClass},
	"TOTAL_ORDER":              dosEvalOrder(false),
	"TOTAL_ORDER_MAG":          dosEvalOrder(true),

	"COMPARE_QUIET_EQUAL":                 dosEvalCompare(sn.CompareQuietEqual),
	"COMPARE_QUIET_NOT_EQUAL":             dosEvalCompare(sn.CompareQuietNotEqual),
	"COMPARE_QUIET_GREATER":               dosEvalCompare(sn.CompareQuietGreater),
	"COMPARE_QUIET_GREATER_EQUAL":         dosEvalCompare(sn.CompareQuietGreaterEqual),
	"COMPARE_QUIET_GREATER_UNORDERED":     dosEvalCompare(sn.CompareQuietGreaterUnordered),
	"COMPARE_QUIET_NOT_GREATER":           dosEvalCompare(sn.CompareQuietNotGreater),
	"COMPARE_QUIET_LESS":                  dosEvalCompare(sn.CompareQuietLess),
	"COMPARE_QUIET_LESS_EQUAL":            dosEvalCompare(sn.CompareQuietLessEqual),
	"COMPARE_QUIET_LESS_UNORDERED":        dosEvalCompare(sn.CompareQuietLessUnordered),
	"COMPARE_QUIET_NOT_LESS":              dosEvalCompare(sn.CompareQuietNotLess),
	"COMPARE_QUIET_UNORDERED":             dosEvalCompare(sn.CompareQuietUnordered),
	"COMPARE_QUIET_ORDERED":               dosEvalCompare(sn.CompareQuietOrdered),
	"COMPARE_SIGNALING_EQUAL":             dosEvalCompare(sn.CompareSignalingEqual),
	"COMPARE_SIGNALING_NOT_EQUAL":         dosEvalCompare(sn.CompareSignalingNotEqual),
	"COMPARE_SIGNALING_GREATER":           dosEvalCompare(sn.CompareSignalingGreater),
	"COMPARE_SIGNALING_GREATER_EQUAL":     dosEvalCompare(sn.CompareSignalingGreaterEqual),
	"COMPARE_SIGNALING_GREATER_UNORDERED": dosEvalCompare(sn.CompareSignalingGreaterUnordered),
	"COMPARE_SIGNALING_NOT_GREATER":       dosEvalCompare(sn.CompareSignalingNotGreater),
	"COMPARE_SIGNALING_LESS":              dosEvalCompare(sn.CompareSignalingLess),
	"COMPARE_SIGNALING_LESS_EQUAL":        dosEvalCompare(sn.CompareSignalingLessEqual),
	"COMPARE_SIGNALING_LESS_UNORDERED":    dosEvalCompare(sn.CompareSignalingLessUnordered),
	"COMPARE_SIGNALING_NOT_LESS":          dosEvalCompare(sn.CompareSignalingNotLess),

	"FORMAT_OF":         {1, dosEvalFormatOf},
	"FORMAT_FIXED":      dosEvalFormatText(0, sn.AppendFloatFixedContext),
	"FORMAT_SCIENTIFIC": dosEvalFormatText(1, sn.AppendFloatDecimalContext),
	"FORMAT_HEX":        {1, dosEvalFormatHex},
	"ADD_TO":            dosEvalBinaryTo(sn.FAddToContext),
	"SUB_TO":            dosEvalBinaryTo(sn.FSubToContext),
	"MUL_TO":            dosEvalBinaryTo(sn.FMulToContext),
	"DIV_TO":            dosEvalBinaryTo(dosEvalDivideTo),
	"SQRT_TO":           {2, dosEvalSqrtTo},
	"FMA_TO":            {4, dosEvalFMATo},
	"TO_INTEGER":        dosEvalToInteger(false, false, false),
	"TO_INTEGER_EXACT":  dosEvalToInteger(true, false, false),
	"FROMFP":            dosEvalToInteger(false, true, false),
	"FROMFPX":           dosEvalToInteger(true, true, false),
	"UFROMFP":           dosEvalToInteger(false, true, true),
	"UFROMFPX":          dosEvalToInteger(true, true, true),
}

func (p *dosEvalParser) function(name string, arguments []any) (any, error) {
	call, ok := dosEvalCalls[name]
	if !ok {
		return nil, localize.Errorf("Unknown @EVAL function %s", name)
	}
	if len(arguments) != call.arity {
		return nil, localize.Errorf("%w: %s needs %d argument(s)", errDOSEvalSyntax, name, call.arity)
	}
	return call.run(p, arguments)
}

func (p *dosEvalParser) real(value any) (dosEvalNumber, error) {
	if number, ok := value.(dosEvalNumber); ok {
		return number, nil
	}
	return p.realInFormat(value, dosEvalFormat)
}

func (p *dosEvalParser) realInFormat(value any, format sn.Format) (dosEvalNumber, error) {
	result := dosEvalNumber{format: format}
	switch number := value.(type) {
	case dosEvalInteger:
		status := sn.FromUIntegerContext(&p.ctx, number.magnitude[:], result.bytes(), dosIntegerSID, format)
		if number.negative {
			sn.FNegate(result.bytes(), result.bytes(), format)
		}
		return result, dosEvalStatus(status)
	case dosEvalNumber:
		if number.format == format {
			return number, nil
		}
		status := sn.FConvertContext(&p.ctx, number.bytes(), result.bytes(), number.format, format)
		return result, dosEvalStatus(status)
	default:
		return result, errDOSEvalType
	}
}

func (p *dosEvalParser) realOperands(args []any) ([3]dosEvalNumber, error) {
	var numbers [3]dosEvalNumber
	for i, arg := range args {
		var err error
		numbers[i], err = p.real(arg)
		if err != nil {
			return numbers, err
		}
	}
	return numbers, nil
}

func (p *dosEvalParser) matchingNumbers(args []any) ([3]dosEvalNumber, sn.Format, error) {
	var numbers [3]dosEvalNumber
	format, hasReal := sn.Binary32, false
	for _, arg := range args {
		if number, ok := arg.(dosEvalNumber); ok {
			format, hasReal = max(format, number.format), true
		}
	}
	if !hasReal {
		format = dosEvalFormat
	}
	for i, arg := range args {
		var err error
		numbers[i], err = p.realInFormat(arg, format)
		if err != nil {
			return numbers, format, err
		}
	}
	return numbers, format, nil
}

func dosEvalConstant(op func(*sn.Context, []byte, sn.Format) sn.Status) dosEvalCall {
	return dosEvalCall{0, func(p *dosEvalParser, _ []any) (any, error) {
		result := dosEvalNumber{format: dosEvalFormat}
		status := op(&p.ctx, result.bytes(), result.format)
		return result, dosEvalStatus(status)
	}}
}

func dosEvalUnary(op dosUnaryMath) dosEvalCall {
	return dosEvalCall{1, func(p *dosEvalParser, args []any) (any, error) {
		x, err := p.real(args[0])
		if err != nil {
			return nil, err
		}
		result := dosEvalNumber{format: x.format}
		status := op(&p.ctx, x.bytes(), result.bytes(), x.format)
		return result, dosEvalStatus(status)
	}}
}

func dosEvalBinary(op dosBinaryMath) dosEvalCall {
	return dosEvalCall{2, func(p *dosEvalParser, args []any) (any, error) {
		x, format, err := p.matchingNumbers(args)
		if err != nil {
			return nil, err
		}
		result := dosEvalNumber{format: format}
		status := op(&p.ctx, x[0].bytes(), x[1].bytes(), result.bytes(), format)
		return result, dosEvalStatus(status)
	}}
}

func dosEvalTernary(op dosTernaryMath) dosEvalCall {
	return dosEvalCall{3, func(p *dosEvalParser, args []any) (any, error) {
		x, format, err := p.matchingNumbers(args)
		if err != nil {
			return nil, err
		}
		result := dosEvalNumber{format: format}
		status := op(&p.ctx, x[0].bytes(), x[1].bytes(), x[2].bytes(), result.bytes(), format)
		return result, dosEvalStatus(status)
	}}
}

func dosEvalWithCount(op dosIntegerMath) dosEvalCall {
	return dosEvalCall{2, func(p *dosEvalParser, args []any) (any, error) {
		x, err := p.real(args[0])
		if err != nil {
			return nil, err
		}
		count, err := p.count(args[1])
		if err != nil {
			return nil, err
		}
		result := dosEvalNumber{format: x.format}
		status := op(&p.ctx, x.bytes(), result.bytes(), count, x.format)
		return result, dosEvalStatus(status)
	}}
}

func (p *dosEvalParser) count(value any) (int32, error) {
	if integer, ok := value.(dosEvalInteger); ok {
		if !integer.fits(32, false) {
			return 0, errDOSEvalRange
		}
		magnitude := int64(binary.LittleEndian.Uint32(integer.magnitude[:]))
		if integer.negative {
			magnitude = -magnitude
		}
		return int32(magnitude), nil
	}
	number, ok := value.(dosEvalNumber)
	if !ok {
		return 0, errDOSEvalType
	}
	var result int64
	status := sn.FFromFPContext(&p.ctx, number.bytes(), &result, sn.RoundTowardZero, 32, number.format)
	if status&sn.StatusInvalidOp != 0 {
		return 0, errDOSEvalRange
	}
	if status&sn.StatusFInexact != 0 {
		return 0, localize.Errorf("%w: expected an integer", errDOSEvalType)
	}
	return int32(result), nil
}

func dosEvalAbs(_ *dosEvalParser, args []any) (any, error) {
	switch x := args[0].(type) {
	case dosEvalInteger:
		x.negative = false
		return x, nil
	case dosEvalNumber:
		sn.FAbs(x.bytes(), x.bytes(), x.format)
		return x, nil
	default:
		return nil, errDOSEvalType
	}
}

func dosEvalMod(_ *dosEvalParser, args []any) (any, error) {
	x, xOK := args[0].(dosEvalInteger)
	y, yOK := args[1].(dosEvalInteger)
	if !xOK || !yOK {
		return nil, errDOSEvalType
	}
	return x.divide(y, true)
}

func dosEvalCopySign(_ *sn.Context, x, y, result []byte, format sn.Format) sn.Status {
	sn.FCopySign(x, y, result, format)
	return 0
}

func dosEvalRound(mode sn.RoundingMode) dosEvalCall {
	return dosEvalUnary(func(ctx *sn.Context, x, result []byte, format sn.Format) sn.Status {
		return sn.FRoundContext(ctx, x, result, mode|sn.RoundQuiet, format)
	})
}

func dosEvalMinMax(mode sn.MinMaxControl) dosEvalCall {
	return dosEvalBinary(func(ctx *sn.Context, x, y, result []byte, format sn.Format) sn.Status {
		return sn.FMinMaxContext(ctx, x, y, result, mode, format)
	})
}

func dosEvalPredicate(test func([]byte, sn.Format) bool) dosEvalCall {
	return dosEvalCall{1, func(p *dosEvalParser, args []any) (any, error) {
		x, err := p.real(args[0])
		if err != nil {
			return nil, err
		}
		return test(x.bytes(), x.format), nil
	}}
}

func dosEvalOrder(magnitude bool) dosEvalCall {
	return dosEvalCall{2, func(p *dosEvalParser, args []any) (any, error) {
		if order, ok := dosEvalIntegerOrder(args[0], args[1], magnitude); ok {
			if order == 0 && !magnitude {
				return dosEvalSignMinus(args[0]) || !dosEvalSignMinus(args[1]), nil
			}
			return order <= 0, nil
		}
		x, format, err := p.matchingNumbers(args)
		if err != nil {
			return nil, err
		}
		if magnitude {
			return sn.FTotalOrderMag(x[0].bytes(), x[1].bytes(), format), nil
		}
		return sn.FTotalOrder(x[0].bytes(), x[1].bytes(), format), nil
	}}
}

func dosEvalCompare(test sn.ComparisonPredicate) dosEvalCall {
	return dosEvalCall{2, func(p *dosEvalParser, args []any) (any, error) {
		if order, ok := dosEvalIntegerOrder(args[0], args[1], false); ok {
			// Feed the exact ordering to the same IEEE predicate implementation.
			x := dosSmallInteger(1)
			if order == 0 {
				x = dosEvalInteger{}
			} else if order < 0 {
				x = x.negate()
			}
			args = []any{x, dosEvalInteger{}}
		}
		x, err := p.realOperands(args)
		if err != nil {
			return nil, err
		}
		result, status := sn.FCompareIEEEContext(&p.ctx, x[0].bytes(), x[1].bytes(), test, x[0].format, x[1].format)
		return result, dosEvalStatus(status)
	}}
}

func dosEvalClass(p *dosEvalParser, args []any) (any, error) {
	x, err := p.real(args[0])
	if err != nil {
		return nil, err
	}
	names := [...]string{
		sn.ClassSignalingNaN: "signaling_nan", sn.ClassQuietNaN: "quiet_nan",
		sn.ClassNegativeInfinity: "negative_infinity", sn.ClassPositiveInfinity: "positive_infinity",
		sn.ClassNegativeNormal: "negative_normal", sn.ClassPositiveNormal: "positive_normal",
		sn.ClassNegativeSubnormal: "negative_subnormal", sn.ClassPositiveSubnormal: "positive_subnormal",
		sn.ClassNegativeZero: "negative_zero", sn.ClassPositiveZero: "positive_zero",
		sn.ClassUnsupported: "unsupported",
	}
	return names[sn.FClass(x.bytes(), x.format)], nil
}

func dosEvalILogB(p *dosEvalParser, args []any) (any, error) {
	x, err := p.real(args[0])
	if err != nil {
		return nil, err
	}
	if !sn.FIsFinite(x.bytes(), x.format) || sn.FIsZero(x.bytes(), x.format) {
		return nil, errDOSEvalDomain
	}
	exponent := int64(sn.FILogBContext(&p.ctx, x.bytes(), x.format))
	if exponent < 0 {
		return dosSmallInteger(uint64(-exponent)).negate(), nil
	}
	return dosSmallInteger(uint64(exponent)), nil
}

var dosEvalFormatNames = [...]string{
	sn.Binary32: "binary32", sn.Binary64: "binary64", sn.Binary128: "binary128", sn.Binary256: "binary256",
}

func dosEvalNamedFormat(name string) (sn.Format, bool) {
	for format, spelling := range dosEvalFormatNames {
		if strings.EqualFold(name, spelling) {
			return sn.Format(format), true
		}
	}
	return 0, false
}

func dosEvalFormatArg(value any) (sn.Format, error) {
	name, ok := value.(string)
	if !ok {
		return 0, errDOSEvalType
	}
	format, ok := dosEvalNamedFormat(name)
	if !ok {
		return 0, localize.Errorf("Unknown @EVAL number format %q", name)
	}
	return format, nil
}
