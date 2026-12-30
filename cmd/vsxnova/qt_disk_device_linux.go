// SPDX-License-Identifier: GPL-3.0-or-later
//go:build msxqt && linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
	"golang.org/x/sys/unix"
)

func editorBlockDeviceFlags(flags int, writable bool) (int, error) {
	flags |= unix.O_NONBLOCK
	if writable {
		// The kernel rejects exclusive opens of disks in use by mounted volumes.
		flags |= unix.O_EXCL
	}
	return flags, nil
}

func editorBlockDeviceGeometry(file *os.File, info os.FileInfo) (int64, uint64, error) {
	device := uint64(info.Sys().(*syscall.Stat_t).Rdev)
	sys := fmt.Sprintf("/sys/dev/block/%d:%d", unix.Major(device), unix.Minor(device))
	if _, err := os.Stat(sys); err != nil {
		return 0, 0, localize.Errorf("identify block device: %w", err)
	}
	if _, err := os.Stat(filepath.Join(sys, "partition")); err == nil {
		return 0, 0, localize.New("Choose the whole disk rather than a partition.")
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, 0, err
	}
	fd := int(file.Fd())
	logicalSector, err := unix.IoctlGetInt(fd, unix.BLKSSZGET)
	if err != nil {
		return 0, 0, err
	}
	if logicalSector != sectorSize {
		return 0, 0, localize.New("This disk editor requires 512-byte logical sectors.")
	}
	size, err := unix.IoctlGetUint64(fd, unix.BLKGETSIZE64)
	if err != nil {
		return 0, 0, err
	}
	if size > sn.MaxInt64 {
		return 0, 0, localize.New("The device is too large.")
	}
	identity, err := unix.IoctlGetUint64(fd, unix.BLKGETDISKSEQ)
	if err != nil {
		return 0, 0, localize.Errorf("identify the current disk: %w", err)
	}
	return int64(size), identity, nil
}

func rereadEditorBlockDevice(file *os.File) error {
	_, err := unix.IoctlRetInt(int(file.Fd()), unix.BLKRRPART)
	return err
}
