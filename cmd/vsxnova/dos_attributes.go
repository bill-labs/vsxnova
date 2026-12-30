package main

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

type dosAttributeRequest struct {
	mask, value, excluded diskfs.FileAttributes
	specs                 []string
	paged                 bool
}

func parseDOSAttrib(command, tail string) (dosAttributeRequest, error) {
	request := dosAttributeRequest{excluded: diskfs.AttributeHidden | diskfs.AttributeSystem}
	directory := command == "ATDIR"
	var options []string
	for {
		word, rest := cutBatchWord(tail)
		if len(word) != 2 || !strings.ContainsRune("+/-", rune(word[0])) {
			break
		}
		tail = rest
		if word[0] == '/' {
			options = append(options, word)
			continue
		}
		var attribute diskfs.FileAttributes
		switch strings.ToUpper(word[1:]) {
		case "R":
			attribute = diskfs.AttributeReadOnly
		case "H":
			attribute = diskfs.AttributeHidden
		case "S":
			attribute = diskfs.AttributeSystem
		case "A":
			attribute = diskfs.AttributeArchive
		default:
			return request, localize.Errorf("Unknown attribute %s", word)
		}
		if directory && attribute != diskfs.AttributeHidden {
			return request, localize.Errorf("ATDIR cannot change %s", word)
		}
		request.mask |= attribute
		if word[0] == '+' {
			request.value |= attribute
		} else {
			request.value &^= attribute
		}
	}
	if request.mask == 0 {
		return request, errors.New(dosFileHelp[command])
	}
	for _, part := range splitDOSFileSpecs(tail) {
		var words []string
		var err error
		allowed := "HSP"
		if directory {
			allowed = "HP"
			words, err = splitDOSOptionWords(part, allowed)
		} else {
			words, _, err = splitDOSCommand(part)
		}
		if err != nil {
			return request, err
		}
		words, flags, err := dosFileOptions(append(options, words...), allowed)
		if err != nil {
			return request, err
		}
		if len(words) != 1 {
			return request, errors.New(dosFileHelp[command])
		}
		options = nil
		request.specs = append(request.specs, words[0])
		if flags["H"] {
			request.excluded &^= diskfs.AttributeHidden
		}
		if flags["S"] {
			request.excluded &^= diskfs.AttributeSystem
		}
		request.paged = request.paged || flags["P"]
	}
	return request, nil
}

func (d *dosShell) attributeFiles(command, tail string) msx.TrapDisposition {
	directory := command == "ATDIR"
	request, err := parseDOSAttrib(command, tail)
	if err != nil {
		return d.commandError(err)
	}
	view := d.fileView().snapshotDirectories()
	return awaitDOSFileIO(d, func() ([]dosEntry, error) {
		view.rememberMedia()
		return attributeTargets(view, request, directory)
	}, func(files []dosEntry, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		var output strings.Builder
		var changeNext func() msx.TrapDisposition
		changeNext = func() msx.TrapDisposition {
			if len(files) == 0 {
				status := byte(dosSuccess)
				if output.Len() != 0 {
					status = dosFailure
				}
				return d.builtinOutput(output.String(), request.paged, func() msx.TrapDisposition {
					return d.completeCommand(status)
				})
			}
			return d.PollBreak(true, func(key byte) msx.TrapDisposition {
				if key != 0 {
					return d.consoleMessage(d.format("%s cancelled\r\n", command), func() msx.TrapDisposition { return d.stopOutput(key) })
				}
				entry := files[0]
				files = files[1:]
				return d.awaitFileChange(func() error { return view.setFileAttributes(entry, request) }, func(err error) msx.TrapDisposition {
					if err != nil {
						fmt.Fprintf(&output, "%s: %s\r\n", entry.location, d.errorText(err))
					}
					return changeNext()
				})
			})
		}
		return changeNext()

	})
}

func attributeTargets(view dosFileView, request dosAttributeRequest, directory bool) ([]dosEntry, error) {
	seen := make(map[dosLocation]bool)
	var files []dosEntry
	for _, spec := range request.specs {
		entries, err := view.selectFiles(spec, true, !directory)
		if err != nil {
			return nil, err
		}
		matched := false
		for _, entry := range entries {
			eligible := entry.info.Type&diskfs.TypeRegular != 0
			if directory {
				eligible = entry.info.IsDir() && entry.location.name != "/"
			}
			if !eligible || entry.info.Attributes&request.excluded != 0 {
				continue
			}
			matched = true
			key := entry.location.folded()
			if !seen[key] {
				files = append(files, entry)
				seen[key] = true
			}
		}
		if !matched {
			return nil, localize.Errorf("%s: %w", spec, fs.ErrNotExist)
		}
	}

	return files, nil
}

func (d dosFileView) setFileAttributes(entry dosEntry, request dosAttributeRequest) error {
	location := entry.location
	if err := d.checkMedia(location.drive); err != nil {
		return err
	}
	info, err := d.files.Stat(d.ctx, location.drive, location.name)
	if err != nil {
		return err
	}
	if !sameFileVersion(info, entry.info) {
		return localize.New("file changed before its attributes were updated")
	}
	value := info.Attributes&^request.mask | request.value
	return d.files.SetAttr(d.ctx, location.drive, location.name, diskfs.AttrUpdate{Attributes: &value})
}
