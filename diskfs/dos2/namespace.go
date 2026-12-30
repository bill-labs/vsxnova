// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"bytes"
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"go.one-one.info/dos83"
	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
)

const (
	DuplicateFilename Status = 0xd3
	InvalidMove       Status = 0xd2
	DotOperation      Status = 0xce
	DeadHandle        Status = 0xba
	deadObject               = 0x80
	deletedDevice            = 0x40
)

func isNamespaceDevice(name string) bool { _, yes := DeviceName(name); return yes }

func DotLeaf(raw []byte) bool {
	if len(raw) >= 2 && raw[1] == ':' {
		raw = raw[2:]
	}
	raw = bytes.TrimRight(raw, "/\\")
	i := bytes.LastIndexAny(raw, "/\\")
	return bytes.Equal(raw[i+1:], []byte(".")) || bytes.Equal(raw[i+1:], []byte(".."))
}

// NamespaceTarget parses a rename mask or a move destination on the source drive.
func (f *Files) NamespaceTarget(raw []byte, rename bool) (dos83.Name, string, error) {
	if bytes.ContainsRune(raw, ':') {
		return dos83.Name{}, "", InvalidFilename
	}
	if rename {
		if len(raw) == 0 || bytes.ContainsAny(raw, "/\\") || DotLeaf(raw) {
			return dos83.Name{}, "", InvalidFilename
		}
		pattern, err := f.SearchPattern(raw)
		return pattern, "", err
	}
	destination, err := f.normalizePath(raw)
	return dos83.Name{}, destination, err
}

func beneath(name, parent string) bool {
	return name == parent || strings.HasPrefix(name, parent+"/")
}

func (f *Files) rebaseDirectories(drive int, old, next string, publish bool) error {
	if next != "" {
		for d := 0; d < min(8, f.fs.Physical().Drives()); d++ {
			if !f.fs.Physical().SameRoot(drive, d) {
				continue
			}
			raw, err := f.physicalDirectoryBytes(d)
			if err != nil {
				return err
			}
			current, err := f.normalizePath(raw)
			if err != nil {
				return diskfs.ErrCorrupt
			}
			current = "/" + current
			if !beneath(current, old) {
				continue
			}
			changed := next + strings.TrimPrefix(current, old)
			encoded, err := f.codec.Encode([]byte(changed))
			if err != nil || len(bytes.TrimPrefix(encoded, []byte{'/'})) > 63 {
				return PathTooLong
			}
			if publish {
				if err := f.current.SetDirectory(d, changed); err != nil {
					return err
				}
			}
		}
	}
	if publish {
		var bindings []directory
		for _, d := range f.dirs {
			if f.fs.Physical().SameRoot(drive, d.physical) && beneath(d.path, old) {
				if next == "" {
					continue // removed directory capabilities are revoked
				}
				d.path = next + strings.TrimPrefix(d.path, old)
			}
			bindings = append(bindings, d)
		}
		f.dirs = bindings
	}
	return nil
}

// Namespace operates on an already resolved DOS entry. Path operations are
// serialized by the shared VFS view; they are not atomic against external host
// namespace actors. Handle operations additionally verify a retained object.
func (f *Files) Namespace(ctx context.Context, drive int, name string, fn byte, pattern [11]byte, destination string) error {
	name, err := f.checkPath(drive, name)
	if err != nil {
		return err
	}
	return f.namespace(ctx, f.fs.PhysicalDrive(drive), name, fn, pattern, destination, 0, nil, nil)
}

