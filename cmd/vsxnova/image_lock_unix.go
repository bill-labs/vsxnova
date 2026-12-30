//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockImage(file *os.File, writable bool) error {
	mode := unix.LOCK_SH
	if writable {
		mode = unix.LOCK_EX
	}
	for {
		err := unix.Flock(int(file.Fd()), mode|unix.LOCK_NB)
		if err != unix.EINTR {
			return err
		}
	}
}
