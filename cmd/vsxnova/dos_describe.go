package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/vsxnova/vsx"
)

const (
	dosDescriptionName    = "DESCRIPT.ION"
	maxDOSDescriptionFile = 1 << 20
)

type dosDescriptionFile struct {
	lines  []string
	suffix string
	info   *diskfs.Info
}

func (d dosFileView) readDescriptions(dir dosLocation) (dosDescriptionFile, error) {
	name := path.Join(dir.name, dosDescriptionName)
	info, err := d.files.Stat(d.ctx, dir.drive, name)
	if errors.Is(err, fs.ErrNotExist) {
		return dosDescriptionFile{}, nil
	}
	if err != nil {
		return dosDescriptionFile{}, err
	}
	if info.Type&diskfs.TypeRegular == 0 || info.Size > maxDOSDescriptionFile {
		return dosDescriptionFile{}, localize.New("Invalid or oversized DESCRIPT.ION")
	}
	file, err := d.files.Open(d.ctx, dir.drive, name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	if err != nil {
		return dosDescriptionFile{}, err
	}
	data, readErr := io.ReadAll(io.NewSectionReader(file, 0, int64(info.Size)))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return dosDescriptionFile{}, err
	}
	text, suffix, found := strings.Cut(string(data), "\x1a")
	if found {
		suffix = "\x1a" + suffix
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
	return dosDescriptionFile{lines, suffix, &info}, nil
}

func descriptionRecord(codec *msxtext.Codec, line string) (name, description string) {
	word, rest, err := nextDOSWord(line)
	if err != nil || rest == "" {
		return "", ""
	}
	key, err := codec.DecodeBIOS([]byte(unquoteDOSValue(word)))
	if err != nil {
		return "", ""
	}
	return strings.ToUpper(key), strings.TrimLeft(rest, " \t")
}

func (f dosDescriptionFile) values(codec *msxtext.Codec) map[string]string {
	result := make(map[string]string, len(f.lines))
	for _, line := range f.lines {
		name, description := descriptionRecord(codec, line)
		if name != "" {
			result[name] = description
		}
	}
	return result
}

func (p dosLocation) descriptionKey() (dosLocation, string) {
	return dosLocation{p.drive, path.Dir(p.name)}, strings.ToUpper(path.Base(p.name))
}

func (d dosFileView) removeDescription(location dosLocation) error {
	dir, name := location.descriptionKey()
	if name == dosDescriptionName {
		return nil
	}
	return d.updateDescriptions(dir, map[string]string{name: ""})
}

func (d dosFileView) transferDescription(source, target dosLocation, move bool) error {
	sourceDir, oldName := source.descriptionKey()
	targetDir, newName := target.descriptionKey()
	if oldName == dosDescriptionName || newName == dosDescriptionName {
		return nil
	}
	file, err := d.readDescriptions(sourceDir)
	if err != nil {
		return err
	}
	value, exists := file.values(d.codec)[oldName]
	if !exists {
		return nil
	}
	changes := map[string]string{newName: value}
	if move && sourceDir.folded() == targetDir.folded() {
		changes[oldName] = ""
		return d.updateDescriptions(targetDir, changes)
	}
	if err := d.updateDescriptions(targetDir, changes); err != nil {
		return err
	}
	if move {
		return d.removeDescription(source)
	}
	return nil
}

// Apply each directory's changes together and publish only a complete file.
// Unedited records retain their original bytes, including extension data.
func (d dosFileView) updateDescriptions(dir dosLocation, changes map[string]string) error {
	old, err := d.readDescriptions(dir)
	if err != nil {
		return err
	}
	values := old.values(d.codec)
	for name, text := range changes {
		if values[name] == text {
			delete(changes, name)
		}
	}
	if len(changes) == 0 {
		return nil
	}
	var output strings.Builder
	for _, line := range old.lines {
		name, _ := descriptionRecord(d.codec, line)
		if _, changed := changes[name]; !changed {
			output.WriteString(line + "\r\n")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(changes)) {
		value := changes[name]
		if value == "" {
			continue
		}
		encoded, err := d.codec.EncodeUTF8(name)
		if err != nil {
			return err
		}
		if strings.ContainsRune(name, ' ') {
			fmt.Fprintf(&output, `"%s" %s`, encoded, value)
			output.WriteString("\r\n")
		} else {
			fmt.Fprintf(&output, "%s %s\r\n", encoded, value)
		}
	}
	output.WriteString(old.suffix)
	if output.Len() > maxDOSDescriptionFile {
		return localize.New("DESCRIPT.ION is too large")
	}
	target := dosLocation{dir.drive, path.Join(dir.name, dosDescriptionName)}
	if output.Len() == 0 || output.String() == "\x1a" {
		info, exists, err := d.fileInfo(target)
		if err != nil {
			return err
		}
		if !exists || !sameFileVersion(info, *old.info) {
			return localize.New("DESCRIPT.ION changed before removal")
		}
		if info.Attributes&diskfs.AttributeReadOnly != 0 {
			return fs.ErrPermission
		}
		return d.eraseFile(target)
	}
	return d.publishDescription(target, old.info, []byte(output.String()))
}

func (d dosFileView) publishDescription(target dosLocation, previous *diskfs.Info, data []byte) error {
	mode := fs.FileMode(0o666)
	attributes := diskfs.AttributeHidden
	if previous != nil {
		mode = previous.Mode.Perm()
		attributes |= previous.Attributes
	}
	stage, err := d.files.Stage(d.ctx, target.drive, target.name, previous, diskfs.OpenOptions{Mode: mode})
	if err != nil {
		return err
	}
	return stage.WriteFile(d.ctx, data, diskfs.AttrUpdate{Attributes: &attributes})
}

func (d *dosShell) describeCommand(tail string) msx.TrapDisposition {
	name, text, err := nextDOSWord(tail)
	if err != nil || name == "" {
		return d.commandError(errors.New(dosFileHelp["DESCRIBE"]))
	}
	spec := unquoteDOSValue(name)
	view := d.fileView().snapshotDirectories()
	return awaitDOSFileIO(d, func() ([]dosEntry, error) {
		view.rememberMedia()
		return view.selectFiles(spec, true, false)
	}, func(entries []dosEntry, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		if strings.ContainsAny(spec, "*?") {
			entries = slices.DeleteFunc(entries, func(entry dosEntry) bool {
				_, name := entry.location.descriptionKey()
				return name == dosDescriptionName
			})
		}
		if len(entries) == 0 {
			return d.commandError(fs.ErrNotExist)
		}
		apply := func(text string) msx.TrapDisposition {
			return d.awaitFileChange(func() error { return view.describeEntries(entries, text) }, d.finishFileChange)
		}
		if text = strings.TrimSpace(text); text != "" {
			return apply(unquoteDOSValue(text))
		}
		return d.ReadCommand(vsx.CommandInput{Prompt: []byte("Description: "), EscapeClears: true}, func(data []byte) msx.TrapDisposition {
			if data == nil {
				return d.cancelInput()
			}
			description, err := d.codec.DecodeBIOS(data)
			if err != nil {
				return d.commandError(err)
			}
			return apply(description)
		})
	})
}

func (d dosFileView) describeEntries(entries []dosEntry, text string) error {
	encoded, err := d.codec.EncodeUTF8(text)
	if err != nil {
		return err
	}
	if len(encoded) > 511 || strings.ContainsAny(string(encoded), "\x00\x04\x1a\r\n") {
		return localize.New("Invalid file description")
	}
	var directories []dosLocation
	changes := make(map[dosLocation]map[string]string)
	for _, entry := range entries {
		dir, name := entry.location.descriptionKey()
		if name == dosDescriptionName || entry.location.name == "/" {
			return localize.New("Cannot describe this entry")
		}
		if changes[dir] == nil {
			directories = append(directories, dir)
			changes[dir] = make(map[string]string)
		}
		changes[dir][name] = string(encoded)
	}
	for _, dir := range directories {
		if err := d.checkMedia(dir.drive); err != nil {
			return err
		}
		if err := d.updateDescriptions(dir, changes[dir]); err != nil {
			return err
		}
	}
	return nil
}

// A display failure in the optional sidecar must not prevent a directory
// listing from showing the files themselves.
func (d dosFileView) displayDescription(location dosLocation, cache map[dosLocation]map[string]string) string {
	if d.codec == nil {
		return ""
	}
	dir, name := location.descriptionKey()
	values, ok := cache[dir]
	if !ok {
		file, err := d.readDescriptions(dir)
		if err == nil {
			values = file.values(d.codec)
		}
		cache[dir] = values
	}
	raw, _, _ := strings.Cut(values[name], "\x04")
	value, _ := d.codec.DecodeBIOS([]byte(raw))
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, value)
}
