// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"bytes"
	"strings"

	"go.one-one.info/dos83"
	"go.one-one.info/emulation/diskfs"
)

// WholePath reads 5Eh's canonical RAM string and final-component byte offset.
// It is a pure bounded copy: no host lookup, normalization or retained Go path.
// Like other typed services, its owner must serialize it with file operations.
func (f *Files) WholePath() ([]byte, int, error) {
	if f.closed {
		return nil, 0, NotOpen
	}
	var raw [64]byte
	for i := range raw {
		raw[i] = f.ram.LoadByte(f.base + StateSize + uint16(i))
		if raw[i] == 0 {
			return raw[:i+1], bytes.LastIndexByte(raw[:i], '\\') + 1, nil
		}
	}
	return nil, 0, diskfs.ErrCorrupt
}

// shortPatternText joins the two OEM fields without decoding wildcard bytes.
func shortPatternText(pattern dos83.Name) []byte {
	leaf := bytes.Clone(bytes.TrimRight(pattern[:8], " "))
	if len(leaf) != 0 && leaf[0] == 0x05 {
		leaf[0] = 0xe5
	}
	if ext := bytes.TrimRight(pattern[8:], " "); len(ext) != 0 {
		leaf = append(append(leaf, '.'), ext...)
	}
	return leaf
}

// rememberWholePath publishes the resolved directory and the searched leaf.
func (f *Files) rememberWholePath(dir string, leaf []byte) error {
	if len(leaf) == 0 {
		return diskfs.ErrCorrupt
	}
	prefix, err := f.codec.Encode([]byte(strings.ReplaceAll(strings.TrimPrefix(dir, "/"), "/", "\\")))
	if err != nil {
		return InvalidFilename
	}
	if len(prefix) > 0 {
		prefix = append(prefix, '\\')
	}
	if len(prefix)+len(leaf) > 63 {
		return PathTooLong
	}
	var raw [64]byte
	copy(raw[:], prefix)
	copy(raw[len(prefix):], leaf)
	for i, v := range raw {
		f.ram.StoreByte(f.base+StateSize+uint16(i), v)
	}
	return nil
}
