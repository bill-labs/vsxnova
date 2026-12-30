// SPDX-License-Identifier: GPL-3.0-or-later
//go:build msxqt

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.one-one.info/emulation/diskfs/diskpart"
	"go.one-one.info/emulation/diskfs/fatfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

type qtDiskFormat uint8

const (
	qtFATFloppy qtDiskFormat = iota
	qtHardDisk
	qtInvalidDisk
)

func newQtDiskImage(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", localize.New("Select a filename for the new disk image.")
	}
	path = filepath.Clean(path)
	if filepath.Ext(path) == "" {
		path += ".dsk"
	}
	if err := createQtDiskImage(path); err != nil {
		return "", err
	}
	return path, nil
}

func (p qtProfile) newDiskFormat(key string) qtDiskFormat {
	switch p.value("disks") {
	case "vsx":
		if isQtDriveKey(key) {
			return qtFATFloppy
		}
	case "images":
		if !p.rawDrive(key) {
			return qtInvalidDisk
		}
		if strings.HasPrefix(key, "floppy-") {
			return qtFATFloppy
		}
		return qtHardDisk
	}
	return qtInvalidDisk
}

func (p qtProfile) newDiskMaxSectors(key string) uint32 {
	if p.newDiskFormat(key) == qtHardDisk && (p.value("disk") == "sunrise" || p.value("controller") == "sunrise") {
		return uint32(msx.SunriseMaxSectors)
	}
	return sn.MaxUint32 - sectorsPerMiB
}

func (d *qtDesktop) draftDiskDefaults(key, name string) (map[string]any, error) {
	p := d.draft
	if p.newDiskFormat(key) == qtInvalidDisk {
		return nil, localize.New("Invalid disk slot.")
	}
	if p.directory == "" {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, localize.New("Enter a machine name.")
		}
		directory, err := d.reserveMachineFolder(name)
		if err != nil {
			return nil, err
		}
		info, err := os.Lstat(directory)
		if err != nil {
			return nil, err
		}
		p.directory, d.draftFolder = directory, info
	} else if d.draftFolder != nil {
		if err := d.checkDraftFolder(); err != nil {
			return nil, err
		}
	}
	result, err := qtDiskDefaults(p.directory, key)
	if err == nil {
		result["MaxSizeMiB"] = p.newDiskMaxSectors(key) / sectorsPerMiB
	}
	return result, err
}

func qtDiskDefaults(directory, key string) (map[string]any, error) {
	var index int
	switch key {
	case "floppy-1", "floppy-2", "ide-1", "ide-2":
		index = int(key[len(key)-1] - '1')
	default:
		if !isQtDriveKey(key) {
			return nil, localize.New("Invalid disk slot.")
		}
		index = int(key[len(key)-1] - 'a')
	}
	folder := filepath.Join(directory, "Disks")
	if err := os.MkdirAll(folder, 0700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	available := func(stem string) string {
		for n := 1; ; n++ {
			name := stem + ".img"
			if n > 1 {
				name = fmt.Sprintf("%s (%d).img", stem, n)
			}
			occupied := false
			for _, entry := range entries {
				if strings.EqualFold(entry.Name(), name) {
					occupied = true
					break
				}
			}
			if !occupied {
				return filepath.Join(folder, name)
			}
		}
	}
	return map[string]any{"Folder": folder,
		"FloppyPath": available(fmt.Sprintf("Floppy%d", index)),
		"HardPath":   available(fmt.Sprintf("IDE%d", index))}, nil
}

func createDiskFile(path string, write func(*os.File) error) (err error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, file.Close())
		if err != nil {
			err = errors.Join(err, os.Remove(path))
		}
	}()

	if err := lockImage(file, true); err != nil {
		return err
	}
	if err := write(file); err != nil {
		return err
	}
	return file.Sync()
}

func createQtDiskImage(path string) error {
	return createDiskFile(path, func(file *os.File) error {
		part := diskpart.MBREntry{Sectors: 1440}
		if err := file.Truncate(int64(part.Sectors) * sectorSize); err != nil {
			return err
		}
		return formatDiskPartition(context.Background(), file, part, qtPartitionPlan{FAT: fatfs.FormatFAT12, Format: true}, 437, false)
	})
}
