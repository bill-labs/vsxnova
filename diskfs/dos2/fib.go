// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"bytes"
	"context"
	"encoding/binary"
	"path"
	"slices"
	"sort"
	"time"

	"go.one-one.info/dos83"
	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
)

// FIB is an operation value copied from/to guest RAM, never persistent state
// in Files. Bytes 0..25 implement ASCII's public layout. Bytes 26..63 use our
// own directory capability, cursor, pattern, attributes, format marker and
// last-key continuation. The latter survives deletion before the next entry.
type FIB [64]byte

const maxDirectories = 256

var fibMarker = [3]byte{'S', 'F', 2}

type directory struct {
	token    uint64
	drive    int
	physical int
	path     string
	revision uint64
}

func attributes(info diskfs.Info) byte {
	var a byte
	if info.IsDir() {
		a |= 16
	}
	for _, m := range []struct {
		host diskfs.FileAttributes
		dos  byte
	}{{diskfs.AttributeReadOnly, 1}, {diskfs.AttributeHidden, 2}, {diskfs.AttributeSystem, 4}, {diskfs.AttributeArchive, 32}} {
		if info.Attributes&m.host != 0 {
			a |= m.dos
		}
	}
	return a
}

func (f *Files) directory(drive int, name string) (directory, error) {
	physical := f.fs.PhysicalDrive(drive)
	revision := f.fs.VolumeRevision(drive)
	f.dirs = slices.DeleteFunc(f.dirs, func(d directory) bool {
		return d.physical == physical && d.revision != revision
	})
	for _, d := range f.dirs {
		if d.drive == drive && d.physical == physical && d.path == name {
			return d, nil
		}
	}
	if len(f.dirs) >= maxDirectories {
		return directory{}, NoRAM
	}
	d := directory{token: f.nextToken(), drive: drive, physical: physical, path: name, revision: revision}
	f.dirs = append(f.dirs, d)
	return d, nil
}

// PruneDriveBindings revokes guest FIBs whose logical letter changed backing.
func (f *Files) PruneDriveBindings() {
	f.dirs = slices.DeleteFunc(f.dirs, func(d directory) bool {
		return d.physical != f.fs.PhysicalDrive(d.drive)
	})
}

func (f *Files) bound(fib FIB) (directory, error) {
	if f.closed || fib[0] != 255 || !bytes.Equal(fib[50:53], fibMarker[:]) {
		return directory{}, NoFile
	}
	token := tokenIn(fib[26:34])
	for _, d := range f.dirs {
		if d.token == token && int(fib[25]) == d.drive+1 && d.physical == f.fs.PhysicalDrive(d.drive) &&
			d.revision == f.fs.VolumeRevision(d.drive) {
			return d, nil
		}
	}
	return directory{}, NoFile
}

func (f *Files) fill(fib FIB, entry diskfs.DirEntry) (FIB, error) {
	name, err := f.codec.Encode([]byte(entry.Name))
	if err != nil {
		return FIB{}, err
	}
	if len(name) > 12 || bytes.ContainsAny(name, "\x00/") {
		return FIB{}, diskfs.ErrInvalidName
	}
	clear(fib[:26])
	fib[0] = 255
	copy(fib[1:14], name)
	fib[14] = attributes(entry.Info)
	t := entry.Info.ModTime
	if clock, date, err := FileTimeWords(t); err == nil {
		binary.LittleEndian.PutUint16(fib[15:17], clock)
		binary.LittleEndian.PutUint16(fib[17:19], date)
	}
	if entry.Info.FATStartCluster <= 0xffff {
		binary.LittleEndian.PutUint16(fib[19:21], uint16(entry.Info.FATStartCluster))
	}
	if !entry.Info.IsDir() {
		if entry.Info.Size > 0xffffffff {
			return FIB{}, diskfs.ErrNotSupported
		}
		binary.LittleEndian.PutUint32(fib[21:25], uint32(entry.Info.Size))
	}
	return fib, nil
}

// FindFirst is the file/directory portion of 40h, after drive/path/pattern
// parsing. It has no implicit global search and allocates no cursor in Go.
func (f *Files) FindFirst(ctx context.Context, drive int, name string, pattern dos83.Name, attr byte) (FIB, error) {
	return f.findFirst(ctx, drive, name, pattern, pattern, attr)
}

