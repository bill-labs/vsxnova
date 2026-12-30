package main

import (
	"os"

	sn "go.one-one.info/sn-go"
	"golang.org/x/sys/windows"
)

func lockImage(file *os.File, writable bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if writable {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	return windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, sn.MaxUint32, sn.MaxUint32, &windows.Overlapped{})
}
