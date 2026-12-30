package main

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
)

type dosConcatSpec struct {
	path  string
	ascii bool
}

type dosConcat struct {
	asciiSources []bool
	skipped      []dosLocation

	paged bool
}

func parseDOSConcat(tail string) ([]dosConcatSpec, map[string]bool, error) {
	flags := make(map[string]bool)
	parts := splitDOSFileSpecs(tail)
	var specs []dosConcatSpec
	defaultASCII := true
	for i, part := range parts {
		words, err := splitDOSOptionWords(part, "SHPABV")
		if err != nil {
			return nil, nil, err
		}
		start := len(specs)
		nextASCII := defaultASCII
		for _, word := range words {
			if len(word) != 2 || word[0] != '/' {
				specs = append(specs, dosConcatSpec{word, nextASCII})
				nextASCII = defaultASCII
				continue
			}
			switch option := strings.ToUpper(word[1:]); option {
			case "H", "S", "P", "V":
				flags[option] = true
			case "A", "B":
				ascii := option == "A"
				if len(specs) > start {
					specs[len(specs)-1].ascii = ascii
				} else {
					nextASCII = ascii
					if i == 0 {
						defaultASCII = ascii
					}
				}
			default:
				return nil, nil, localize.Errorf("Unknown option %s", word)
			}
		}
		expected := 1
		if i == len(parts)-1 {
			expected = 2
		}
		if len(specs)-start != expected {
			return nil, nil, errors.New(dosFileHelp["CONCAT"])
		}
	}
	return specs, flags, nil
}

func (d *dosShell) concatCommand(tail string) msx.TrapDisposition {
	specs, flags, err := parseDOSConcat(tail)
	if err != nil {
		return d.commandError(err)
	}
	for _, spec := range specs {
		if _, device := dos2.DeviceName(spec.path); device {
			return d.commandError(localize.Errorf("%s: specify a disk file", spec.path))
		}
	}
	target := specs[len(specs)-1]
	if !dosFileSpecHasLeaf(target.path) || strings.ContainsAny(target.path, "*?") {
		return d.commandError(localize.New("Specify a destination filename"))
	}
	view := d.fileView().snapshotDirectories()
	return d.planFileTransfer(func() (*dosTransfer, error) {
		drive, name, err := view.resolve(target.path)
		if err != nil {
			return nil, err
		}
		item := dosTransferItem{target: dosLocation{drive, name}}
		concat := &dosConcat{paged: flags["P"]}
		excluded := diskfs.AttributeHidden | diskfs.AttributeSystem
		if flags["H"] {
			excluded &^= diskfs.AttributeHidden
		}
		if flags["S"] {
			excluded &^= diskfs.AttributeSystem
		}
		for _, spec := range specs[:len(specs)-1] {
			entries, err := view.selectFiles(spec.path, true, false)
			if err != nil {
				return nil, err
			}
			before := len(item.sources)
			for _, entry := range entries {
				if entry.info.Type&diskfs.TypeRegular == 0 || entry.info.Attributes&excluded != 0 {
					continue
				}
				item.sources = append(item.sources, entry.location)
				concat.asciiSources = append(concat.asciiSources, spec.ascii)
			}
			if len(item.sources) == before {
				return nil, localize.Errorf("%s: %w", spec.path, fs.ErrNotExist)
			}
		}
		return &dosTransfer{shell: d, items: []dosTransferItem{item}, yes: true, ascii: target.ascii, concat: concat, verify: flags["V"]}, nil
	})
}

func (j *dosTransfer) excludeConcatDestination() (err error) {
	d, item := j.shell, &j.active
	target, err := d.files.Open(d.ctx, item.target.drive, item.target.name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, target.Close()) }()
	kept := 0
	for i, location := range item.sources {
		source, err := d.files.Open(d.ctx, location.drive, location.name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
		if err != nil {
			return localize.Errorf("%s: %w", location, err)
		}
		same, err := dosfs.SameObject(d.ctx, source, target)
		if err = errors.Join(err, source.Close()); err != nil {
			return localize.Errorf("%s: %w", location, err)
		}
		if same {
			j.concat.skipped = append(j.concat.skipped, location)
			continue
		}
		item.sources[kept], j.concat.asciiSources[kept] = location, j.concat.asciiSources[i]
		kept++
	}
	if kept == 0 {
		return dosfs.ErrCopyToSelf
	}
	item.sources, j.concat.asciiSources = item.sources[:kept], j.concat.asciiSources[:kept]
	return nil
}

func (j *dosTransfer) reportConcat() msx.TrapDisposition {
	j.shell.transfer = nil
	var output strings.Builder
	for _, location := range j.active.sources {
		fmt.Fprintf(&output, "%s\r\n", location)
	}
	for _, location := range j.concat.skipped {
		fmt.Fprint(&output, j.shell.format("%s -- Cannot concatenate destination file\r\n", location))
	}
	fmt.Fprint(&output, j.shell.format("Combined files into %s\r\n", j.active.target))
	return j.shell.builtinOutput(output.String(), j.concat.paged, func() msx.TrapDisposition {
		return j.shell.completeCommand(dosSuccess)
	})
}
