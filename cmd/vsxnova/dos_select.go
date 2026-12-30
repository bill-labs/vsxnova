package main

import (
	"errors"
	"fmt"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const selectPageSize = 18

type dosSelectRequest struct {
	command, destination string
	patterns             []string
	yes                  bool
}

func parseDOSSelect(line string) (dosSelectRequest, error) {
	var request dosSelectRequest
	start, end, quoted := -1, -1, false
	for i, r := range line {
		if r == '"' {
			quoted = !quoted
		}
		if quoted {
			continue
		}
		switch r {
		case '(':
			if start >= 0 {
				return request, localize.New("SELECT takes one file selection in parentheses")
			}
			start = i
		case ')':
			if start < 0 || end >= 0 {
				return request, localize.New("Unexpected closing parenthesis in SELECT")
			}
			end = i
		}
	}
	if start < 0 || end < 0 {
		return request, errors.New(dosFileHelp["SELECT"])
	}

	before, _, err := splitDOSCommand(line[:start])
	if err != nil {
		return request, err
	}
	if len(before) == 0 {
		return request, errors.New(dosFileHelp["SELECT"])
	}
	request.command = strings.ToUpper(before[0])
	if request.command == "ERASE" {
		request.command = "DEL"
	}
	switch request.command {
	case "COPY", "MOVE", "DEL":
	default:
		return request, localize.New("SELECT supports COPY, MOVE and DEL")
	}

	request.patterns, _, err = splitDOSCommand(line[start+1 : end])
	if err != nil {
		return request, err
	}
	if len(request.patterns) == 0 {
		return request, localize.New("Specify a file, directory or mask in parentheses")
	}
	for _, pattern := range request.patterns {
		if pattern == "" {
			return request, localize.New("Empty path in SELECT")
		}
	}
	after, _, err := splitDOSCommand(line[end+1:])
	if err != nil {
		return request, err
	}
	prefix, prefixFlags, err := dosFileOptions(before[1:], "Y")
	if err != nil {
		return request, err
	}
	operands, flags, err := dosFileOptions(after, "Y")
	if err != nil {
		return request, err
	}
	if len(prefix) != 0 {
		return request, localize.New("Put the destination after the file selection")
	}
	request.yes = prefixFlags["Y"] || flags["Y"]
	switch request.command {
	case "DEL":
		if len(operands) != 0 {
			return request, localize.New("SELECT DEL takes no destination")
		}
	default:
		switch {
		case len(operands) == 1:
			request.destination = operands[0]
		case len(operands) == 0 && request.command == "COPY":
			request.destination = "."
		default:
			return request, localize.New("Specify one destination after the file selection")
		}
	}
	return request, nil
}

type dosSelect struct {
	view     dosFileView
	shell    *dosShell
	request  dosSelectRequest
	entries  []dosEntry
	marked   []bool
	cursor   int
	selected int
	width    int
}

func (d *dosShell) selectCommand(tail string) msx.TrapDisposition {
	request, err := parseDOSSelect(tail)
	if err != nil {
		return d.commandError(err)
	}
	view := d.fileView().snapshotDirectories()
	return awaitDOSFileIO(d, func() ([]dosEntry, error) {
		view.rememberMedia()
		return view.fileSources(request.patterns, true)
	}, func(entries []dosEntry, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		selection := &dosSelect{
			shell: d, view: view, request: request, entries: entries, marked: make([]bool, len(entries)), width: d.Columns(),
		}
		return selection.redraw()
	})
}

func (s *dosSelect) first() int { return s.cursor / selectPageSize * selectPageSize }

func (s *dosSelect) heading() string {
	return s.shell.format("SELECT %s %d/%d  %d marked", s.request.command, s.cursor+1, len(s.entries), s.selected)
}

func (s *dosSelect) row(index int) string {
	cursor, mark := ' ', ' '
	if index == s.cursor {
		cursor = '>'
	}
	if s.marked[index] {
		mark = 'x'
	}
	location := []rune(s.entries[index].location.String())
	limit := s.width - 7 // Leave the DOS name visible when eliding a long path.
	if len(location) > limit {
		location = append([]rune{location[0], ':', '~'}, location[len(location)-limit+3:]...)
	}
	return fmt.Sprintf("%c [%c] %s", cursor, mark, string(location))
}

func (s *dosSelect) line(screen []byte, row int, text string) []byte {
	runes := []rune(text)
	if len(runes) > s.width-1 {
		runes = runes[:s.width-1]
	}
	// The MSX BIOS console supports VT52 direct cursor addressing.
	screen = append(screen, 27, 'Y', byte(0x20+row), 0x20)
	encoded, _ := s.shell.codec.EncodeUTF8(string(runes))
	screen = append(screen, encoded...)
	return append(screen, strings.Repeat(" ", s.width-1-len(runes))...)
}

func (s *dosSelect) redraw() msx.TrapDisposition {
	screen := s.line([]byte{12}, 0, s.heading())
	screen = s.line(screen, 1, "Up/Down Move  Left/Right Page")
	screen = s.line(screen, 2, "Space Mark  Enter Run  Esc Exit")
	first := s.first()
	for i := first; i < min(first+selectPageSize, len(s.entries)); i++ {
		screen = s.line(screen, i-first+3, s.row(i))
	}
	return s.display(screen)
}

func (s *dosSelect) update(previous int) msx.TrapDisposition {
	first := s.first()
	if previous/selectPageSize != first/selectPageSize {
		return s.redraw()
	}
	screen := s.line(nil, 0, s.heading())
	if previous != s.cursor {
		screen = s.line(screen, previous-first+3, s.row(previous))
	}
	screen = s.line(screen, s.cursor-first+3, s.row(s.cursor))
	return s.display(screen)
}

func (s *dosSelect) display(screen []byte) msx.TrapDisposition {
	// Park the native cursor underneath the list.
	screen = append(screen, 27, 'Y', 0x20+selectPageSize+3, 0x20)
	return s.shell.Output(screen, s.readKey)
}

func (s *dosSelect) readKey() msx.TrapDisposition {
	return s.shell.ReadKey(func(key byte) msx.TrapDisposition {
		previous := s.cursor
		switch key {
		case 0x1e: // Up
			s.cursor = max(0, previous-1)
		case 0x1f: // Down
			s.cursor = min(len(s.entries)-1, previous+1)
		case 0x1d: // Left
			if s.first() > 0 {
				s.cursor = previous - selectPageSize
			}
		case 0x1c: // Right
			if s.first()+selectPageSize < len(s.entries) {
				s.cursor = min(len(s.entries)-1, previous+selectPageSize)
			}
		case ' ':
			s.marked[previous] = !s.marked[previous]
			if s.marked[previous] {
				s.selected++
			} else {
				s.selected--
			}
			return s.update(previous)
		case 13:
			return s.shell.Output([]byte{12}, s.execute)
		case 3, 0x1b:
			return s.shell.Output([]byte{12}, func() msx.TrapDisposition {
				return s.shell.builtinOutput(s.shell.text("Selection cancelled\r\n"), false, func() msx.TrapDisposition {
					return s.shell.handleKeyboardBreak(key, nil, func() msx.TrapDisposition { return s.shell.completeCommand(dosFailure) })
				})
			})
		default:
			return s.readKey()
		}
		if s.cursor == previous {
			return s.readKey()
		}
		return s.update(previous)
	})
}

func (s *dosSelect) execute() msx.TrapDisposition {
	d := s.shell
	return awaitDOSFileIO(d, s.selectedArguments, func(args []string, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		if s.request.command == "DEL" {
			return d.deleteFiles(d.fileView(), args)
		}
		args = append(args, s.request.destination)
		return d.transferFiles(d.fileView(), args, s.request.command == "MOVE")
	})
}

func (s *dosSelect) selectedArguments() ([]string, error) {
	var args []string
	if s.request.yes {
		args = append(args, "/Y")
	}
	for i, entry := range s.entries {
		if !s.marked[i] && (s.selected != 0 || i != s.cursor) {
			continue
		}
		if err := s.view.checkMedia(entry.location.drive); err != nil {
			return nil, err
		}
		info, exists, err := s.view.fileInfo(entry.location)
		if err != nil {
			return nil, localize.Errorf("%s: %w", entry.location, err)
		}
		if !exists || !sameFileVersion(entry.info, info) {
			return nil, localize.Errorf("%s changed during selection", entry.location)
		}
		args = append(args, entry.location.String())
	}
	return args, nil
}
