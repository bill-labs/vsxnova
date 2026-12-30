package vsx

import (
	"bytes"
	"slices"
	"strings"
	"unicode/utf8"

	msx "go.one-one.info/vsxnova/core"
)

// CommandInput supplies the shell-owned history and completion for one prompt.
// Complete receives UTF-8 text and a byte offset at a rune boundary and
// delivers the result to its continuation on the machine lane.
type CommandInput struct {
	Prompt       []byte
	History      []string
	Complete     func(string, int, func(Completion) msx.TrapDisposition) msx.TrapDisposition
	EscapeClears bool
}

type Completion struct {
	Line        string
	Cursor      int
	Suggestions []string
}

type commandInput struct {
	*consoleIO
	options CommandInput
	done    func([]byte) msx.TrapDisposition
	line    []byte
	cursor  int
	history int
	draft   []byte

	limit     int
	overwrite bool
	abort     func() msx.TrapDisposition
}

func (d *consoleIO) ReadCommand(options CommandInput, done func([]byte) msx.TrapDisposition) msx.TrapDisposition {
	input := d.newCommandInput(options, done)
	return d.Output(options.Prompt, input.read)
}

func (d *consoleIO) newCommandInput(options CommandInput, done func([]byte) msx.TrapDisposition) *commandInput {
	return &commandInput{consoleIO: d, options: options, done: done, line: []byte{},
		history: len(options.History), limit: DOSCommandTailLimit}
}

func (e *commandInput) read() msx.TrapDisposition {
	return e.bios(0, 0x009f, func() msx.TrapDisposition { // CHGET
		return e.accept(e.machine.CPU.A)
	})
}

func (e *commandInput) accept(value byte) msx.TrapDisposition {
	switch value {
	case 13:
		return e.finish(e.line, "\r\n")
	case 3:
		if e.abort != nil {
			return e.abort()
		}
		return e.finish(nil, "^C\r\n")
	case 0x1b:
		if e.options.EscapeClears {
			return e.replace(0, len(e.line), nil, 0)
		}
		return e.finish(nil, "^C\r\n")
	case 0x7f:
		if e.abort != nil {
			if e.cursor < len(e.line) {
				return e.replace(e.cursor, e.nextGlyph(), nil, e.cursor)
			}
			break
		}
		fallthrough
	case 8:
		if e.cursor > 0 {
			start := previousGlyph(e.line[:e.cursor])
			return e.replace(start, e.cursor, nil, start)
		}
	case 9:
		return e.complete()
	case 0x1c: // right
		if e.cursor < len(e.line) {
			return e.setCursor(e.nextGlyph())
		}
	case 0x1d: // left
		if e.cursor > 0 {
			return e.setCursor(previousGlyph(e.line[:e.cursor]))
		}
	case 0x0b, 0x12, 0x15, 0x18:
		if e.abort != nil {
			switch value {
			case 0x0b: // HOME
				return e.setCursor(0)
			case 0x12: // INS
				e.overwrite = !e.overwrite
			default: // Ctrl-U, Ctrl-X
				return e.replace(0, len(e.line), nil, 0)
			}
		}
	case 0x1e: // up
		return e.recall(-1)
	case 0x1f: // down
		return e.recall(1)
	case 1: // GRAPH introduces a single printable cell.
		return e.bios(0, 0x009f, func() msx.TrapDisposition {
			glyph := e.machine.CPU.A
			if glyph >= 0x40 && glyph <= 0x5f {
				return e.typeGlyph([]byte{1, glyph})
			}
			return e.read()
		})
	default:
		if value >= 0x20 {
			return e.typeGlyph([]byte{value})
		}
	}
	return e.read()
}

func (e *commandInput) nextGlyph() int {
	if e.line[e.cursor] == 1 && e.cursor+1 < len(e.line) {
		return e.cursor + 2
	}
	return e.cursor + 1
}

func (e *commandInput) typeGlyph(glyph []byte) msx.TrapDisposition {
	end := e.cursor
	if e.overwrite && e.cursor < len(e.line) {
		end = e.nextGlyph()
	}
	if len(e.line)+len(glyph)-(end-e.cursor) > e.limit {
		return e.read()
	}
	return e.replace(e.cursor, end, glyph, e.cursor+len(glyph))
}

func (e *commandInput) finish(line []byte, ending string) msx.TrapDisposition {
	return e.move(glyphCount(e.line[e.cursor:]), func() msx.TrapDisposition {
		return e.Output([]byte(ending), func() msx.TrapDisposition { return e.done(line) })
	})
}

