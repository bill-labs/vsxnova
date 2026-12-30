package main

import (
	"bytes"
	"errors"
	"strings"

	"go.one-one.info/oem"
	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
)

func (d *dosShell) freeCommand(args []string) msx.TrapDisposition {
	drive := int(d.DefaultDrive())
	if len(args) > 1 {
		return d.commandError(localize.New("Use FREE [drive:]"))
	}
	if len(args) == 1 {
		name := strings.ToUpper(args[0])
		if len(name) == 1 {
			name += ":"
		}
		var ok bool
		drive, ok = vbdosDrive(name)
		if !ok {
			return d.commandError(dos2.InvalidDrive)
		}
	}
	view := d.fileView()
	if !view.files.Available(drive) {
		return d.commandError(dos2.InvalidDrive)
	}
	var total, free uint64
	var label string
	return d.awaitFileChange(func() error {
		var err error
		total, err = view.files.TotalBytes(view.ctx, drive)
		if err == nil {
			free, err = view.files.FreeBytes(view.ctx, drive)
		}
		if err != nil {
			return err
		}
		if free > total {
			return localize.New("Available space exceeds disk capacity")
		}
		label, err = view.volumeLabel(drive)
		return err
	}, func(err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		volume := "has no name"
		if label != "" {
			volume = "is " + label
		}
		totalKiB, freeKiB := total/1024, free/1024
		text := d.format("Volume in drive %c: %s\r\n%8dK total disk space\r\n%8dK used disk space\r\n%8dK available disk space\r\n",
			'A'+drive, volume, totalKiB, totalKiB-freeKiB, freeKiB)
		return d.commandResult(text, dosSuccess)
	})
}

func (d dosFileView) volumeLabel(drive int) (string, error) {
	label, err := d.files.VolumeLabel(d.ctx, drive)
	if errors.Is(err, diskfs.ErrNotExist) || errors.Is(err, diskfs.ErrNotSupported) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	codec, err := oem.Lookup(d.files.Codepage())
	if err != nil {
		return "", err
	}
	decoded, err := codec.Decode(bytes.TrimRight(label[:], " "))
	return string(decoded), err
}
