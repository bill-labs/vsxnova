// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
)

// RedirectCommand replaces a standard handle in the current command scope.
// Its caller owns restoring the parent table or closing the command's files.
func (f *Files) RedirectCommand(ctx context.Context, target byte, drive int, name string, appendOutput bool, when time.Time) error {
	if target > 2 || target == 0 && appendOutput {
		return InvalidSubfunction
	}
	var handle byte
	var err error
	if target == 0 {
		const mode = 5 // read-only, inheritable
		if device, isDevice := DeviceName(name); isDevice {
			handle, err = f.OpenDevice(device, mode)
		} else {
			handle, err = f.Open(ctx, drive, name, mode)
		}
	} else {
		handle, err = f.OpenCommandOutput(ctx, drive, name, appendOutput, when)
	}
	if err != nil {
		return err
	}
	return f.installStream(ctx, target, handle, when)
}

// RedirectPipe must open the reserved object even when the previous command
// wrote zero bytes. Never recreate a missing pipe or truncate a replacement.
func (f *Files) RedirectPipe(ctx context.Context, target byte, drive int, name string, original diskfs.Handle, when time.Time) error {
	if target > 1 || original == nil {
		return InvalidSubfunction
	}
	mode := byte(5) // read-only stdin
	if target == 1 {
		mode = 6 // write-only stdout
	}
	handle, err := f.open(ctx, drive, name, mode, false)
	if err != nil {
		return err
	}
	_, opened, err := f.object(handle)
	if err == nil {
		var same bool
		same, err = dosfs.SameObject(ctx, original, opened)
		if err == nil && !same {
			err = diskfs.ErrMediaChanged
		}
	}
	if err != nil {
		return errors.Join(err, f.CloseHandleAt(context.WithoutCancel(ctx), handle, when))
	}
	return f.installStream(ctx, target, handle, when)
}

func (f *Files) installStream(ctx context.Context, target, handle byte, when time.Time) error {
	if handle == target {
		return nil
	}
	if err := f.CloseHandleAt(ctx, target, when); err != nil && !errors.Is(err, NotOpen) {
		return errors.Join(err, f.CloseHandleAt(context.WithoutCancel(ctx), handle, when))
	}
	// Move the reference so both the file cursor and inheritance mode survive.
	from, to := handleOffset(handle), handleOffset(target)
	f.put(to, f.get(from))
	f.put(to+1, f.get(from+1))
	f.put(from, 0)
	f.put(from+1, 0)
	return nil
}

// OpenCommandOutput opens a DOS shell destination without changing the
// standard handles. Its process owns the returned handle.
func (f *Files) OpenCommandOutput(ctx context.Context, drive int, name string, appendOutput bool, when time.Time) (byte, error) {
	const mode = 6 // write-only, inheritable
	if device, isDevice := DeviceName(name); isDevice {
		return f.OpenDevice(device, mode)
	}
	if !appendOutput {
		return f.Create(ctx, drive, name, mode, 0, when)
	}
	handle, err := f.open(ctx, drive, name, mode, false)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, NoFile) {
		return f.Create(ctx, drive, name, mode, 0, when)
	}
	if err != nil {
		return handle, err
	}
	o := objectOffset(f.get(handleOffset(handle)))
	if f.get(o+15) != 0 {
		err = ReadOnly
	} else {
		_, err = f.Seek(ctx, handle, 2, 0)
	}
	if err != nil {
		return 255, errors.Join(err, f.CloseHandleAt(context.WithoutCancel(ctx), handle, when))
	}
	return handle, nil
}

// RedirectCommandErrorToOutput makes both streams share a single open file
// and its position, including when a guest inherits the handles.
func (f *Files) RedirectCommandErrorToOutput(ctx context.Context, when time.Time) error {
	if _, _, err := f.object(1); err != nil {
		return err
	}
	if err := f.CloseHandleAt(ctx, 2, when); err != nil && !errors.Is(err, NotOpen) {
		return err
	}
	from, to := handleOffset(1), handleOffset(2)
	f.put(to, f.get(from))
	f.put(to+1, f.get(from+1))
	return nil
}