func (f *Files) findFirst(ctx context.Context, drive int, name string, pattern, wholePathPattern dos83.Name, attr byte) (FIB, error) {
	if f.closed {
		return FIB{}, NotOpen
	}
	if !f.fs.Available(drive) {
		return FIB{}, InvalidDrive
	}
	if attr&8 != 0 {
		return FIB{}, diskfs.ErrNotSupported
	} // volume label service is separate
	name, err := dosfs.Resolve("/", name)
	if err != nil {
		return FIB{}, err
	}
	info, err := f.fs.Stat(ctx, drive, name)
	if err != nil {
		return FIB{}, err
	}
	if !info.IsDir() {
		return FIB{}, dosfs.ErrNotDirectory
	}
	if !bytes.ContainsRune(pattern[:], '?') {
		if visible, err := f.gen.Display(pattern); err == nil {
			if _, device := DeviceName(visible); device {
				fib := FIB{0: 0xff, 14: 0x80, 25: byte(drive + 1)}
				copy(fib[1:14], visible)
				return fib, f.rememberWholePath(name, fib[1:1+len(visible)])
			}
		}
	}
	d, err := f.directory(drive, name)
	if err != nil {
		return FIB{}, err
	}
	var fib FIB
	fib[0] = 255
	fib[25] = byte(drive + 1)
	binary.LittleEndian.PutUint64(fib[26:34], d.token)
	copy(fib[38:49], pattern[:])
	fib[49] = attr
	copy(fib[50:53], fibMarker[:])
	result, err := f.FindNext(ctx, fib)
	if err != nil {
		return result, err
	}
	leaf, _, _ := bytes.Cut(result[1:14], []byte{0})
	if bytes.ContainsRune(wholePathPattern[:], '?') {
		leaf = shortPatternText(wholePathPattern)
	}
	return result, f.rememberWholePath(d.path, leaf)
}

func (f *Files) FindNext(ctx context.Context, fib FIB) (FIB, error) {
	d, err := f.bound(fib)
	if err != nil {
		return FIB{}, err
	}
	entries, err := f.fs.ReadDir(ctx, d.drive, d.path)
	if err != nil {
		return FIB{}, err
	}
	if d.path != "/" && fib[49]&16 != 0 {
		// DOS searches expose these logical directory names. Their metadata
		// comes from the actual VFS objects; no cluster or FAT is allocated.
		for _, name := range []string{".", ".."} {
			info, err := f.fs.Stat(ctx, d.drive, path.Join(d.path, name))
			if err != nil {
				return FIB{}, err
			}
			info.Attributes = 0 // the special alias has only the directory attribute
			entries = append(entries, diskfs.DirEntry{Name: name, Info: info})
		}
	}
	// Ordering is our own deterministic view order, not physical FAT order.
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	gen := f.gen
	cursor := binary.LittleEndian.Uint32(fib[34:38])
	last := ""
	if cursor != 0 {
		var key dos83.Name
		copy(key[:], fib[53:64])
		last = string(bytes.TrimRight(key[:], " "))
		if last != "." && last != ".." {
			last, err = gen.Display(key)
			if err != nil {
				return FIB{}, NoFile
			}
		}
	}
	for index, entry := range entries {
		if cursor != 0 && entry.Name <= last {
			continue
		}
		if !entry.Info.IsDir() && entry.Info.Type&diskfs.TypeRegular == 0 {
			continue // host sockets/devices/links are not DOS disk files
		}
		if attributes(entry.Info)&(2|4|16)&^fib[49] != 0 {
			continue
		}
		alias, err := directoryAlias(gen, entry.Name)
		if err != nil {
			return FIB{}, err
		}
		if !matchesSearchPattern(dos83.Name(fib[38:49]), alias) {
			continue
		}
		binary.LittleEndian.PutUint32(fib[34:38], uint32(index+1))
		copy(fib[53:64], alias[:])
		result, err := f.fill(fib, entry)
		if err != nil {
			return FIB{}, err
		}
		result[25] = byte(d.drive + 1)
		return result, nil
	}
	return FIB{}, NoFile
}

