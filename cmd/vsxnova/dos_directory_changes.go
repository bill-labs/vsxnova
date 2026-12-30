package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
)

type dosDirectoryChange struct {
	sources       []string
	target        string
	move          bool
	hidden, paged bool
}

func parseDOSDirectoryChange(command, tail string) (dosDirectoryChange, error) {
	change := dosDirectoryChange{move: command == "MVDIR"}
	parts := splitDOSFileSpecs(tail)
	usage := errors.New(dosFileHelp[command])
	for i, part := range parts {
		words, err := splitDOSOptionWords(part, "HP")
		if err != nil {
			return change, err
		}
		paths, flags, err := dosFileOptions(words, "HP")
		if err != nil {
			return change, err
		}
		last := i == len(parts)-1
		if len(paths) == 0 || len(paths) > 2 || !last && len(paths) != 1 {
			return change, usage
		}
		change.sources = append(change.sources, paths[0])
		change.hidden = change.hidden || flags["H"]
		change.paged = change.paged || flags["P"]
		if len(paths) == 2 {
			change.target = paths[1]
		}
	}
	if change.move {
		if strings.ContainsAny(change.target, "*?") {
			return change, usage
		}
	} else if change.target == "" || strings.ContainsAny(change.target, ":/\\") || strings.HasPrefix(change.target, ".") {
		return change, usage
	}
	return change, nil
}

func (d *dosShell) changeDirectories(command, tail string) msx.TrapDisposition {
	change, err := parseDOSDirectoryChange(command, tail)
	if err != nil {
		return d.commandError(err)
	}
	var output strings.Builder
	finish := func() msx.TrapDisposition {
		if output.Len() != 0 {
			return d.pagedCommandFailure(output.String(), change.paged)
		}
		return d.completeCommand(dosSuccess)
	}
	var entries []dosEntry
	var view dosFileView
	var next func() msx.TrapDisposition
	next = func() msx.TrapDisposition {
		if len(entries) == 0 {
			if len(change.sources) == 0 {
				return finish()
			}
			spec := change.sources[0]
			change.sources = change.sources[1:]
			view = d.fileView().snapshotDirectories()
			return awaitDOSFileIO(d, func() ([]dosEntry, error) {
				view.rememberMedia()
				return view.directoryChangeSources(spec, change.hidden)
			}, func(matched []dosEntry, err error) msx.TrapDisposition {
				if err != nil {
					fmt.Fprintf(&output, "%s -- %s\r\n", spec, d.errorText(err))
					return finish()
				}
				entries = matched
				return next()
			})
		}
		return d.PollBreak(true, func(key byte) msx.TrapDisposition {
			if key != 0 {
				return d.consoleMessage(d.format("%s cancelled\r\n", command), func() msx.TrapDisposition { return d.stopOutput(key) })
			}
			entry := entries[0]
			entries = entries[1:]
			source := entry.location
			current := d.fileView().snapshotDirectories()
			current.revisions = view.revisions
			return awaitDOSFileIO(d, func() (bool, error) {
				if err := current.checkMedia(source.drive); err != nil {
					return false, err
				}
				target, err := current.directoryChangeTarget(change, source)
				if err != nil {
					return false, err
				}
				return current.renameDirectory(entry, target)
			}, func(renamed bool, err error) msx.TrapDisposition {
				if renamed {
					for drive := range current.files.Drives() {
						path, ok := current.directories.Directory(drive)
						if ok && current.files.SameRoot(drive, source.drive) && dosPathWithin(source.name, path) {
							err = errors.Join(d.SetResolvedDirectory(drive, "/"), err)
						}
					}
				}
				if err != nil {
					fmt.Fprintf(&output, "%s -- %s\r\n", source, d.errorText(err))
				}
				return next()
			})
		})
	}
	return next()
}

func (d dosFileView) directoryChangeSources(spec string, hidden bool) ([]dosEntry, error) {
	if dos2.DotLeaf([]byte(spec)) {
		return nil, localize.New("Invalid operation on . or ..")
	}
	entries, err := d.selectFiles(spec, true, !dosFileSpecHasLeaf(spec))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	excluded := dosHiddenAttributes(hidden)
	entries = slices.DeleteFunc(entries, func(entry dosEntry) bool {
		return !entry.info.IsDir() || entry.location.name == "/" || entry.info.Attributes&excluded != 0
	})
	if len(entries) == 0 {
		return nil, localize.New("Directory not found")
	}
	return entries, nil
}

func (d dosFileView) directoryChangeTarget(change dosDirectoryChange, source dosLocation) (dosLocation, error) {
	leaf := path.Base(source.name)
	if !change.move {
		return dosLocation{source.drive, path.Join(path.Dir(source.name), dosRenameName(leaf, change.target))}, nil
	}
	target := change.target
	if len(target) < 2 || target[1] != ':' {
		target = fmt.Sprintf("%c:%s", 'A'+source.drive, target)
	}
	drive, parent, err := d.resolve(target)
	if err != nil {
		return dosLocation{}, err
	}
	if drive != source.drive {
		return dosLocation{}, diskfs.ErrCrossDevice
	}
	info, err := d.files.Stat(d.ctx, drive, parent)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
		return dosLocation{}, localize.New("Destination directory not found")
	}
	return dosLocation{drive, path.Join(parent, leaf)}, err
}

func (d dosFileView) renameDirectory(entry dosEntry, target dosLocation) (bool, error) {
	source := entry.location
	if strings.EqualFold(source.name, target.name) {
		return false, localize.New("Duplicate filename")
	}
	if dosPathWithin(source.name, target.name) {
		return false, localize.New("Invalid directory move")
	}
	if err := d.files.CheckFileVersion(d.ctx, source.drive, source.name, entry.info); err != nil {
		return false, err
	}
	err := d.files.Rename(d.ctx, source.drive, source.name, target.name)
	if errors.Is(err, fs.ErrExist) {
		return false, localize.New("Duplicate filename")
	}
	if err != nil {
		return false, err
	}
	return true, d.transferDescription(source, target, true)
}