func (f *Files) namespace(ctx context.Context, drive int, name string, fn byte, pattern [11]byte, destination string, exclude uint64, retained diskfs.Handle, before func() error) error {
	if fn < 0x4d || fn > 0x4f {
		return diskfs.ErrInvalidArgument
	}
	backing := f.fs.Physical()
	if !backing.Available(drive) {
		return InvalidDrive
	}
	if isNamespaceDevice(name) {
		return nil
	}
	if name == "/" {
		return DotOperation
	}
	info, err := backing.Stat(ctx, drive, name)
	if err != nil {
		return err
	}
	if retained != nil && info.IsDir() {
		return NoFile
	}
	if !info.IsDir() {
		if info.Type&diskfs.TypeRegular == 0 {
			return diskfs.ErrNotSupported
		}
		probe, err := backing.Open(ctx, drive, name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
		if err != nil {
			return err
		}
		if retained != nil {
			var same bool
			same, err = dosfs.SameObject(ctx, retained, probe)
			if err == nil && !same {
				err = diskfs.ErrNotSupported
			}
		}
		if err == nil {
			err = f.independent(ctx, probe, exclude)
		}
		err = errors.Join(err, probe.Close())
		if err != nil {
			return err
		}
	}
	if fn == 0x4d {
		if !info.IsDir() && info.Attributes&diskfs.AttributeReadOnly != 0 {
			return ReadOnly
		}
		if retained != nil {
			err := backing.RemoveOpen(ctx, drive, name, retained)
			if !errors.Is(err, diskfs.ErrNotSupported) {
				return namespaceStatus(err)
			}
		}
		if info.IsDir() {
			entries, err := backing.ReadDir(ctx, drive, name)
			if err != nil {
				return err
			}
			if len(entries) != 0 {
				return DirectoryNotEmpty
			}
		}
		if err := backing.Remove(ctx, drive, name, info.IsDir()); err != nil {
			return namespaceStatus(err)
		}
		if info.IsDir() {
			return f.rebaseDirectories(drive, name, "", true)
		}
		return nil
	}
	var next string
	if fn == 0x4e {
		old, err := f.gen.Parse(path.Base(name))
		if err != nil {
			return InvalidFilename
		}
		for i, v := range pattern {
			if v != '?' {
				old[i] = v
			}
		}
		old, err = f.gen.Normalize(old)
		if err != nil {
			return InvalidFilename
		}
		leaf, err := f.gen.Display(old)
		if err != nil {
			return InvalidFilename
		}
		next = path.Join(path.Dir(name), leaf)
	} else if fn == 0x4f {
		raw, err := f.physicalDirectoryBytes(drive)
		if err != nil {
			return err
		}
		current, err := f.normalizePath(raw)
		if err != nil {
			return diskfs.ErrCorrupt
		}
		parent, err := dosfs.Resolve("/"+current, destination)
		if err != nil {
			return InvalidPath
		}
		if info.IsDir() && beneath(parent, name) {
			return InvalidMove
		}
		dir, err := backing.Stat(ctx, drive, parent)
		if err != nil {
			if FileStatus(err) == NoFile {
				return NoDirectory
			}
			return err
		}
		if !dir.IsDir() {
			return NoDirectory
		}
		next = path.Join(parent, path.Base(name))
	} else {
		return diskfs.ErrInvalidArgument
	}
	encoded, err := f.codec.Encode([]byte(strings.TrimPrefix(next, "/")))
	if err != nil || len(encoded) > 63 {
		return PathTooLong
	}
	if _, err := backing.Stat(ctx, drive, next); err == nil {
		return DuplicateFilename
	} else if FileStatus(err) != NoFile {
		return err
	}
	if info.IsDir() {
		if err := f.rebaseDirectories(drive, name, next, false); err != nil {
			return err
		}
	}
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	err = diskfs.ErrNotSupported
	if retained != nil {
		err = backing.RenameOpen(ctx, drive, name, next, retained)
	}
	if errors.Is(err, diskfs.ErrNotSupported) {
		err = backing.Rename(ctx, drive, name, next)
	}
	if err != nil {
		if FileStatus(err) == FileExists {
			return DuplicateFilename
		}
		return namespaceStatus(err)
	}
	for id := 1; id <= objectCount; id++ {
		o := objectOffset(byte(id))
		token := f.load(o, 8)
		if entry, ok := f.names[token]; ok && f.fs.Physical().SameRoot(drive, f.physicalDrive(o)) && beneath(entry, name) {
			f.names[token] = next + strings.TrimPrefix(entry, name)
		}
	}
	if info.IsDir() {
		return f.rebaseDirectories(drive, name, next, true)
	}
	return nil
}

func namespaceStatus(err error) error {
	if errors.Is(err, diskfs.ErrBusy) {
		return FileOpen
	}
	return err
}

// closeDead releases a guest reference without ensuring a removed host file.
// No capability survives a successful unlink.
func (f *Files) closeDead(h byte, o int) error {
	if _, err := f.usedObjects(); err != nil {
		return err
	}
	id := f.get(handleOffset(h))
	f.put(handleOffset(h), 0)
	f.put(handleOffset(h)+1, 0)
	used, err := f.usedObjects()
	if err != nil || used[id] {
		return err
	}
	token := f.load(o, 8)
	cap := f.caps[token]
	delete(f.caps, token)
	delete(f.names, token)
	for i := 0; i < objectSize; i++ {
		f.put(o+i, 0)
	}
	if cap != nil {
		return cap.Close()
	}
	return nil
}

// HandleNamespaceAt attempts the mutation while the source handle is live.
// The caller completes HDELETE after deciding whether to retry a disk error.
func (f *Files) HandleNamespaceAt(ctx context.Context, h, fn byte, pattern dos83.Name, destination string, when time.Time) error {
	if fn < 0x52 || fn > 0x54 {
		return InvalidSubfunction
	}
	o, handle, err := f.object(h)
	if err != nil {
		return err
	}
	if _, device := handle.(*deviceHandle); device {
		return nil
	}
	token := f.load(o, 8)
	name, ok := f.names[token]
	if !ok {
		return diskfs.ErrCorrupt
	}
	var ensure func() error
	if fn != 0x52 {
		ensure = func() error { return f.EnsureAt(ctx, h, when) }
	}
	return f.namespace(ctx, f.physicalDrive(o), name, fn-5, pattern, destination, token, handle, ensure)
}

// FinishHandleDeleteAt releases the supplied number and invalidates copies
// of a file object after the operation has completed or been abandoned.
func (f *Files) FinishHandleDeleteAt(ctx context.Context, h byte, cause error, when time.Time) error {
	o, handle, err := f.object(h)
	if err == DeadHandle {
		return errors.Join(DeadHandle, f.closeDead(h, o))
	}
	if err != nil {
		return err
	}
	if _, device := handle.(*deviceHandle); device {
		// Deletion consumes one number. Other device copies still work,
		// but a second HDELETE on the same object reports HDEAD.
		if f.get(o+12)&deletedDevice != 0 {
			cause = DeadHandle
		}
		f.put(o+12, f.get(o+12)|deletedDevice)
		return errors.Join(cause, f.CloseHandleAt(ctx, h, when))
	}
	if cause != nil {
		// Preserve already written data before discarding the shared object.
		cause = errors.Join(cause, f.EnsureAt(ctx, h, when))
	}
	// Duplicates and inherited copies now refer to a dead object.
	token := f.load(o, 8)
	f.put(o+12, f.get(o+12)|deadObject)
	f.put(o+13, 0)
	delete(f.caps, token)
	delete(f.names, token)
	return errors.Join(cause, handle.Close(), f.closeDead(h, o))
}
