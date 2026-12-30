package main

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const dosPrintHelp = "PRINT format [argument ...]\r\nUse {}, {0}, {:>8}, {:04}, {:#x} or {:.2}. Double braces print literal braces.\r\nUse \\n for a newline, \\t for a tab and \\\\ for a backslash."

var errDOSPrintLimit = localize.New("PRINT output is too long")

type dosPrintArgument struct {
	text   string
	quoted bool
}

type dosPrintSpec struct {
	fill      rune
	align     rune
	width     int
	precision int
	kind      string
	sign      bool
	alternate bool
	zero      bool
}

func (d *dosShell) printCommand(tail string) msx.TrapDisposition {
	format, rest, err := nextDOSWord(tail)
	if err != nil {
		return d.commandError(err)
	}
	if format == "" {
		return d.commandError(errors.New(dosPrintHelp))
	}
	var args []dosPrintArgument
	for {
		var word string
		word, rest, err = nextDOSWord(rest)
		if err != nil {
			return d.commandError(err)
		}
		if word == "" {
			break
		}
		args = append(args, dosPrintArgument{strings.ReplaceAll(word, "\"", ""), strings.ContainsRune(word, '"')})
	}
	output, err := formatDOSPrint(strings.ReplaceAll(format, "\"", ""), args)
	if err != nil {
		return d.commandError(err)
	}
	data, err := d.codec.EncodeUTF8(output)
	if err != nil {
		return d.commandError(err)
	}
	if len(data) > maxBatchSize {
		return d.commandError(errDOSPrintLimit)
	}
	return d.writeOutput(data, func() msx.TrapDisposition { return d.completeCommand(dosSuccess) })
}

func formatDOSPrint(format string, args []dosPrintArgument) (string, error) {
	var output strings.Builder
	var numbers dosEvalParser
	next := 0
	for format != "" {
		at := strings.IndexAny(format, "{}\\")
		if at < 0 {
			output.WriteString(format)
			break
		}
		output.WriteString(format[:at])
		format = format[at:]
		switch {
		case strings.HasPrefix(format, "{{"), strings.HasPrefix(format, "}}"):
			output.WriteByte(format[0])
			format = format[2:]
		case format[0] == '\\':
			format = writeDOSPrintEscape(&output, format)
		case format[0] == '{':
			field, rest, ok := strings.Cut(format[1:], "}")
			if !ok || strings.ContainsRune(field, '{') {
				return "", localize.New("Unclosed PRINT field")
			}
			format = rest
			position, specText, _ := strings.Cut(field, ":")
			index := next
			if position == "" {
				next++
			} else {
				var err error
				index, err = dosPrintCount(position)
				if err != nil {
					return "", localize.Errorf("Invalid PRINT argument index %q", position)
				}
			}
			if index >= len(args) {
				return "", localize.Errorf("Missing PRINT argument %d", index)
			}
			spec, err := parseDOSPrintSpec(specText)
			if err != nil {
				return "", err
			}
			value, err := spec.render(&numbers, args[index])
			if err != nil {
				return "", localize.Errorf("PRINT argument %d: %w", index, err)
			}
			output.WriteString(value)
		default:
			return "", localize.New("Unmatched } in PRINT format")
		}
		if output.Len() > maxBatchSize {
			return "", errDOSPrintLimit
		}
	}
	if output.Len() > maxBatchSize {
		return "", errDOSPrintLimit
	}
	return output.String(), nil
}

func writeDOSPrintEscape(output *strings.Builder, format string) string {
	if len(format) > 1 {
		switch format[1] {
		case 'n':
			if output.Len() == 0 || output.String()[output.Len()-1] != '\r' {
				output.WriteByte('\r')
			}
			output.WriteByte('\n')
			return format[2:]
		case 'r':
			output.WriteByte('\r')
			return format[2:]
		case 't':
			output.WriteByte('\t')
			return format[2:]
		case '\\':
			output.WriteByte('\\')
			return format[2:]
		}
	}
	output.WriteByte('\\')
	return format[1:]
}

