package main

import (
	"bytes"
	"errors"
	"io"
	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
)

type dosFindOptions struct {
	needle                                string
	text, recursive, bare, sensitive, all bool
	hidden, page                          bool
}

func parseDOSFindOptions(tail string) (dosFindOptions, []string, error) {
	var opts dosFindOptions
	var specs []string
	for {
		word, rest, err := nextDOSWord(tail)
		if err != nil {
			return opts, nil, err
		}
		if word == "" {
			break
		}
		tail = rest
		arg := strings.ReplaceAll(word, `"`, "")
		option := strings.ToUpper(arg)
		switch option {
		case "/A":
			opts.hidden = true
		case "/B":
			opts.bare = true
		case "/C":
			opts.sensitive = true
		case "/P":
			opts.page = true
		case "/S":
			opts.recursive = true
		case "/V":
			opts.all = true
		default:
			if !strings.HasPrefix(option, "/T") {
				if arg == "" || len(arg) == 2 && arg[0] == '/' {
					return opts, nil, errors.New(dosFileHelp["FFIND"])
				}
				specs = append(specs, arg)
				continue
			}
			if opts.text {
				return opts, nil, localize.New("Specify one search string")
			}
			opts.text, opts.needle = true, arg[2:]
			if strings.EqualFold(word, "/T") {
				phrase, rest, err := nextDOSWord(tail)
				if err != nil {
					return opts, nil, err
				}
				opts.needle, tail = strings.ReplaceAll(phrase, `"`, ""), rest
			}
			if opts.needle == "" {
				return opts, nil, localize.New("Missing search text")
			}
		}
	}
	if !opts.sensitive {
		opts.needle = strings.ToUpper(opts.needle)
	}
	if len(specs) == 0 {
		specs = []string{"*.*"}
	}
	return opts, specs, nil
}

func (d *dosShell) findFiles(tail string) msx.TrapDisposition {
	if option := strings.TrimSpace(tail); option == "" || option == "/?" {
		return d.commandResult(d.text(dosFileHelp["FFIND"])+"\r\n", dosSuccess)
	}
	opts, specs, err := parseDOSFindOptions(tail)
	if err != nil {
		return d.commandError(err)
	}
	search := dosFileSearch{view: d.fileView().snapshotDirectories(), opts: opts, specs: specs, seen: make(map[dosLocation]bool)}
	d.listing = search.close
	return d.outputDOSListing(search.next, opts.page, func() msx.TrapDisposition {
		if search.files == 0 {
			return d.completeCommand(2)
		}
		return d.completeCommand(dosSuccess)
	})
}

type dosFileSearch struct {
	view         dosFileView
	opts         dosFindOptions
	specs        []string
	walk         dosDirectoryWalk
	mask         string
	entries      []dosEntry
	seen         map[dosLocation]bool
	drive        int
	revision     uint64
	current      dosLocation
	file         diskfs.Handle
	scan         dosSearchLines
	matched      bool
	files, lines int
	summary      bool
}

func (s *dosFileSearch) close() error {
	if s.file == nil {
		return nil
	}
	file := s.file
	s.file = nil
	if err := file.Close(); err != nil {
		return localize.Errorf("%s: %w", s.current, err)
	}
	return nil
}

