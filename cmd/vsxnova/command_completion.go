package main

import (
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/vsx"
)

func completeCommand(line string, cursor int, candidates func(string, bool) []string) vsx.Completion {
	result := vsx.Completion{Line: line, Cursor: cursor}
	start, end, quoted := 0, len(line), false
	for at, r := range line[:cursor] {
		if r == '"' {
			quoted = !quoted
		} else if !quoted && unicode.IsSpace(r) {
			start = at + utf8.RuneLen(r)
		}
	}
	for offset, r := range line[cursor:] {
		if r == '"' {
			quoted = !quoted
		} else if !quoted && unicode.IsSpace(r) {
			end = cursor + offset
			break
		}
	}
	word := line[start:cursor]
	quotedWord := strings.HasPrefix(word, "\"")
	prefix := word
	if quotedWord {
		prefix = strings.TrimSuffix(word[1:], "\"")
	}
	if strings.ContainsAny(prefix, "\"*?") {
		return result
	}
	names := candidates(prefix, strings.TrimSpace(line[:start]) == "")
	if len(names) == 0 {
		return result
	}
	slices.Sort(names)
	names = slices.Compact(names)
	replacement := names[0]
	if len(names) > 1 {
		replacement = commonCommandPrefix(names)
		if utf8.RuneCountInString(replacement) <= utf8.RuneCountInString(prefix) {
			result.Suggestions = names
			return result
		}
	}
	if quotedWord {
		replacement = "\"" + replacement
		if len(names) == 1 && !strings.HasSuffix(replacement, "\\") {
			replacement += "\""
		}
	}
	return vsx.Completion{
		Line:   line[:start] + replacement + line[end:],
		Cursor: start + len(replacement),
	}
}

// Fosh's common-prefix rule works on runes so a partial UTF-8 sequence can
// never appear in the replacement.
func commonCommandPrefix(names []string) string {
	prefix := []rune(names[0])
	for _, name := range names[1:] {
		next := []rune(name)
		i := 0
		for i < min(len(prefix), len(next)) && prefix[i] == next[i] {
			i++
		}
		prefix = prefix[:i]
	}
	return string(prefix)
}

func commandNamesMatching(matches []string, names []string, prefix string) []string {
	for _, name := range names {
		if strings.HasPrefix(strings.ToUpper(name), prefix) {
			matches = append(matches, name)
		}
	}
	return matches
}

func (d *dosShell) complete(line string, cursor int, done func(vsx.Completion) msx.TrapDisposition) msx.TrapDisposition {
	view := d.fileView().snapshotDirectories()
	programPath, err := d.lookupVariable("PATH")
	if err != nil {
		programPath = ""
	}
	names := slices.Concat(consoleCommandNames, dosCommandNames, []string{"VER"})
	if view.dos2 {
		names = append(names, dos2CommandNames...)
	}
	if d.Compatibility() == "CPM22" {
		names = append(names, cpmCommandNames...)
	}
	if d.storage != nil {
		names = append(names, "DRVMAP")
	}
	for name := range d.aliases {
		names = append(names, name)
	}
	var result vsx.Completion
	return d.AwaitHostIO(func() {
		result = completeCommand(line, cursor, func(token string, command bool) []string {
			return view.completionNames(token, command, names, programPath)
		})
	}, func() msx.TrapDisposition {
		return done(result)
	})
}

func (view dosFileView) completionNames(token string, command bool, names []string, programPath string) []string {
	split := strings.LastIndexAny(token, "/\\:") + 1
	dir, prefix := token[:split], strings.ToUpper(token[split:])
	var matches []string
	if command && split == 0 {
		matches = commandNamesMatching(matches, names, prefix)
		for i := range view.files.Drives() {
			drive := string(rune('A'+i)) + ":"
			if view.files.Available(i) && strings.HasPrefix(drive, prefix) {
				matches = append(matches, drive)
			}
		}
	}
	addEntries := func(location dosLocation, namePrefix string, searchPath bool) {
		entries, err := view.files.ReadDir(view.ctx, location.drive, location.name)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.Info.Attributes&(diskfs.AttributeHidden|diskfs.AttributeSystem) != 0 ||
				!strings.HasPrefix(strings.ToUpper(entry.Name), prefix) {
				continue
			}
			if !searchPath && entry.Info.IsDir() {
				matches = append(matches, namePrefix+entry.Name+"\\")
				continue
			}
			ext := strings.ToUpper(path.Ext(entry.Name))
			if entry.Info.Type&diskfs.TypeRegular != 0 && (!command || ext == ".COM" || ext == ".BAT" || ext == ".BTM") {
				matches = append(matches, namePrefix+entry.Name)
			}
		}
	}
	if drive, resolved, err := view.resolve(dir); err == nil {
		addEntries(dosLocation{drive, resolved}, dir, false)
	}
	if command && split == 0 {
		for _, dir := range view.programDirectories(programPath) {
			addEntries(dir, "", true)
		}
	}
	return matches
}

func completeServiceCommand(names []string, line string, cursor int) vsx.Completion {
	return completeCommand(line, cursor, func(word string, command bool) []string {
		if !command {
			return nil
		}
		return commandNamesMatching(nil, names, strings.ToUpper(word))
	})
}
