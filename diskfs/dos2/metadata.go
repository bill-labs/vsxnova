// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
	"time"

	"go.one-one.info/dos83"
	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/rtctime"
)

// independent checks opened-object evidence while both handles remain live.
// DUP aliases have one capability token, so excluding that token excludes all
// duplicates. Unknown evidence must not mean "different files".
func (f *Files) independent(ctx context.Context, target diskfs.Handle, exclude uint64) error {
	var except *dosfs.OpenSet
	if exclude != 0 {
		except = f.opens
	}
	err := f.fs.CheckOpen(ctx, target, except, exclude)
	if errors.Is(err, dosfs.ErrFileOpen) {
		return FileOpen
	}
	return err
}

func setMetadata(ctx context.Context, handle diskfs.Handle, update diskfs.AttrUpdate) error {
	setter, ok := handle.(diskfs.HandleAttrSetter)
	if !ok {
		return diskfs.ErrNotSupported
	}
	return setter.SetAttr(ctx, update)
}

// EnsureAt publishes write metadata using the caller's captured DOS clock.
// It never reads live machine time on the worker or caches a clock in Go.
func (f *Files) EnsureAt(ctx context.Context, h byte, when time.Time) error {
	o, cap, err := f.object(h)
	if err == DeadHandle {
		return nil
	}
	if err != nil {
		return err
	}
	return f.ensureObjectAt(ctx, o, cap, when)
}

func (f *Files) ensureObjectAt(ctx context.Context, o int, cap diskfs.Handle, when time.Time) error {
	if f.get(o+13) != 0 && !when.IsZero() {
		if err := writeMetadata(ctx, cap, when); err != nil {
			return err
		}
	}
	if err := cap.Sync(ctx); err != nil {
		return err
	}
	f.put(o+13, 0)
	return nil
}

// FlushAt syncs actual regular-file capabilities, including suspended parents,
// once per open object. -1 selects every drive. The backing filesystem
// handles durability. Open handles, positions and guest mapper segments keep
// their current state.
func (f *Files) FlushAt(ctx context.Context, drive int, when time.Time) error {
	if f.closed {
		return NotOpen
	}
	if drive != -1 && (drive < 0 || drive >= min(8, f.fs.Drives())) {
		return InvalidDrive
	}
	used, err := f.usedObjects()
	if err != nil {
		return err
	}
	for id := 1; id <= objectCount; id++ {
		if !used[id] {
			continue
		}
		o := objectOffset(byte(id))
		if f.get(o+12)&deadObject != 0 {
			continue
		}
		cap := f.caps[f.load(o, 8)]
		if cap == nil {
			return diskfs.ErrCorrupt
		}
		if _, device := cap.(*deviceHandle); device || drive != -1 && f.physicalDrive(o) != f.fs.PhysicalDrive(drive) {
			continue
		}
		if err := f.ensureObjectAt(ctx, o, cap, when); err != nil {
			return err
		}
	}
	return nil
}

func writeMetadata(ctx context.Context, cap diskfs.Handle, when time.Time) error {
	if _, device := cap.(*deviceHandle); device {
		return nil
	}
	info, err := cap.Stat(ctx)
	if err != nil {
		return err
	}
	a := info.Attributes | diskfs.AttributeArchive
	return setMetadata(ctx, cap, diskfs.AttrUpdate{Attributes: &a, ModTime: &when})
}

func hostAttributes(a byte) diskfs.FileAttributes {
	var result diskfs.FileAttributes
	for _, m := range []struct {
		dos  byte
		host diskfs.FileAttributes
	}{{1, diskfs.AttributeReadOnly}, {2, diskfs.AttributeHidden}, {4, diskfs.AttributeSystem}, {32, diskfs.AttributeArchive}} {
		if a&m.dos != 0 {
			result |= m.host
		}
	}
	return result
}

func (f *Files) checkPath(drive int, name string) (string, error) {
	if f.closed {
		return "", NotOpen
	}
	if !f.fs.Available(drive) {
		return "", InvalidDrive
	}
	if !strings.HasPrefix(name, "/") {
		return "", diskfs.ErrInvalidPath
	}
	return dosfs.Resolve("/", name)
}

func attrUpdate(info diskfs.Info, a byte) (diskfs.AttrUpdate, error) {
	allowed := byte(0x27)
	if info.IsDir() {
		allowed = 2
	}
	if (attributes(info)^a)&^allowed != 0 {
		return diskfs.AttrUpdate{}, InvalidAttributes
	}
	value := hostAttributes(a)
	return diskfs.AttrUpdate{Attributes: &value}, nil
}

