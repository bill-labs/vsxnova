package main

import (
	"errors"
	"io/fs"
	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/vsxnova/internal/localize"
)

const dosDirectoryAttribute diskfs.FileAttributes = 0x10

type dosLoopSelection struct {
	mask, required diskfs.FileAttributes
}

func (s dosLoopSelection) match(info diskfs.Info, includeDirectories bool) bool {
	if s.mask == 0 {
		return info.Type&diskfs.TypeRegular != 0 || includeDirectories && info.IsDir()
	}
	attributes := info.Attributes
	if info.IsDir() {
		attributes |= dosDirectoryAttribute
	}
	return attributes&s.mask == s.required
}

func parseDOSLoopSelection(option string) (dosLoopSelection, bool) {
	text := strings.TrimPrefix(strings.ToUpper(option[2:]), ":")
	var selection dosLoopSelection
	negative := false
	for _, letter := range text {
		if letter == '-' && !negative {
			negative = true
			continue
		}
		var attribute diskfs.FileAttributes
		switch letter {
		case 'A':
			attribute = diskfs.AttributeArchive
		case 'D':
			attribute = dosDirectoryAttribute
		case 'H':
			attribute = diskfs.AttributeHidden
		case 'R':
			attribute = diskfs.AttributeReadOnly
		case 'S':
			attribute = diskfs.AttributeSystem
		default:
			return selection, false
		}
		if selection.mask&attribute != 0 {
			return selection, false
		}
		selection.mask |= attribute
		if !negative {
			selection.required |= attribute
		}
		negative = false
	}
	return selection, selection.mask != 0 && !negative
}

func (d dosFileView) appendLoopFiles(items []string, spec string, selection dosLoopSelection, includeDirectories bool) ([]string, error) {
	entries, err := d.selectFiles(spec, includeDirectories || selection.mask != 0, false)
	if errors.Is(err, fs.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return nil, err
	}
	prefix := spec[:strings.LastIndexAny(spec, `:/\`)+1]
	for _, entry := range entries {
		if selection.match(entry.info, includeDirectories) {
			items = append(items, prefix+path.Base(entry.location.name))
		}
	}
	return items, nil
}

func (d dosFileView) parseDoItems(set string) ([]string, error) {
	option, tail := cutBatchWord(set)
	literals := strings.EqualFold(option, "/L")
	var selection dosLoopSelection
	switch {
	case literals:
		set = tail
	case strings.EqualFold(option, "/A") || strings.HasPrefix(strings.ToUpper(option), "/A:"):
		var ok bool
		selection, ok = parseDOSLoopSelection(option)
		if !ok {
			return nil, errDOSDoSyntax
		}
		set = tail
	case strings.HasPrefix(set, "@"):
		word, rest, err := nextDOSWord(set[1:])
		if err != nil {
			return nil, err
		}
		if word == "" || strings.TrimSpace(rest) != "" {
			return nil, errDOSDoSyntax
		}
		spec := strings.ReplaceAll(word, `"`, "")
		location, exists, err := d.loopListFile(spec)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, localize.Errorf("%s: %w", spec, fs.ErrNotExist)
		}
		return d.readLoopList(location)
	}
	words, err := splitDOSList(set, ",")
	if err != nil {
		return nil, err
	}
	if len(words) == 0 {
		return nil, errDOSDoSyntax
	}
	if literals {
		return words, nil
	}
	var items []string
	for _, word := range words {
		spec := strings.ReplaceAll(word, `"`, "")
		items, err = d.appendLoopFiles(items, spec, selection, true)
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (d dosFileView) forListItems(word, spec string) ([]string, bool, error) {
	if !strings.HasPrefix(word, "@") || spec == "@" {
		return nil, false, nil
	}
	// An existing file named @LIST.TXT takes precedence over the list LIST.TXT.
	_, exists, err := d.loopListFile(spec)
	if err != nil || exists {
		return nil, false, err
	}
	location, exists, err := d.loopListFile(spec[1:])
	if err != nil || !exists {
		return nil, false, err
	}
	items, err := d.readLoopList(location)
	return items, true, err
}

func (d dosFileView) readLoopList(location dosLocation) ([]string, error) {
	var items []string
	err := d.scanTextFile(location, func(_ int, value string) error {
		items = append(items, value)
		return nil
	})
	return items, err
}

func (d dosFileView) loopListFile(spec string) (dosLocation, bool, error) {
	drive, name, err := d.resolve(spec)
	location := dosLocation{drive, name}
	if err != nil || d.excludes(location) {
		return location, false, nil
	}
	info, err := d.files.Stat(d.ctx, drive, name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, diskfs.ErrInvalidPath) || errors.Is(err, dosfs.ErrNotDirectory) {
		return location, false, nil
	}
	if err != nil {
		return location, false, localize.Errorf("%s: %w", location, err)
	}
	return location, info.Type&diskfs.TypeRegular != 0, nil
}
