package main

import (
	"strconv"
	"strings"
	"unicode"

	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

const (
	dosEvalFormat   = sn.Binary256
	dosEvalMaxDepth = 32
)

var (
	errDOSEvalSyntax = localize.New("Invalid @EVAL expression")
	errDOSEvalDepth  = localize.New("@EVAL expression is nested too deeply")
	errDOSEvalDomain = localize.New("@EVAL operation has no real result")
	errDOSEvalZero   = localize.New("@EVAL division by zero")
	errDOSEvalRange  = localize.New("@EVAL result is out of range")
	errDOSEvalType   = localize.New("Invalid @EVAL argument type")
)

type dosEvalNumber struct {
	bits   [32]byte
	format sn.Format
}

func (n *dosEvalNumber) bytes() []byte { return n.bits[:n.format.Bytes()] }

type dosEvalParser struct {
	input string
	ctx   sn.Context
}

func evalDOSExpression(text string) (string, error) {
	p := dosEvalParser{input: text}
	value, err := p.expression(1, 0)
	if err != nil {
		return "", err
	}
	if p.input != "" {
		return "", errDOSEvalSyntax
	}
	return dosEvalDisplay(value), nil
}

func dosEvalDisplay(value any) string {
	switch v := value.(type) {
	case dosEvalInteger:
		return v.decimal()
	case dosEvalNumber:
		if sn.FIsZero(v.bytes(), v.format) {
			return "0"
		}
		return string(sn.AppendFloatShortest(nil, v.bytes(), v.format))
	case bool:
		return strconv.FormatBool(v)
	case string:
		return v
	default:
		return ""
	}
}

func (p *dosEvalParser) expression(minPrecedence, depth int) (any, error) {
	if depth >= dosEvalMaxDepth {
		return nil, errDOSEvalDepth
	}
	left, err := p.operand(depth)
	if err != nil {
		return nil, err
	}
	for {
		p.input = strings.TrimLeftFunc(p.input, unicode.IsSpace)
		if p.input == "" {
			return left, nil
		}
		operator, precedence := dosEvalOperator(p.input)
		if precedence < minPrecedence {
			return left, nil
		}
		p.input = p.input[len(operator):]
		right, err := p.expression(precedence+1, depth+1)
		if err != nil {
			return nil, err
		}
		left, err = p.combine(operator, left, right)
		if err != nil {
			return nil, err
		}
	}
}

func dosEvalOperator(input string) (string, int) {
	if strings.HasPrefix(input, "**") {
		return "**", 3
	}
	if strings.HasPrefix(input, "//") {
		return "//", 2
	}
	switch input[0] {
	case '+', '-':
		return input[:1], 1
	case '*', '/':
		return input[:1], 2
	default:
		return "", 0
	}
}

func (p *dosEvalParser) operand(depth int) (any, error) {
	signed, negative := false, false
	for {
		p.input = strings.TrimLeftFunc(p.input, unicode.IsSpace)
		if p.input == "" {
			return nil, errDOSEvalSyntax
		}
		if p.input[0] != '+' && p.input[0] != '-' {
			break
		}
		signed = true
		if p.input[0] == '-' {
			negative = !negative
		}
		p.input = p.input[1:]
	}
	value, err := p.primary(depth)
	if err != nil {
		return nil, err
	}
	if !signed {
		return value, nil
	}
	switch number := value.(type) {
	case dosEvalInteger:
		if negative {
			number = number.negate()
		}
		return number, nil
	case dosEvalNumber:
		if negative {
			sn.FNegate(number.bytes(), number.bytes(), number.format)
		}
		return number, nil
	default:
		return nil, errDOSEvalType
	}
}

func (p *dosEvalParser) primary(depth int) (any, error) {
	switch p.input[0] {
	case '(':
		p.input = p.input[1:]
		value, err := p.expression(1, depth+1)
		if err != nil {
			return nil, err
		}
		if !p.consume(')') {
			return nil, errDOSEvalSyntax
		}
		return value, nil
	case '"':
		value, rest, ok := strings.Cut(p.input[1:], "\"")
		if !ok {
			return nil, errDOSEvalSyntax
		}
		p.input = rest
		return value, nil
	}
	if !dosIdentifierStart(p.input[0]) {
		return p.number()
	}
	name := strings.ToUpper(p.identifier())
	if p.consume('(') {
		arguments, err := p.sequence(')', depth)
		if err != nil {
			return nil, err
		}
		return p.function(name, arguments)
	}
	switch name {
	case "INF", "NAN":
		return p.parseNumber(name, dosEvalFormat)
	case "TRUE", "FALSE":
		return name == "TRUE", nil
	}
	return nil, errDOSEvalSyntax
}

func (p *dosEvalParser) consume(token byte) bool {
	p.input = strings.TrimLeftFunc(p.input, unicode.IsSpace)
	if len(p.input) == 0 || p.input[0] != token {
		return false
	}
	p.input = p.input[1:]
	return true
}

func (p *dosEvalParser) identifier() string {
	end := 0
	for end < len(p.input) && dosIdentifierByte(p.input[end]) {
		end++
	}
	name := p.input[:end]
	p.input = p.input[end:]
	return name
}

func (p *dosEvalParser) sequence(closing byte, depth int) ([]any, error) {
	if p.consume(closing) {
		return nil, nil
	}
	var values []any
	for {
		value, err := p.expression(1, depth+1)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
		if p.consume(closing) {
			return values, nil
		}
		if !p.consume(',') {
			return nil, errDOSEvalSyntax
		}
	}
}

func (p *dosEvalParser) number() (any, error) {
	end := 0
	for end < len(p.input) && (dosDecimalDigit(p.input[end]) || p.input[end] == '.') {
		end++
	}
	if end < len(p.input) && (p.input[end] == 'e' || p.input[end] == 'E') {
		end++
		if end < len(p.input) && (p.input[end] == '+' || p.input[end] == '-') {
			end++
		}
		for end < len(p.input) && dosDecimalDigit(p.input[end]) {
			end++
		}
	}
	text := p.input[:end]
	p.input = p.input[end:]
	format := dosEvalFormat
	if p.input != "" && (p.input[0] == 'f' || p.input[0] == 'F') {
		suffix := p.identifier()
		var ok bool
		format, ok = dosEvalNamedFormat("binary" + suffix[1:])
		if !ok {
			return nil, errDOSEvalSyntax
		}
		return p.parseNumber(text, format)
	}
	if text != "" && !strings.ContainsAny(text, ".eE") {
		return dosParseInteger(text)
	}
	return p.parseNumber(text, format)
}

func (p *dosEvalParser) parseNumber(text string, format sn.Format) (dosEvalNumber, error) {
	number := dosEvalNumber{format: format}
	parse := sn.FFromDecimalTextContext
	magnitude := strings.TrimLeft(text, "+-")
	if strings.HasPrefix(strings.ToLower(magnitude), "0x") {
		parse = sn.FFromHexContext
	}
	status, ok := parse(&p.ctx, text, number.bytes(), format)
	if !ok {
		return number, errDOSEvalSyntax
	}
	return number, dosEvalStatus(status)
}

func (p *dosEvalParser) combine(operator string, left, right any) (any, error) {
	x, leftInt := left.(dosEvalInteger)
	y, rightInt := right.(dosEvalInteger)
	if leftInt && rightInt {
		switch operator {
		case "+":
			return x.add(y)
		case "-":
			return x.add(y.negate())
		case "*":
			return x.multiply(y)
		case "//":
			return x.divide(y, false)
		case "**":
			if !y.negative {
				return x.power(y)
			}
		}
	}
	switch operator {
	case "+":
		return dosEvalBinary(sn.FAddContext).run(p, []any{left, right})
	case "-":
		return dosEvalBinary(sn.FSubContext).run(p, []any{left, right})
	case "*":
		return dosEvalBinary(sn.FMulContext).run(p, []any{left, right})
	case "/":
		return dosEvalBinary(dosEvalDivide).run(p, []any{left, right})
	case "//":
		return nil, errDOSEvalType
	case "**":
		return dosEvalBinary(sn.FPowContext).run(p, []any{left, right})
	}
	return nil, errDOSEvalSyntax
}

func dosEvalDivide(ctx *sn.Context, x, y, result []byte, format sn.Format) sn.Status {
	if sn.FIsZero(y, format) {
		return sn.StatusFDBZ
	}
	return sn.FDivContext(ctx, x, y, result, format)
}

func dosEvalStatus(status sn.Status) error {
	switch {
	case status&sn.StatusInvalidOp != 0:
		return errDOSEvalDomain
	case status&sn.StatusFDBZ != 0:
		return errDOSEvalZero
	case status&(sn.StatusFOverflow|sn.StatusFUnderflow) != 0:
		return errDOSEvalRange
	}
	return nil
}