// HandleAttributes implements the file portion of 55h; get is permitted with
// other opens, set requires no independent open. The original FIB is untouched.
func (f *Files) HandleAttributes(ctx context.Context, h byte, value *byte) (byte, error) {
	return f.handleAttributes(ctx, h, value, nil)
}

// HandleAttributesAt also publishes a dirty file's implicit ENSURE timestamp
// from the caller's machine-lane clock snapshot, never a worker clock.
func (f *Files) HandleAttributesAt(ctx context.Context, h byte, value *byte, when time.Time) (byte, error) {
	return f.handleAttributes(ctx, h, value, &when)
}

func (f *Files) handleAttributes(ctx context.Context, h byte, value *byte, when *time.Time) (byte, error) {
	o, cap, err := f.object(h)
	if err != nil {
		return 0, err
	}
	if _, device := cap.(*deviceHandle); device {
		return 0, nil
	}
	info, err := cap.Stat(ctx)
	if err != nil {
		return 0, err
	}
	if value == nil {
		return attributes(info), nil
	}
	update, err := attrUpdate(info, *value)
	if err != nil {
		return 0, err
	}
	if err = f.independent(ctx, cap, f.load(o, 8)); err != nil {
		return 0, err
	}
	if when != nil && f.get(o+13) != 0 {
		if err = writeMetadata(ctx, cap, *when); err != nil {
			return 0, err
		}
	}
	if err = cap.Sync(ctx); err != nil {
		return 0, err
	}
	if err = setMetadata(ctx, cap, update); err != nil {
		return 0, err
	}
	info, err = cap.Stat(ctx)
	if err != nil {
		return 0, err
	}
	f.put(o+15, 0)
	if info.Attributes&diskfs.AttributeReadOnly != 0 {
		f.put(o+15, 1)
	}
	f.put(o+13, 0)
	return attributes(info), nil
}

// HandleTime is the canonical-time part of 56h. Raw invalid DOS date/time
// words cannot be represented by this API and remain a separate ABI contract.
func (f *Files) HandleTime(ctx context.Context, h byte, value *time.Time) (time.Time, error) {
	o, cap, err := f.object(h)
	if err != nil {
		return time.Time{}, err
	}
	if _, device := cap.(*deviceHandle); device {
		return time.Time{}, nil
	}
	if value != nil {
		if err = f.independent(ctx, cap, f.load(o, 8)); err != nil {
			return time.Time{}, err
		}
		if err = cap.Sync(ctx); err != nil {
			return time.Time{}, err
		}
		update := diskfs.AttrUpdate{ModTime: value}
		if f.get(o+13) != 0 {
			info, e := cap.Stat(ctx)
			if e != nil {
				return time.Time{}, e
			}
			a := info.Attributes | diskfs.AttributeArchive
			update.Attributes = &a
		}
		if err = setMetadata(ctx, cap, update); err != nil {
			return time.Time{}, err
		}
		f.put(o+13, 0)
	}
	info, err := cap.Stat(ctx)
	return info.ModTime, err
}

