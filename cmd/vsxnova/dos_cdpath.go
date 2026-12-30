package main

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const dosCDPathVariable = "CDPATH"

func (d *dosShell) cdPathCommand(tail string) msx.TrapDisposition {
	tail = strings.TrimSpace(tail)
	var edit byte
	if len(tail) != 0 && (tail[0] == '+' || tail[0] == '-') {
		edit, tail = tail[0], tail[1:]
	}
	requested, err := splitDOSList(tail, ",;")
	if err != nil {
		return d.commandError(err)
	}
	var paths []string
	if edit != 0 || len(requested) == 0 {
		paths, err = d.cdPathEntries()
		if err != nil {
			return d.commandError(err)
		}
	}
	if len(requested) == 0 {
		if edit != 0 {
			return d.completeCommand(dosSuccess)
		}
		display := ";"
		if len(paths) > 0 {
			display += " " + strings.Join(paths, "; ")
		}
		return d.commandResult(display+"\r\n", dosSuccess)
	}

	for _, word := range requested {
		entry := dosCDPathName(word)
		if entry == "" {
			return d.commandError(localize.New("Specify a directory in CDPATH"))
		}
		matches := func(path string) bool {
			return strings.EqualFold(dosCDPathName(path), entry)
		}
		if edit == 0 {
			if !slices.ContainsFunc(paths, matches) {
				paths = append(paths, word)
			}
			continue
		}
		count := len(paths)
		paths = slices.DeleteFunc(paths, matches)
		if edit == '+' {
			paths = append(paths, word)
		} else if len(paths) == count {
			return d.commandError(localize.Errorf("%s is not in CDPATH", entry))
		}
	}
	value := ""
	if len(paths) > 0 {
		value = "; " + strings.Join(paths, "; ")
	}
	return d.setVariable(dosCDPathVariable, value)
}

func (d *dosShell) cdPathEntries() ([]string, error) {
	value, err := d.lookupVariable(dosCDPathVariable)
	if err != nil {
		return nil, err
	}
	return splitDOSList(value, ",;")
}

func dosCDPathName(word string) string {
	return strings.ReplaceAll(strings.ReplaceAll(word, `"`, ""), "/", `\`)
}

func dosDirectoryMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, dosfs.ErrNotDirectory)
}

func (d *dosShell) navigateCDPath(name string, done func(bool, error) msx.TrapDisposition) msx.TrapDisposition {
	paths, err := d.cdPathEntries()
	if err != nil {
		return done(false, err)
	}
	var next func() msx.TrapDisposition
	next = func() msx.TrapDisposition {
		for len(paths) != 0 {
			base := dosCDPathName(paths[0])
			paths = paths[1:]
			if base == "" {
				continue
			}
			drive := int(d.DefaultDrive())
			if letter, rest, explicit := strings.Cut(base, ":"); explicit {
				var ok bool
				drive, ok = vbdosDrive(strings.ToUpper(letter) + ":")
				if !ok || strings.ContainsRune(rest, ':') {
					continue
				}
				base = rest
			}
			if !d.files.Available(drive) {
				continue
			}
			if base != "" && !strings.HasSuffix(base, `\`) {
				base += `\`
			}
			return d.NavigateDirectory(fmt.Sprintf("%c:%s%s", 'A'+drive, base, name), false, func(err error) msx.TrapDisposition {
				if dosDirectoryMissing(err) {
					return next()
				}
				if err != nil {
					return done(false, err)
				}
				// A CDPATH hit selects its drive, even when the command was CD.
				d.SetDrive(byte(drive))
				return done(true, nil)
			})
		}
		return done(false, nil)
	}
	return next()
}