func matchesSearchPattern(pattern, alias dos83.Name) bool {
	for i, b := range pattern {
		if b != '?' && b != alias[i] {
			return false
		}
	}
	return true
}

func directoryAlias(gen *dos83.Generator, name string) (dos83.Name, error) {
	if name != "." && name != ".." {
		return gen.Parse(name)
	}
	var key dos83.Name
	for i := range key {
		key[i] = ' '
	}
	copy(key[:], name)
	return key, nil
}

// A special directory FIB can anchor a search or a new child. It cannot be
// used as an ordinary file entry by erase/rename/attribute operations.
func (f *Files) directoryFIBPath(ctx context.Context, fib FIB) (directory, string, error) {
	if fib[14]&16 != 0 && (fib[1] == '.' && fib[2] == 0 || fib[1] == '.' && fib[2] == '.' && fib[3] == 0) {
		d, err := f.bound(fib)
		if err != nil {
			return directory{}, "", err
		}
		if d.path == "/" {
			return directory{}, "", NoFile
		}
		name := d.path
		if fib[2] == '.' {
			name = path.Dir(name)
		}
		info, err := f.fs.Stat(ctx, d.drive, name)
		if err != nil {
			return directory{}, "", err
		}
		if !info.IsDir() {
			return directory{}, "", NoFile
		}
		return d, name, nil
	}
	return f.fibPath(ctx, fib)
}

// fibPath resolves the current entry by its name, not a cursor index which
// could name a different object after external directory insertions.
func (f *Files) fibPath(ctx context.Context, fib FIB) (directory, string, error) {
	d, err := f.bound(fib)
	if err != nil {
		return directory{}, "", err
	}
	entries, err := f.fs.ReadDir(ctx, d.drive, d.path)
	if err != nil {
		return directory{}, "", err
	}
	name := fib[1:14]
	if n := bytes.IndexByte(name, 0); n >= 0 {
		name = name[:n]
	} else {
		return directory{}, "", NoFile
	}
	for _, e := range entries {
		encoded, err := f.codec.Encode([]byte(e.Name))
		if err != nil {
			return directory{}, "", err
		}
		if bytes.Equal(encoded, name) {
			return d, path.Join(d.path, e.Name), nil
		}
	}
	return directory{}, "", NoFile
}

func (f *Files) OpenFIB(ctx context.Context, fib FIB, mode byte) (byte, error) {
	if fib[14] == 0x80 && fib[0] == 0xff {
		name, _, _ := bytes.Cut(fib[1:14], []byte{0})
		if device, ok := DeviceName(string(name)); ok {
			return f.OpenDevice(device, mode)
		}
		return 255, InvalidDevice
	}
	if fib[14]&8 != 0 {
		return 255, InvalidAttributes
	}
	d, name, err := f.fibPath(ctx, fib)
	if err != nil {
		return 255, err
	}
	return f.Open(ctx, d.drive, name, mode)
}

func (f *Files) FIBPath(ctx context.Context, fib FIB) (int, string, error) {
	if fib[14]&8 != 0 {
		return 0, "", InvalidAttributes
	}
	d, name, err := f.fibPath(ctx, fib)
	return d.drive, name, err
}

// FindWithin handles 40h with a directory FIB in DE; source and destination
// may be the same RAM block because this API consumes an operation value.
func (f *Files) FindWithin(ctx context.Context, parent FIB, pattern dos83.Name, attr byte) (FIB, error) {
	if parent[14]&0x80 != 0 {
		return FIB{}, InvalidDevice
	}
	if parent[14]&16 == 0 {
		return FIB{}, InvalidAttributes
	}
	d, name, err := f.directoryFIBPath(ctx, parent)
	if err != nil {
		return FIB{}, err
	}
	return f.FindFirst(ctx, d.drive, name, pattern, attr)
}

func FileTimeWords(value time.Time) (clock, date uint16, err error) {
	// DOS2 file words use the same UTC representation as the disk backend.
	value = value.UTC()
	if value.Year() < 1980 || value.Year() > 2079 {
		return 0, 0, diskfs.ErrNotSupported
	}
	return uint16(value.Hour()<<11 | value.Minute()<<5 | value.Second()/2),
		uint16((value.Year()-1980)<<9 | int(value.Month())<<5 | value.Day()), nil
}