// entryMetadata uses a retained file object for path operations too. Directory
// metadata uses the VFS directory operation, since its stream isn't a mutable
// opened directory capability. It never closes guest-owned handles to proceed.
func (f *Files) entryMetadata(ctx context.Context, drive int, name string, update *diskfs.AttrUpdate) (result diskfs.Info, resultErr error) {
	name, err := f.checkPath(drive, name)
	if err != nil {
		return diskfs.Info{}, err
	}
	info, err := f.fs.Stat(ctx, drive, name)
	if err != nil || update == nil {
		return info, err
	}
	if info.IsDir() {
		if err = f.fs.SetAttr(ctx, drive, name, *update); err != nil {
			return diskfs.Info{}, err
		}
		return f.fs.Stat(ctx, drive, name)
	}
	if info.Type&diskfs.TypeRegular == 0 {
		return diskfs.Info{}, diskfs.ErrNotSupported
	}
	cap, err := f.fs.Open(ctx, drive, name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	if err != nil {
		return diskfs.Info{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, cap.Close()) }()
	if err = f.independent(ctx, cap, 0); err != nil {
		return diskfs.Info{}, err
	}
	if err = setMetadata(ctx, cap, *update); err != nil {
		return diskfs.Info{}, err
	}
	return cap.Stat(ctx)
}

func (f *Files) EntryAttributes(ctx context.Context, drive int, name string, value *byte) (byte, error) {
	info, err := f.entryMetadata(ctx, drive, name, nil)
	if err != nil {
		return 0, err
	}
	if value == nil {
		return attributes(info), nil
	}
	clean, err := f.checkPath(drive, name)
	if err != nil {
		return 0, err
	}
	if clean == "/" {
		return 0, InvalidAttributes
	}
	update, err := attrUpdate(info, *value)
	if err != nil {
		return 0, err
	}
	info, err = f.entryMetadata(ctx, drive, name, &update)
	return attributes(info), err
}

func (f *Files) EntryTime(ctx context.Context, drive int, name string, value *time.Time) (time.Time, error) {
	var update *diskfs.AttrUpdate
	if value != nil {
		update = &diskfs.AttrUpdate{ModTime: value}
	}
	info, err := f.entryMetadata(ctx, drive, name, update)
	return info.ModTime, err
}

// makeEntry implements resolved-name creation shared by 42h/44h. Replacement
// retains the opened host object and applies metadata before truncating it.
// A backend metadata failure after exclusive creation leaves the new entry;
// there is no unsafe rollback by a name which another actor may have replaced.
func (f *Files) makeEntry(ctx context.Context, drive int, name string, attr byte, when time.Time) (diskfs.Handle, error) {
	name, err := f.checkPath(drive, name)
	if err != nil {
		return nil, err
	}
	if attr&8 != 0 {
		return nil, InvalidAttributes
	}
	directory := attr&16 != 0
	info, err := f.fs.Stat(ctx, drive, name)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if exists {
		if attr&128 != 0 {
			return nil, FileExists
		}
		if info.IsDir() {
			return nil, DirectoryExists
		}
		if directory {
			return nil, FileExists
		}
		if info.Attributes&diskfs.AttributeReadOnly != 0 {
			return nil, ReadOnly
		}
		if info.Attributes&diskfs.AttributeSystem != 0 {
			return nil, SystemExists
		}
		if info.Type&diskfs.TypeRegular == 0 {
			return nil, diskfs.ErrNotSupported
		}
	}
	if directory {
		if err = f.fs.Mkdir(ctx, drive, name, 0700); err != nil {
			return nil, err
		}
		if attr&2 != 0 {
			a := hostAttributes(2)
			if err = f.fs.SetAttr(ctx, drive, name, diskfs.AttrUpdate{Attributes: &a}); err != nil {
				return nil, err
			}
		}
		if err = f.fs.SetAttr(ctx, drive, name, diskfs.AttrUpdate{ModTime: &when}); err != nil {
			return nil, err
		}
		return nil, nil
	}
	flags := diskfs.OpenRead | diskfs.OpenWrite
	if !exists {
		flags |= diskfs.OpenCreate | diskfs.OpenExclusive
	}
	cap, err := f.fs.Open(ctx, drive, name, diskfs.OpenOptions{Flags: flags, Mode: 0600})
	if err != nil {
		return nil, err
	}
	fail := func(err error) (diskfs.Handle, error) { return nil, errors.Join(err, cap.Close()) }
	if err = f.independent(ctx, cap, 0); err != nil {
		return fail(err)
	}
	opened, err := cap.Stat(ctx)
	if err != nil {
		return fail(err)
	}
	if opened.Type&diskfs.TypeRegular == 0 {
		return fail(diskfs.ErrNotSupported)
	}
	if exists && opened.Attributes&diskfs.AttributeReadOnly != 0 {
		return fail(ReadOnly)
	}
	if exists && opened.Attributes&diskfs.AttributeSystem != 0 {
		return fail(SystemExists)
	}
	a := hostAttributes(attr&7 | 32)
	initial := a
	if exists {
		initial &^= diskfs.AttributeReadOnly
	}
	if err = setMetadata(ctx, cap, diskfs.AttrUpdate{Attributes: &initial, ModTime: &when}); err != nil {
		return fail(err)
	}
	if exists {
		if err = cap.Truncate(ctx, 0); err != nil {
			return fail(err)
		}
		if err = setMetadata(ctx, cap, diskfs.AttrUpdate{Attributes: &a, ModTime: &when}); err != nil {
			return fail(err)
		}
	}
	return cap, nil
}

func (f *Files) Create(ctx context.Context, drive int, name string, mode, attr byte, when time.Time) (byte, error) {
	if mode&^7 != 0 {
		return 255, InvalidSubfunction
	}
	var h, id byte
	var err error
	if attr&16 == 0 {
		h, id, err = f.available()
		if err != nil {
			return 255, err
		}
	}
	cap, err := f.makeEntry(ctx, drive, name, attr, when)
	if err != nil {
		return 255, err
	}
	if cap == nil {
		return 255, nil
	}
	info, err := cap.Stat(ctx)
	if err != nil {
		_ = cap.Close()
		return 255, err
	}
	f.adopt(h, id, cap, drive, mode, info)
	f.names[f.load(objectOffset(id), 8)] = name
	return h, nil
}

// FindNew consumes already expanded 8+3 patterns/templates. The Z80 string
// parser remains separate. On a documented existing-entry error it returns
// that entry's FIB alongside the error, as required by the original 42h ABI.
func (f *Files) FindNew(ctx context.Context, drive int, dir string, pattern, template dos83.Name, attr byte, when time.Time) (FIB, error) {
	gen := f.gen
	name := pattern
	for i, b := range name {
		if b == '?' {
			name[i] = template[i]
		}
	}
	name, err := gen.Normalize(name)
	if err != nil {
		return FIB{}, InvalidFilename
	}
	visible, err := gen.Display(name)
	if err != nil {
		return FIB{}, InvalidFilename
	}
	dir, err = f.checkPath(drive, dir)
	if err != nil {
		return FIB{}, err
	}
	encoded, err := f.codec.Encode([]byte(strings.TrimPrefix(path.Join(dir, visible), "/")))
	if err != nil {
		return FIB{}, InvalidFilename
	}
	if len(encoded) > 63 {
		return FIB{}, PathTooLong
	}
	// Reserve directory evidence before any host creation side effects.
	if _, err = f.findFirst(ctx, drive, dir, name, pattern, 16|2|4); err != nil && !errors.Is(err, NoFile) {
		return FIB{}, err
	}
	cap, err := f.makeEntry(ctx, drive, path.Join(dir, visible), attr, when)
	if err != nil {
		for _, status := range []Status{FileExists, ReadOnly, SystemExists, DirectoryExists, FileOpen} {
			if errors.Is(err, status) {
				fib, e := f.findFirst(ctx, drive, dir, name, pattern, 16|2|4)
				if e == nil {
					return fib, err
				}
				break
			}
		}
		return FIB{}, err
	}
	if cap != nil {
		err = errors.Join(cap.Sync(ctx), cap.Close())
		if err != nil {
			return FIB{}, err
		}
	}
	return f.findFirst(ctx, drive, dir, name, pattern, 16|2|4)
}

func (f *Files) FindNewWithin(ctx context.Context, parent FIB, pattern, template dos83.Name, attr byte, when time.Time) (FIB, error) {
	if parent[14]&16 == 0 {
		return FIB{}, InvalidAttributes
	}
	d, name, err := f.directoryFIBPath(ctx, parent)
	if err != nil {
		return FIB{}, err
	}
	return f.FindNew(ctx, d.drive, name, pattern, template, attr, when)
}

func (f *Files) NameTemplate(raw []byte) (dos83.Name, error) {
	text, err := f.codec.Decode(raw)
	if err != nil || len(text) == 0 {
		return dos83.Name{}, InvalidFilename
	}
	name, err := f.gen.Parse(string(text))
	if err != nil {
		return dos83.Name{}, InvalidFilename
	}
	return name, nil
}

// DOS raw words can hold invalid civil dates; portable VFS time cannot. Refuse
// that unsupported domain explicitly, without normalization or a Go side table.
func DecodeFileTime(clock, date uint16) (time.Time, error) {
	if clock&31 > 29 {
		return time.Time{}, diskfs.ErrNotSupported
	}
	value, err := rtctime.NewUTC(1980+int64(date>>9), byte(date>>5&15), byte(date&31), byte(clock>>11), byte(clock>>5&63), byte(clock&31)*2, 1980, 2079)
	if err != nil {
		return time.Time{}, diskfs.ErrNotSupported
	}
	return rtctime.UTCFileTime(value, 1980, 2079)
}

// TestHandle is the file portion of 4Ch. A device source never inspects name.
func (f *Files) TestHandle(ctx context.Context, h byte, drive int, name string) (same bool, resultErr error) {
	if ctx == nil {
		return false, diskfs.ErrInvalidArgument
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_, cap, err := f.object(h)
	if err != nil {
		return false, err
	}
	if _, device := cap.(*deviceHandle); device {
		return false, nil
	}
	if _, device := DeviceName(name); device {
		return false, nil
	}
	name, err = f.checkPath(drive, name)
	if err != nil {
		return false, err
	}
	probe, err := f.fs.Open(ctx, drive, name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	if err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, probe.Close()) }()
	return dosfs.SameObject(ctx, cap, probe)
}