func parseDOSPrintSpec(text string) (dosPrintSpec, error) {
	spec := dosPrintSpec{fill: ' ', precision: -1}
	if text != "" {
		first, size := utf8.DecodeRuneInString(text)
		second, secondSize := utf8.DecodeRuneInString(text[size:])
		if strings.ContainsRune("<^>", second) {
			spec.fill, spec.align, text = first, second, text[size+secondSize:]
		} else if strings.ContainsRune("<^>", first) {
			spec.align, text = first, text[size:]
		}
	}
	text, spec.sign = strings.CutPrefix(text, "+")
	text, spec.alternate = strings.CutPrefix(text, "#")
	text, spec.zero = strings.CutPrefix(text, "0")
	var err error
	spec.width, text, err = cutDOSPrintCount(text)
	if err != nil {
		return spec, err
	}
	if strings.HasPrefix(text, ".") {
		spec.precision, text, err = cutDOSPrintCount(text[1:])
		if err != nil || spec.precision < 0 {
			return spec, localize.New("Invalid PRINT precision")
		}
	}
	switch text {
	case "", "b", "o", "x", "X", "e", "E":
		spec.kind = text
	default:
		return spec, localize.Errorf("Unsupported PRINT format %q", text)
	}
	if spec.alternate && (spec.kind == "" || !strings.Contains("boxX", spec.kind)) {
		return spec, localize.New("PRINT # requires b, o, x or X")
	}
	return spec, nil
}

func cutDOSPrintCount(text string) (count int, rest string, err error) {
	i := 0
	for i < len(text) && dosDecimalDigit(text[i]) {
		i++
	}
	if i == 0 {
		return -1, text, nil
	}
	count, err = dosPrintCount(text[:i])
	return count, text[i:], err
}

func dosPrintCount(text string) (int, error) {
	for i := range len(text) {
		if !dosDecimalDigit(text[i]) {
			return 0, localize.New("Invalid PRINT field size or index")
		}
	}
	number, err := strconv.Atoi(text)
	if err != nil || number > maxBatchSize {
		return 0, localize.New("Invalid PRINT field size or index")
	}
	return number, nil
}

func (s dosPrintSpec) render(numbers *dosEvalParser, arg dosPrintArgument) (string, error) {
	if s.kind != "" || s.sign || s.zero || !arg.quoted && (s.precision >= 0 || s.width >= 0) {
		// Explicit numeric formats accept numeric text, including quoted arguments.
		integer, err := parseDOSPrintInteger(arg.text)
		if err == nil {
			switch s.kind {
			case "e", "E":
				number, err := numbers.real(integer)
				if err != nil {
					return "", err
				}
				return s.renderReal(numbers, number)
			default:
				return s.renderInteger(integer)
			}
		}
		switch s.kind {
		case "b", "o", "x", "X":
			if errors.Is(err, errDOSEvalRange) {
				return "", err
			}
			return "", localize.New("Expected an integer")
		}
		real, err := numbers.parseNumber(strings.TrimSpace(arg.text), dosEvalFormat)
		if err == nil {
			return s.renderReal(numbers, real)
		}
		if s.kind != "" {
			if errors.Is(err, errDOSEvalRange) {
				return "", err
			}
			return "", localize.New("Expected a number")
		}
	}
	text := arg.text
	if s.precision >= 0 {
		count := 0
		for i := range text {
			if count == s.precision {
				text = text[:i]
				break
			}
			count++
		}
	}
	return s.pad("", text, false)
}

func (s dosPrintSpec) pad(prefix, text string, numeric bool) (string, error) {
	padding := max(0, s.width-utf8.RuneCountInString(prefix)-utf8.RuneCountInString(text))
	if numeric && s.zero {
		s.fill = '0'
	}
	if len(prefix)+len(text)+padding*utf8.RuneLen(s.fill) > maxBatchSize {
		return "", errDOSPrintLimit
	}
	if padding == 0 {
		return prefix + text, nil
	}
	fill := string(s.fill)
	if numeric && s.zero {
		return prefix + strings.Repeat(fill, padding) + text, nil
	}
	switch {
	case s.align == '^':
		left := padding / 2
		return strings.Repeat(fill, left) + prefix + text + strings.Repeat(fill, padding-left), nil
	case s.align == '>' || s.align == 0 && numeric:
		return strings.Repeat(fill, padding) + prefix + text, nil
	default:
		return prefix + text + strings.Repeat(fill, padding), nil
	}
}