func (s *dosFileSearch) next() (string, error) {
	if s.file != nil || len(s.entries) != 0 || s.walk.hasNext() {
		if s.view.files.VolumeRevision(s.drive) != s.revision {
			return "", diskfs.ErrMediaChanged
		}
	}
	readBlock := false
	for range 128 {
		switch {
		case s.file != nil:
			if s.scan.needsBlock() {
				if readBlock {
					return "", errOutputPending
				}
				readBlock = true
			}
			line, err := s.scan.next(s.file)
			switch {
			case errors.Is(err, io.EOF):
				if err := s.close(); err != nil {
					return "", err
				}
				return "", errOutputPending
			case errors.Is(err, errOutputPending):
				return "", err
			case err != nil:
				return "", localize.Errorf("%s: %w", s.current, err)
			default:
				text := decodeDOSFindLine(s.view.codec, line)
				match := text
				if !s.opts.sensitive {
					match = strings.ToUpper(text)
				}
				if strings.Contains(match, s.opts.needle) {
					return s.match(text)
				}
			}
		case len(s.entries) != 0:
			entry := s.entries[0]
			s.entries = s.entries[1:]
			key := entry.location.folded()
			if s.seen[key] || entry.info.Type&diskfs.TypeRegular == 0 ||
				!dosFileMatch(s.mask, path.Base(entry.location.name)) {
				continue
			}
			s.seen[key] = true
			if !s.opts.text {
				s.files++
				return entry.location.String() + "\r\n", nil
			}
			file, err := s.view.files.Open(s.view.ctx, entry.location.drive, entry.location.name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
			if err != nil {
				return "", localize.Errorf("%s: %w", entry.location, err)
			}
			s.file, s.current = file, entry.location
			s.matched, s.scan = false, dosSearchLines{}
			return "", errOutputPending
		case s.walk.hasNext():
			_, entries, err := s.walk.next()
			if err != nil {
				return "", err
			}
			s.entries = entries
			if !s.opts.recursive {
				s.walk.pending = nil
			}
			return "", errOutputPending
		case len(s.specs) != 0:
			root, mask, err := s.view.recursiveSearch(s.specs[0])
			if err != nil {
				return "", err
			}
			s.specs = s.specs[1:]
			s.mask = mask
			s.walk = walkDOSDirectories(s.view, root, dosHiddenAttributes(s.opts.hidden))
			s.drive = root.location.drive
			s.revision = s.view.files.VolumeRevision(s.drive)
			return "", errOutputPending
		case !s.summary && !s.opts.bare:
			s.summary = true
			if !s.opts.text {
				return "\r\n" + dosFileCount(s.view.language(), s.files, "%d file found\r\n", "%d files found\r\n"), nil
			}
			language := s.view.language()
			lines, files := localize.Text(language, "lines"), localize.Text(language, "files")
			if s.lines == 1 {
				lines = localize.Text(language, "line")
			}
			if s.files == 1 {
				files = localize.Text(language, "file")
			}
			return localize.Format(language, "\r\n%d %s in %d %s\r\n", s.lines, lines, s.files, files), nil
		default:
			return "", io.EOF
		}
	}
	return "", errOutputPending
}

func (s *dosFileSearch) match(text string) (string, error) {
	first := !s.matched
	if first {
		s.files++
		s.matched = true
	}
	s.lines++
	if s.opts.bare || !s.opts.all {
		if err := s.close(); err != nil {
			return "", err
		}
	}
	if s.opts.bare {
		return s.current.String() + "\r\n", nil
	}
	if first {
		return "\r\n---- " + s.current.String() + "\r\n" + text + "\r\n", nil
	}
	return text + "\r\n", nil
}

// DOS text can use CRLF, LF or CR between records. Cut at the first
// Ctrl+Z and yield between blocks, including while scanning a long line.
type dosSearchLines struct {
	block        [4096]byte
	line, unread []byte
	offset       int64
	eof, skipLF  bool
}

func (r *dosSearchLines) needsBlock() bool { return len(r.unread) == 0 && !r.eof }

func (r *dosSearchLines) next(input io.ReaderAt) ([]byte, error) {
	if r.needsBlock() {
		n, err := input.ReadAt(r.block[:], r.offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if n == 0 && err == nil {
			return nil, io.ErrNoProgress
		}
		r.unread, r.eof = r.block[:n], errors.Is(err, io.EOF)
		r.offset += int64(n)
	}
	if r.skipLF && len(r.unread) != 0 && r.unread[0] == '\n' {
		r.unread = r.unread[1:]
	}
	r.skipLF = false
	if at := bytes.IndexAny(r.unread, "\r\n\x1a"); at >= 0 {
		r.line = append(r.line, r.unread[:at]...)
		delimiter := r.unread[at]
		r.unread = r.unread[at+1:]
		if delimiter != 0x1a {
			r.skipLF = delimiter == '\r'
			return r.takeLine(), nil
		}
		r.unread, r.eof = nil, true
	}
	r.line = append(r.line, r.unread...)
	r.unread = nil
	if !r.eof {
		return nil, errOutputPending
	}
	if len(r.line) == 0 {
		return nil, io.EOF
	}
	return r.takeLine(), nil
}

func (r *dosSearchLines) takeLine() []byte {
	line := r.line
	r.line = line[:0]
	return line
}

// Displayable MSX glyphs keep their codepage. Binary controls and unmapped
// bytes are treated as replacement characters in a text search.
func decodeDOSFindLine(codec *msxtext.Codec, line []byte) string {
	var text strings.Builder
	for i := 0; i < len(line); i++ {
		b := line[i]
		if b == '\t' {
			text.WriteByte(b)
			continue
		}
		if b == 1 && i+1 < len(line) && line[i+1] >= 0x40 && line[i+1] <= 0x5f {
			i++
			b = line[i] - 0x40
		} else if b < 0x20 {
			text.WriteRune('�')
			continue
		}
		if value, ok := codec.Rune(b); ok {
			text.WriteRune(value)
		} else {
			text.WriteRune('�')
		}
	}
	return text.String()
}
