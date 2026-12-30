package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
	sn "go.one-one.info/sn-go"
)

type dosLocation struct {
	drive int
	name  string
}

func (p dosLocation) String() string {
	if p.drive == dosDeviceDrive {
		return p.name
	}
	return fmt.Sprintf("%c:%s", 'A'+p.drive, strings.ReplaceAll(p.name, "/", "\\"))
}

func (p dosLocation) folded() dosLocation {
	return dosLocation{p.drive, strings.ToUpper(p.name)}
}

type dosEntry struct {
	location dosLocation
	info     diskfs.Info
}

type dosFileView struct {
	ctx         context.Context
	files       *dosfs.Files
	directories interface{ Directory(int) (string, bool) }
	drive       byte
	dos2        bool
	excluded    map[dosLocation]bool
	codec       *msxtext.Codec
	ranges      dosFileRanges
	revisions   []uint64
}

type dosDirectorySnapshot map[int]string

func (s dosDirectorySnapshot) Directory(drive int) (string, bool) {
	path, ok := s[drive]
	return path, ok
}

func (v dosFileView) snapshotDirectories() dosFileView {
	dirs := make(dosDirectorySnapshot, v.files.Drives())
	for drive := range v.files.Drives() {
		if path, ok := v.directories.Directory(drive); ok {
			dirs[drive] = path
		}
	}
	v.directories = dirs
	return v
}

func (d *dosShell) fileView() dosFileView {
	return dosFileView{ctx: d.ctx, files: d.files, directories: d.DOSConsole, drive: d.DefaultDrive(),
		dos2: d.DOS2(), excluded: d.fileExclusions(), codec: d.codec}
}

// Capture revisions on the storage queue before resolving a multi-step
// operation. A prompt or a keyboard poll can admit a media change between steps.
func (v *dosFileView) rememberMedia() {
	v.revisions = make([]uint64, v.files.Drives())
	for drive := range v.revisions {
		v.revisions[drive] = v.files.VolumeRevision(drive)
	}
}

func (v dosFileView) checkMedia(drive int) error {
	if v.revisions != nil && v.revisions[drive] != v.files.VolumeRevision(drive) {
		return diskfs.ErrMediaChanged
	}
	return nil
}

func awaitDOSFileIO[T any](d *dosShell, work func() (T, error), done func(T, error) msx.TrapDisposition) msx.TrapDisposition {
	var value T
	var err error
	excluded, depth := d.excluded, d.exceptDepth
	return d.AwaitHostIO(func() { value, err = work() }, func() msx.TrapDisposition {
		previous := d.exceptDepth
		d.exceptDepth = depth
		defer func() { d.exceptDepth = previous }()
		return d.withExclusions(excluded, func() msx.TrapDisposition { return done(value, err) })
	})
}

func (d *dosShell) awaitFileChange(work func() error, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	var err error
	return d.AwaitHostIO(func() { err = work() }, func() msx.TrapDisposition { return done(err) })
}

func (v dosFileView) language() string {
	if v.codec == nil {
		return "en"
	}
	return string(v.codec.Locale())
}

func (d dosFileView) excludes(location dosLocation) bool {
	if len(d.excluded) == 0 {
		return false
	}
	location = location.folded()
	for {
		if d.excluded[location] {
			return true
		}
		parent := path.Dir(location.name)
		if parent == location.name {
			return false
		}
		location.name = parent
	}
}

func splitDOSFileSpecs(line string) []string {
	var parts []string
	quoted, start := false, 0
	for i, c := range line {
		if c == '"' {
			quoted = !quoted
		} else if c == '+' && !quoted {
			parts = append(parts, line[start:i])
			start = i + 1
		}
	}
	return append(parts, line[start:])
}

