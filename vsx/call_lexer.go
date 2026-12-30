package vsx

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx/basicnum"
)

const callBuffer uint16 = 0xf41f // KBUF, the tokenized direct input buffer
const callBufferSize = 318

type parsedCall struct {
	name      string
	text      []byte
	arguments uint16 // offset of the first BASIC character after the name
	outputs   []callOutputVariable
}

type callVariableName struct{ typ, first, second byte }

type callOutputVariable struct {
	name    string
	key     callVariableName
	address uint16
	used    bool
}

var callNumber = regexp.MustCompile(`^[+-]?(?:&[Hh][0-9A-Fa-f]+|&[Oo][0-7]+|&[Bb][01]+|(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[EeDd][+-]?[0-9]+|[%!#])?)$`)
var callOutput = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*[%$!#]$`)

func (s *consoleIO) lexCall(text string) (parsedCall, error) {
	var call parsedCall
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > DOSCommandTailLimit {
		return call, localize.Errorf("invalid or oversized CALL text")
	}
	text = strings.TrimSpace(text)
	i := 0
	for i < len(text) && (basicNameCharacter(asciiUpper(text[i])) || text[i] == '_') {
		i++
	}
	if i == 0 || !basicLetter(asciiUpper(text[0])) || i > 15 {
		return call, localize.Errorf("CALL name must be 1..15 ASCII identifier characters")
	}
	call.name = strings.ToUpper(text[:i])
	call.text = append([]byte{0xca, ' '}, call.name...)
	for i < len(text) && (text[i] == ' ' || text[i] == '\t') {
		call.text = append(call.text, text[i])
		i++
	}
	call.arguments = uint16(len(call.text))
	if i < len(text) {
		if text[i] != '(' || text[len(text)-1] != ')' {
			return parsedCall{}, localize.Errorf("usage: call NAME[(arguments)]")
		}
		if err := s.lexCallArguments(&call, text[i+1:len(text)-1]); err != nil {
			return parsedCall{}, err
		}
	}
	if len(call.text) >= callBufferSize {
		return parsedCall{}, localize.Errorf("CALL token text exceeds %d bytes", callBufferSize-1)
	}
	call.text = append(call.text, 0)
	return call, nil
}

func (s *consoleIO) lexCallArguments(call *parsedCall, text string) error {
	call.text = append(call.text, '(')
	for {
		start := len(text) - len(strings.TrimLeft(text, " \t"))
		call.text = append(call.text, text[:start]...)
		text = text[start:]
		if text == "" {
			call.text = append(call.text, ')')
			return nil
		}
		end := strings.IndexByte(text, ',')
		if end < 0 {
			end = len(text)
		}
		if text[0] == '"' {
			close := strings.IndexByte(text[1:], '"')
			if close < 0 {
				return localize.Errorf("unterminated CALL string")
			}
			end = close + 2
			var err error
			call.text, err = s.appendCallString(call.text, text[1:end-1])
			if err != nil {
				return err
			}
		} else {
			arg := strings.TrimRight(text[:end], " \t")
			end = len(arg)
			if callOutput.MatchString(arg) {
				arg = strings.ToUpper(arg)
				name := callVariableName{typ: callOutputType(arg[len(arg)-1]), first: arg[0]}
				if len(arg) > 2 {
					name.second = arg[1]
				}
				for _, prior := range call.outputs {
					if name == prior.key {
						return localize.Errorf("duplicate BASIC output variable %s", arg)
					}
				}
				call.outputs = append(call.outputs, callOutputVariable{name: arg, key: name})
				call.text = append(call.text, arg...)
			} else if arg != "" {
				var err error
				call.text, err = appendCallNumber(call.text, arg)
				if err != nil {
					return err
				}
			}
		}
		text = text[end:]
		space := len(text) - len(strings.TrimLeft(text, " \t"))
		call.text = append(call.text, text[:space]...)
		text = text[space:]
		if text == "" {
			call.text = append(call.text, ')')
			return nil
		}
		if text[0] != ',' {
			return localize.Errorf("expected comma after CALL argument")
		}
		call.text = append(call.text, ',')
		text = text[1:]
	}
}

func callOutputType(suffix byte) byte {
	switch suffix {
	case '$':
		return 3
	case '!':
		return 4
	case '#':
		return 8
	default:
		return 2
	}
}

func (s *consoleIO) appendCallString(dst []byte, value string) ([]byte, error) {
	dst = append(dst, '"')
	start := len(dst)
	for _, r := range value {
		if r < 32 || r == 127 {
			return nil, localize.Errorf("control character in CALL string")
		}
		b, ok := s.codec.Glyph(r)
		if !ok {
			return nil, localize.Errorf("CALL character %U is not representable in %s", r, s.codec.Locale())
		}
		if b < 32 {
			dst = append(dst, 1, b+0x40)
		} else {
			dst = append(dst, b)
		}
	}
	if len(dst)-start > 255 {
		return nil, localize.Errorf("CALL string exceeds 255 bytes")
	}
	return append(dst, '"'), nil
}

func appendCallNumber(dst []byte, arg string) ([]byte, error) {
	if !callNumber.MatchString(arg) {
		return nil, localize.Errorf("CALL expects a literal or a typed output variable, got %q", arg)
	}
	if arg[0] == '+' || arg[0] == '-' {
		sign := byte(0xf1)
		if arg[0] == '-' {
			sign = 0xf2
		}
		dst = append(dst, sign)
		arg = arg[1:]
	}
	v, err := basicnum.ParseVAL([]byte(arg))
	if err != nil {
		return nil, err
	}
	if arg[0] == '&' {
		switch asciiUpper(arg[1]) {
		case 'H':
			return append(dst, 0x0c, v.Data[0], v.Data[1]), nil
		case 'O':
			return append(dst, 0x0b, v.Data[0], v.Data[1]), nil
		default:
			return append(dst, strings.ToUpper(arg)...), nil
		}
	}
	if v.Type == 2 {
		n := uint16(v.Data[0]) | uint16(v.Data[1])<<8
		if n <= 9 {
			return append(dst, byte(0x11+n)), nil
		}
		if n <= 255 {
			return append(dst, 0x0f, byte(n)), nil
		}
		return append(dst, 0x1c, v.Data[0], v.Data[1]), nil
	}
	token := byte(0x1d)
	if v.Type == 8 {
		token = 0x1f
	}
	return append(append(dst, token), v.Data[:v.Type]...), nil
}

func asciiUpper(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - 32
	}
	return c
}
