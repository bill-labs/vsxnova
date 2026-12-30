package main

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/vsxnova/vsx"
)

const morePrompt = "-- More --"

var errOutputStopped = localize.New("console output stopped")
var errOutputInterrupted = localize.Errorf("Ctrl+C: %w", errOutputStopped)
var errOutputPending = localize.New("more input to scan")

type consoleOutputRefiller interface {
	refillOutput(func() msx.TrapDisposition) msx.TrapDisposition
}

// consoleOutputReader exposes one completed block at a time. The pager asks
// for another block through the continuation after polling the keyboard.
type consoleOutputReader struct {
	next  func() ([]byte, error)
	await func(func(), func() msx.TrapDisposition) msx.TrapDisposition
	data  []byte
	err   error
}

func (r *consoleOutputReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.data) == 0 && r.err == nil && r.await == nil {
		data, err := r.next()
		if errors.Is(err, errOutputPending) {
			return 0, err
		}
		r.data, r.err = data, err
	}
	if len(r.data) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		return 0, errOutputPending
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func (r *consoleOutputReader) readNext(done func([]byte, error) msx.TrapDisposition) msx.TrapDisposition {
	var data []byte
	var err error
	return r.await(func() {
		data, err = r.next()
	}, func() msx.TrapDisposition {
		return done(data, err)
	})
}

func (r *consoleOutputReader) refillOutput(resume func() msx.TrapDisposition) msx.TrapDisposition {
	if r.await == nil {
		return resume()
	}
	return r.readNext(func(data []byte, err error) msx.TrapDisposition {
		r.data = data
		if !errors.Is(err, errOutputPending) {
			r.err = err
		}
		return resume()
	})
}

type consolePager struct {
	console       vsx.OutputConsole
	input         *bufio.Reader
	prompt        []byte
	promptColumns int
	refiller      consoleOutputRefiller
	done          func(error) msx.TrapDisposition
	row, col      int
}

func pageConsoleOutput(console vsx.OutputConsole, codec *msxtext.Codec, input io.Reader, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	prompt := localize.Text(string(codec.Locale()), morePrompt)
	encoded := encodeConsoleMessage(codec, prompt)
	p := consolePager{console: console, input: bufio.NewReader(input), done: done, prompt: encoded, promptColumns: utf8.RuneCountInString(prompt)}
	p.refiller, _ = input.(consoleOutputRefiller)
	// Keep the submitted line and the pager prompt visible on the first page.
	return p.print(max(1, console.Rows()-2))
}

func (p *consolePager) print(rows int) msx.TrapDisposition {
	columns := p.console.Columns()
	output := make([]byte, 0, 1024)
	for len(output) < cap(output) {
		peek, err := p.input.Peek(1)
		if err != nil {
			return p.inputResult(output, rows, err)
		}
		if peek[0] == 0x1a { // DOS text EOF
			return p.inputResult(output, rows, io.EOF)
		}
		ch := peek[0]
		if p.col >= columns && (ch >= ' ' || ch == 1 || ch == '\t') {
			// CHPUT wraps before printing the next cell.
			p.row, p.col = p.row+1, 0
		}
		if p.row >= rows {
			return p.console.Output(output, p.more)
		}
		if ch == 1 {
			// Keep the GRAPH prefix in the buffer while waiting for its glyph.
			if _, err := p.input.Peek(2); err != nil {
				return p.inputResult(output, rows, err)
			}
		}
		_, _ = p.input.ReadByte()
		switch ch {
		case '\r':
			p.col = 0
		case '\n':
			if p.col != 0 {
				output = append(output, '\r')
			}
			p.row, p.col = p.row+1, 0
		case '\t':
			p.col = min(columns, p.col+8-p.col%8)
		case '\b':
			p.col = max(0, p.col-1)
		case 0x1d: // Cursor left may cross a wrapped row.
			if p.col == 0 && p.row > 0 {
				p.row, p.col = p.row-1, columns-1
			} else {
				p.col = max(0, p.col-1)
			}
		case '\f':
			p.row, p.col = 0, 0
		case 1: // The GRAPH prefix and its glyph occupy one cell.
			output = append(output, ch)
			ch, _ = p.input.ReadByte()
			p.col++
		default:
			if ch >= ' ' {
				p.col++
			}
		}
		output = append(output, ch)
	}
	return p.console.Output(output, func() msx.TrapDisposition { return p.print(rows) })
}

func (p *consolePager) inputResult(output []byte, rows int, err error) msx.TrapDisposition {
	if errors.Is(err, errOutputPending) {
		if console, ok := p.console.(vsx.DOSConsole); ok {
			return p.console.Output(output, func() msx.TrapDisposition {
				return console.PollBreak(true, func(key byte) msx.TrapDisposition {
					if key != 0 {
						return p.done(pagerStop(key))
					}
					if p.refiller != nil {
						return p.refiller.refillOutput(func() msx.TrapDisposition { return p.print(rows) })
					}
					return p.print(rows)
				})
			})
		}
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return p.console.Output(output, func() msx.TrapDisposition { return p.done(err) })
}

func (p *consolePager) more() msx.TrapDisposition {
	return p.console.Output(p.prompt, p.readMoreKey)
}

func (p *consolePager) readMoreKey() msx.TrapDisposition {
	return p.console.ReadKey(func(key byte) msx.TrapDisposition {
		rows := 1
		switch key {
		case ' ':
			rows = p.console.Rows() - 1
		case '\r':
		case 3, 0x1b, 'q', 'Q':
			rows = 0
		default:
			return p.readMoreKey()
		}
		erase := "\r" + strings.Repeat(" ", p.promptColumns) + "\r"
		return p.console.Output([]byte(erase), func() msx.TrapDisposition {
			if rows == 0 {
				return p.done(pagerStop(key))
			}
			p.row, p.col = 0, 0
			return p.print(rows)
		})
	})
}

func pagerStop(key byte) error {
	if key == 3 {
		return errOutputInterrupted
	}
	return errOutputStopped
}

func (d *dosShell) stopPagedOutput(err error) msx.TrapDisposition {
	if errors.Is(err, errOutputInterrupted) {
		return d.stopOutput(3)
	}
	return d.stopOutput(0)
}