func (e *commandInput) recall(direction int) msx.TrapDisposition {
	last := len(e.options.History)
	if e.history == last && direction < 0 {
		e.draft = bytes.Clone(e.line)
	}
	for i := e.history + direction; i >= 0 && i <= last; i += direction {
		line := e.draft
		if i != last {
			encoded, ok := e.encodeLine(e.options.History[i])
			if !ok {
				continue
			}
			line = encoded
		}
		e.history = i
		return e.replace(0, len(e.line), line, len(line))
	}
	return e.read()
}

func (e *commandInput) complete() msx.TrapDisposition {
	if e.options.Complete == nil {
		return e.read()
	}
	text, err := e.codec.DecodeBIOS(e.line)
	if err != nil {
		return e.read()
	}
	prefix, err := e.codec.DecodeBIOS(e.line[:e.cursor])
	if err != nil {
		return e.read()
	}
	return e.options.Complete(text, len(prefix), func(result Completion) msx.TrapDisposition {
		return e.applyCompletion(text, result)
	})
}

func (e *commandInput) applyCompletion(text string, result Completion) msx.TrapDisposition {
	if len(result.Suggestions) != 0 {
		return e.suggest(result.Suggestions)
	}
	if result.Line == text || result.Cursor < 0 || result.Cursor > len(result.Line) ||
		result.Cursor < len(result.Line) && !utf8.RuneStart(result.Line[result.Cursor]) {
		return e.read()
	}
	line, ok := e.encodeLine(result.Line)
	if !ok {
		return e.read()
	}
	left, err := e.codec.EncodeUTF8(result.Line[:result.Cursor])
	if err != nil {
		return e.read()
	}
	return e.replace(0, len(e.line), line, len(left))
}

func (e *commandInput) encodeLine(text string) ([]byte, bool) {
	line, err := e.codec.EncodeUTF8(text)
	if err != nil || len(line) > e.limit || bytes.ContainsAny(line, "\r\n\t") {
		return nil, false
	}
	// The same history can be read under a different firmware code page.
	decoded, err := e.codec.DecodeBIOS(line)
	return line, err == nil && decoded == text
}

func (e *commandInput) suggest(names []string) msx.TrapDisposition {
	var text strings.Builder
	text.WriteString("\r\n")
	width, col := e.Columns(), 0
	for _, name := range names {
		cells := utf8.RuneCountInString(name)
		if col != 0 && col+cells+2 >= width {
			text.WriteString("\r\n")
			col = 0
		}
		if col != 0 {
			text.WriteString("  ")
			col += 2
		}
		text.WriteString(name)
		col += cells
	}
	text.WriteString("\r\n")
	output, err := e.codec.EncodeUTF8(text.String())
	if err != nil {
		return e.read()
	}
	output = append(output, e.options.Prompt...)
	output = append(output, e.line...)
	return e.move(glyphCount(e.line[e.cursor:]), func() msx.TrapDisposition {
		return e.Output(output, func() msx.TrapDisposition {
			return e.move(-glyphCount(e.line[e.cursor:]), e.read)
		})
	})
}

func (e *commandInput) replace(start, end int, replacement []byte, cursor int) msx.TrapDisposition {
	offset := glyphCount(e.line[:start]) - glyphCount(e.line[:e.cursor])
	oldWidth := glyphCount(e.line[start:])
	e.line = slices.Replace(e.line, start, end, replacement...)
	e.cursor = cursor
	tail := e.line[start:]
	erase := max(0, oldWidth-glyphCount(tail))
	output := append(bytes.Clone(tail), bytes.Repeat([]byte{' '}, erase)...)
	return e.move(offset, func() msx.TrapDisposition {
		return e.Output(output, func() msx.TrapDisposition {
			return e.move(-glyphCount(e.line[e.cursor:])-erase, e.read)
		})
	})
}

func (e *commandInput) setCursor(next int) msx.TrapDisposition {
	delta := glyphCount(e.line[:next]) - glyphCount(e.line[:e.cursor])
	e.cursor = next
	return e.move(delta, e.read)
}

func (e *commandInput) move(delta int, next func() msx.TrapDisposition) msx.TrapDisposition {
	if delta == 0 {
		return next()
	}
	width := e.Columns()
	row, col := int(e.machine.Read(0xf3dc))-1, int(e.machine.Read(0xf3dd))-1 // CSRY, CSRX
	offset := max(0, row*width+col+delta)
	// CHPUT restores the character under the displayed cursor before moving
	// it. C-BIOS POSIT only changes the coordinates.
	return e.Output([]byte{27, 'Y', byte(offset/width + 0x20), byte(offset%width + 0x20)}, next)
}

func glyphCount(line []byte) int { return len(line) - bytes.Count(line, []byte{1}) }

func previousGlyph(line []byte) int {
	end := len(line) - 1
	if end > 0 && line[end-1] == 1 {
		end--
	}
	return end
}
