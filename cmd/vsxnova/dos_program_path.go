package main

import (
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

func (view dosFileView) programDirectories(value string) []dosLocation {
	if strings.Count(value, "\"") == 2 {
		value = unquoteDOSValue(value)
	}
	var directories []dosLocation
	seen := make(map[dosLocation]bool)
	if drive, directory, err := view.resolve(""); err == nil {
		seen[(dosLocation{drive, directory}).folded()] = true
	}
	for _, entry := range strings.Split(value, ";") {
		entry = unquoteDOSValue(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		drive, directory, err := view.resolve(entry)
		if err != nil {
			continue // A configured DOS drive may currently be absent.
		}
		loc := dosLocation{drive, directory}
		key := loc.folded()
		if seen[key] {
			continue
		}
		info, err := view.files.Stat(view.ctx, drive, directory)
		if err != nil || !info.IsDir() {
			continue
		}
		seen[key] = true
		directories = append(directories, loc)
	}
	return directories
}

type dosProgramFile struct {
	name  string
	entry dosEntry
}

type dosProgramSearch struct {
	view        dosFileView
	path        string
	pathErr     error
	comCapacity int
}

func (d *dosShell) programSearch() dosProgramSearch {
	path, err := d.lookupVariable("PATH")
	return dosProgramSearch{view: d.fileView().snapshotDirectories(), path: path, pathErr: err, comCapacity: d.COMCapacity()}
}

func (d *dosShell) loadProgram(name string, args []string, tail string, nested bool, failed func(error) msx.TrapDisposition) msx.TrapDisposition {
	search := d.programSearch()
	// An EXCEPT command owns this override only during its dispatch.
	excluded := d.excluded
	var program dosProgramFile
	var data []byte
	var err error
	return d.AwaitHostIO(func() {
		program, err = search.lookup(name)
		if err == nil {
			data, err = search.view.readProgramFile(program.entry)
		}
	}, func() msx.TrapDisposition {
		if err != nil {
			return failed(err)
		}
		return d.launchProgram(program, data, args, tail, nested, excluded)
	})
}

func (s dosProgramSearch) lookup(name string) (dosProgramFile, error) {
	names := []string{name}
	switch programExtension(name) {
	case "":
		names = []string{name + ".COM", name + ".BAT", name + ".BTM"}
	case ".COM", ".BAT", ".BTM":
	default:
		return dosProgramFile{}, errBadDOSCommand
	}
	for _, candidate := range names {
		program, err := s.view.programFile(candidate, s.comCapacity)
		if !errors.Is(err, fs.ErrNotExist) {
			return program, err
		}
	}
	if strings.ContainsAny(name, `:\/`) {
		return dosProgramFile{}, fs.ErrNotExist
	}

	if s.pathErr != nil {
		return dosProgramFile{}, s.pathErr
	}
	for _, directory := range s.view.programDirectories(s.path) {
		for _, candidate := range names {
			location := dosLocation{directory.drive, path.Join(directory.name, candidate)}
			qualified := location.String()
			program, err := s.view.programFile(qualified, s.comCapacity)
			if !errors.Is(err, fs.ErrNotExist) {
				return program, err
			}
		}
	}
	return dosProgramFile{}, fs.ErrNotExist
}

func (view dosFileView) programFile(name string, comCapacity int) (dosProgramFile, error) {
	drive, resolved, err := view.resolve(name)
	if err != nil {
		return dosProgramFile{}, err
	}
	location := dosLocation{drive, resolved}
	if view.excludes(location) {
		return dosProgramFile{}, fs.ErrNotExist
	}
	info, err := view.files.Stat(view.ctx, drive, resolved)
	if err != nil {
		return dosProgramFile{}, err
	}
	limit := uint64(maxBatchSize)
	switch programExtension(name) {
	case ".COM":
		limit = uint64(comCapacity)
	}
	if info.Type&diskfs.TypeRegular == 0 || info.Size > limit {
		return dosProgramFile{}, localize.Errorf("Invalid program file or file too large")
	}
	return dosProgramFile{name, dosEntry{location, info}}, nil
}

func (view dosFileView) readProgramFile(entry dosEntry) ([]byte, error) {
	location := entry.location
	file, err := view.files.Open(view.ctx, location.drive, location.name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	if err != nil {
		return nil, err
	}
	data := make([]byte, entry.info.Size)
	_, err = io.ReadFull(io.NewSectionReader(file, 0, int64(entry.info.Size)), data)
	return data, errors.Join(err, file.Close())
}