func dosFileSpecHasLeaf(spec string) bool {
	return spec != "" && !(len(spec) == 2 && spec[1] == ':') &&
		!strings.HasSuffix(spec, `\`) && !strings.HasSuffix(spec, "/")
}

func (d dosFileView) selectFiles(spec string, showHidden, listDirectory bool) ([]dosEntry, error) {
	drive, name, err := d.resolve(spec)
	if err != nil {
		return nil, err
	}
	parent, mask := path.Dir(name), path.Base(name)
	if d.excludes(dosLocation{drive, name}) {
		return nil, nil
	}
	if !strings.ContainsAny(mask, "*?") {
		info, err := d.files.Stat(d.ctx, drive, name)
		if err != nil {
			return nil, localize.Errorf("%s: %w", dosLocation{drive, name}, err)
		}
		if !info.IsDir() || !listDirectory {
			if !d.ranges.matches(info) {
				return nil, nil
			}
			return []dosEntry{{dosLocation{drive, name}, info}}, nil
		}
		parent, mask = name, "*.*"
	}
	entries, err := d.readDirectory(dosLocation{drive, parent}, dosHiddenAttributes(showHidden))
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(entry dosEntry) bool {
		return !d.matches(entry, mask)
	}), nil
}

func (d dosFileView) matches(entry dosEntry, mask string) bool {
	return dosFileMatch(mask, path.Base(entry.location.name)) && d.ranges.matches(entry.info)
}

func dosHiddenAttributes(showHidden bool) diskfs.FileAttributes {
	if showHidden {
		return 0
	}
	return diskfs.AttributeHidden | diskfs.AttributeSystem
}

func (d dosFileView) readDirectory(directory dosLocation, excludeAttributes diskfs.FileAttributes) ([]dosEntry, error) {
	if d.excludes(directory) {
		return nil, nil
	}
	entries, err := d.files.ReadDir(d.ctx, directory.drive, directory.name)
	if err != nil {
		return nil, localize.Errorf("%s: %w", directory, err)
	}
	result := make([]dosEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Info.Attributes&excludeAttributes != 0 {
			continue
		}
		location := dosLocation{directory.drive, path.Join(directory.name, entry.Name)}
		if !d.excludes(location) {
			result = append(result, dosEntry{location, entry.Info})
		}
	}
	slices.SortFunc(result, func(a, b dosEntry) int {
		return strings.Compare(strings.ToUpper(a.location.name), strings.ToUpper(b.location.name))
	})
	return result, nil
}

func dosFileMatch(mask, name string) bool {
	match := func(mask, name string) bool {
		// A DOS opening bracket is literal, not a Unix glob character class.
		ok, _ := path.Match(strings.ReplaceAll(strings.ToUpper(mask), "[", `\[`), strings.ToUpper(name))
		return ok
	}
	if before, after, dotted := strings.Cut(mask, "."); dotted {
		base, ext, _ := strings.Cut(name, ".")
		return match(before, base) && match(after, ext)
	}
	return match(mask, name)
}

func (d dosFileView) fileSources(specs []string, listDirectory bool) ([]dosEntry, error) {
	var result []dosEntry
	seen := map[dosLocation]bool{}
	for _, spec := range specs {
		entries, err := d.selectFiles(spec, false, listDirectory)
		if err != nil {
			return nil, err
		}
		count := 0
		for _, entry := range entries {
			if entry.info.Type&diskfs.TypeRegular == 0 {
				continue
			}
			count++
			key := entry.location.folded()
			if !seen[key] {
				seen[key] = true
				result = append(result, entry)
			}
		}
		if count == 0 {
			return nil, localize.Errorf("%s: no matching files", spec)
		}
	}
	return result, nil
}

func (d *dosShell) fileInfo(p dosLocation) (diskfs.Info, bool, error) {
	return (dosFileView{ctx: d.ctx, files: d.files}).fileInfo(p)
}

func (d dosFileView) fileInfo(p dosLocation) (diskfs.Info, bool, error) {
	info, err := d.files.Stat(d.ctx, p.drive, p.name)
	if errors.Is(err, fs.ErrNotExist) {
		return diskfs.Info{}, false, nil
	}
	return info, err == nil, err
}

func (d dosFileView) scanTextFile(location dosLocation, visit func(int, string) error) (err error) {
	file, err := d.files.Open(d.ctx, location.drive, location.name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	if err != nil {
		return localize.Errorf("%s: %w", location, err)
	}
	defer func() {
		if err = errors.Join(err, file.Close()); err != nil {
			err = localize.Errorf("%s: %w", location, err)
		}
	}()

	scanner := bufio.NewScanner(io.NewSectionReader(file, 0, sn.MaxInt64))
	scanner.Split(scanDOSTextLine)
	scanner.Buffer(nil, maxBatchSize+2)
	line := 1
	for scanner.Scan() {
		value, err := d.codec.DecodeBIOS(scanner.Bytes())
		if err == nil {
			err = visit(line, value)
		}
		if err != nil {
			return localize.Errorf("line %d: %w", line, err)
		}
		line++
	}
	return scanner.Err()
}

func scanDOSTextLine(data []byte, atEOF bool) (int, []byte, error) {
	end := bytes.IndexAny(data, "\r\n\x1a")
	if end < 0 {
		if atEOF && len(data) != 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	}
	if data[end] == '\x1a' {
		if end == 0 {
			return 0, nil, bufio.ErrFinalToken
		}
		return end, data[:end], bufio.ErrFinalToken
	}
	next := end + 1
	if data[end] == '\r' {
		if next == len(data) && !atEOF {
			return 0, nil, nil
		}
		if next < len(data) && data[next] == '\n' {
			next++
		}
	}
	return next, data[:end], nil
}
