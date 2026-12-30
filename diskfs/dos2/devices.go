// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"context"
	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
)

type Device byte

const (
	Console Device = iota + 1
	Auxiliary
	Printer
	Null
)

// DeviceName recognises the final DOS filename component, including an
// optional device colon. Extensions do not change the device identity.
// Drive/ASCIIZ validation belongs to the caller's path/register parser.
func DeviceName(name string) (Device, bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	if len(name) >= 2 && name[1] == ':' && (name[0]|0x20) >= 'a' && (name[0]|0x20) <= 'z' {
		name = name[2:]
	}
	name = strings.TrimSuffix(name, ":")
	if strings.ContainsAny(name, "\x00:*?") || strings.HasSuffix(name, "/") {
		return 0, false
	}
	leaf := path.Base(name)
	if i := strings.IndexByte(leaf, '.'); i >= 0 {
		leaf = leaf[:i]
	}
	switch strings.ToUpper(leaf) {
	case "CON":
		return Console, true
	case "AUX":
		return Auxiliary, true
	case "PRN", "LST":
		return Printer, true
	case "NUL":
		return Null, true
	}
	return 0, false
}

// deviceHandle is an immutable endpoint binding. All mode/EOF/position state
// is in the RAM open-object record. It does not own the borrowed Devices bridge.
type deviceHandle struct{ kind Device }

func (*deviceHandle) ReadAt([]byte, int64) (int, error)  { return 0, diskfs.ErrNotSupported }
func (*deviceHandle) WriteAt([]byte, int64) (int, error) { return 0, diskfs.ErrNotSupported }
func (d *deviceHandle) Stat(context.Context) (diskfs.Info, error) {
	return diskfs.Info{Type: diskfs.TypeCharacterDevice}, nil
}
func (*deviceHandle) Truncate(context.Context, uint64) error { return InvalidDevice }
func (*deviceHandle) Sync(context.Context) error             { return nil }
func (*deviceHandle) Close() error                           { return nil }

func (f *Files) OpenDevice(kind Device, mode byte) (byte, error) {
	if f.closed {
		return 255, NotOpen
	}
	if mode&^7 != 0 || kind < Console || kind > Null {
		return 255, InvalidSubfunction
	}
	h, id, err := f.available()
	if err != nil {
		return 255, err
	}
	f.adopt(h, id, &deviceHandle{kind: kind}, 0, mode, diskfs.Info{})
	o := objectOffset(id)
	f.put(o+14, 0x80|byte(kind))
	f.put(o+15, 0x20)
	return h, nil
}

func (f *Files) InitStandard() error {
	for _, s := range []struct {
		kind Device
		mode byte
	}{{Console, 5}, {Console, 6}, {Console, 4}, {Auxiliary, 4}, {Printer, 6}} {
		if _, err := f.OpenDevice(s.kind, s.mode); err != nil {
			return err
		}
	}
	return nil
}

// Endpoint reports whether the caller needs to perform live console I/O.
func (f *Files) Endpoint(h byte, write bool) (Device, error) {
	o, handle, err := f.object(h)
	if err != nil {
		return 0, err
	}
	mode := byte(2)
	if write {
		mode = 1
	}
	if f.get(o+12)&mode != 0 {
		return 0, AccessViolation
	}
	if device, ok := handle.(*deviceHandle); ok {
		return device.kind, nil
	}
	return 0, nil
}

func (f *Files) HandleDevice(h byte) (Device, error) {
	_, handle, err := f.object(h)
	if d, ok := handle.(*deviceHandle); ok {
		return d.kind, nil
	}
	return 0, err
}

// HandleDrive reports the physical drive for critical disk errors.
func (f *Files) HandleDrive(h byte) (byte, error) {
	o, handle, err := f.object(h)
	if err != nil {
		return 0, err
	}
	if _, device := handle.(*deviceHandle); device {
		return 0, InvalidDevice
	}
	return byte(f.physicalDrive(o)), nil
}

func (f *Files) physicalDrive(o int) int { return int(f.get(o+14) & 0x0f) }

func (f *Files) DeviceASCII(h byte) bool {
	o, handle, err := f.object(h)
	_, device := handle.(*deviceHandle)
	return err == nil && device && f.get(o+15)&0x20 != 0
}

func (f *Files) SetDeviceEOF(h byte, end bool) {
	o, handle, err := f.object(h)
	if _, device := handle.(*deviceHandle); err == nil && device {
		flags := f.get(o+15) &^ 0x40
		if end {
			flags |= 0x40
		}
		f.put(o+15, flags)
	}
}

// IOControl handles the file and device state. Live console readiness and
// screen dimensions are supplied by the caller on the machine lane.
func (f *Files) IOControl(ctx context.Context, h, operation byte, value uint16, ready bool, dimensions uint16) (uint16, error) {
	o, handle, err := f.object(h)
	if err != nil {
		return 0, err
	}
	if operation > 4 {
		return 0, InvalidSubfunction
	}
	if d, ok := handle.(*deviceHandle); ok {
		switch operation {
		case 0:
			flags := uint16(0x80 | f.get(o+15)&0x60)
			if d.kind == Console {
				flags |= 3
			}
			return flags, nil
		case 1:
			f.put(o+15, f.get(o+15)&^0x60|byte(value)&0x20)
			return value, nil
		case 2:
			if d.kind == Console && ready {
				return 255, nil
			}
		case 3:
			return 255, nil
		case 4:
			if d.kind == Console {
				return dimensions, nil
			}
		}
		return 0, nil
	}
	switch operation {
	case 0, 2:
		info, err := handle.Stat(ctx)
		if err != nil {
			return 0, err
		}
		end := f.load(o+8, 4) >= info.Size
		if operation == 2 {
			if end {
				return 0, nil
			}
			return 255, nil
		}
		flags := uint16(f.get(o+14) >> 4)
		if end {
			flags |= 64
		}
		return flags, nil
	case 1:
		return 0, InvalidDevice
	case 3:
		return 255, nil
	default:
		return 0, nil
	}
}
