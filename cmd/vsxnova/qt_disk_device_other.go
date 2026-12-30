// SPDX-License-Identifier: GPL-3.0-or-later
//go:build msxqt && !linux

package main

import (
	"go.one-one.info/vsxnova/internal/localize"
	"os"
)

var errEditorBlockDevice = localize.New("This platform supports editing disk image files.")

func editorBlockDeviceFlags(int, bool) (int, error) {
	return 0, errEditorBlockDevice
}

func editorBlockDeviceGeometry(*os.File, os.FileInfo) (int64, uint64, error) {
	return 0, 0, errEditorBlockDevice
}

func rereadEditorBlockDevice(*os.File) error {
	return errEditorBlockDevice
}
