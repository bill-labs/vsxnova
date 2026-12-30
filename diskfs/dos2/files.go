// SPDX-License-Identifier: GPL-3.0-or-later
// Package dos2 implements file/process services and explicit MSX-DOS2 ABIs.
// It does not install a DOS kernel or advertise a DOS version.
package dos2

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"go.one-one.info/dos83"
	"go.one-one.info/oem"
	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	sn "go.one-one.info/sn-go"
)

// Status contains only documented DOS errors. Backend failures remain errors
// for the future syscall/error-handler adapter; they are not guessed codes.
type Status byte

const (
	NoRAM              Status = 0xde
	InvalidDrive       Status = 0xdb
	InvalidFilename    Status = 0xda
	NoFile             Status = 0xd7
	ReadOnly           Status = 0xd1
	InvalidAttributes  Status = 0xcf
	SystemExists       Status = 0xcd
	DirectoryExists    Status = 0xcc
	FileExists         Status = 0xcb
	FileOpen           Status = 0xca
	TransferAbove64K   Status = 0xc9
	EndOfFile          Status = 0xc7
	AccessViolation    Status = 0xc6
	InvalidProcess     Status = 0xc5
	NoHandles          Status = 0xc4
	InvalidHandle      Status = 0xc3
	NotOpen            Status = 0xc2
	InvalidDevice      Status = 0xc1
	InvalidEnvironment Status = 0xc0
	EnvironmentTooLong Status = 0xbf
	InvalidDate        Status = 0xbe
	InvalidTime        Status = 0xbd
	InvalidSubfunction Status = 0xb8
)

func (s Status) Error() string { return fmt.Sprintf("MSX-DOS2 error %02X", byte(s)) }

const (
	HandleCount   = 63
	objectCount   = 112 // active and suspended processes share this pool
	handleSize    = 2   // object index+1, inheritable bit
	objectSize    = 16  // token64, position32, access, dirty, drives, readonly
	headerSize    = 8   // monotonically increasing capability token
	StateSize     = headerSize + HandleCount*handleSize + objectCount*objectSize
	wholePathSize = 64
)

// Memory contains the handle table and positions in the caller's DOS kernel
// workspace. DOS file services execute serially and own only host capabilities.
type Memory interface {
	LoadByte(uint16) byte
	StoreByte(uint16, byte)
}

type Files struct {
	fs          *dosfs.Files
	ram         Memory
	base        uint16
	caps        map[uint64]diskfs.Handle
	names       map[uint64]string // DOS aliases for retained regular objects
	dirs        []directory
	current     dosfs.Directories
	codec       *oem.Codec
	gen         *dos83.Generator
	closed      bool
	opens       *dosfs.OpenSet
	environment *Environment
	process     *processLayout
}

func New(files *dosfs.Files, memory Memory, base uint16, current dosfs.Directories) (*Files, error) {
	if files == nil || memory == nil || current == nil || base < 0xc000 || int(base)+StateSize+wholePathSize > 0x10000 {
		return nil, diskfs.ErrInvalidArgument
	}
	codec, err := oem.Lookup(files.Codepage())
	if err != nil {
		return nil, err
	}
	gen, err := dos83.New(files.Codepage())
	if err != nil {
		return nil, err
	}
	f := &Files{fs: files, ram: memory, base: base, caps: make(map[uint64]diskfs.Handle), names: make(map[uint64]string),
		current: current, codec: codec, gen: gen}
	var seed [8]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return nil, err
	}
	for i := 0; i < StateSize+wholePathSize; i++ {
		f.put(i, 0)
	}
	for i, b := range seed {
		f.put(i, b)
	}
	f.opens, err = files.RegisterOpens(func(visit func(uint64, diskfs.Handle) bool) {
		for token, handle := range f.caps {
			switch handle.(type) {
			case *deviceHandle:
				continue
			}
			if !visit(token, handle) {
				return
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (f *Files) get(offset int) byte    { return f.ram.LoadByte(f.base + uint16(offset)) }
func (f *Files) put(offset int, b byte) { f.ram.StoreByte(f.base+uint16(offset), b) }
func (f *Files) load(offset, n int) uint64 {
	var v uint64
	for i := 0; i < n; i++ {
		v |= uint64(f.get(offset+i)) << uint(8*i)
	}
	return v
}
func (f *Files) store(offset, n int, v uint64) {
	for i := 0; i < n; i++ {
		f.put(offset+i, byte(v>>uint(8*i)))
	}
}
func (f *Files) nextToken() uint64 {
	for {
		v := f.load(0, 8) + 1
		if v == 0 {
			v = 1
		}
		f.store(0, 8, v)
		if f.caps[v] != nil {
			continue
		}
		used := false
		for _, d := range f.dirs {
			if d.token == v {
				used = true
				break
			}
		}
		if !used {
			return v
		}
	}
}
func handleOffset(h byte) int { return headerSize + int(h)*handleSize }
func objectOffset(index byte) int {
	return headerSize + HandleCount*handleSize + int(index-1)*objectSize
}

func (f *Files) available() (byte, byte, error) {
	if f.closed {
		return 0, 0, NotOpen
	}
	h, err := f.freeHandle()
	if err != nil {
		return 0, 0, err
	}
	used, err := f.usedObjects()
	if err != nil {
		return 0, 0, err
	}
	if len(f.caps) >= objectCount {
		return 0, 0, NoRAM
	}
	for i := 1; i <= objectCount; i++ {
		if !used[i] {
			return h, byte(i), nil
		}
	}
	return 0, 0, NoRAM
}

func (f *Files) object(h byte) (int, diskfs.Handle, error) {
	if h >= HandleCount {
		return 0, nil, InvalidHandle
	}
	if f.closed {
		return 0, nil, NotOpen
	}
	id := f.get(handleOffset(h))
	if id == 0 || int(id) > objectCount {
		return 0, nil, NotOpen
	}
	o := objectOffset(id)
	if f.get(o+12)&deadObject != 0 {
		return o, nil, DeadHandle
	}
	cap := f.caps[f.load(o, 8)]
	if cap == nil {
		return 0, nil, NotOpen
	}
	if device, ok := cap.(*deviceHandle); ok && f.get(o+14) != 0x80|byte(device.kind) {
		return 0, nil, diskfs.ErrCorrupt
	}
	return o, cap, nil
}

// Open is the disk-file part of 43h. Paths are already resolved absolute DOS
// aliases; devices, ASCIIZ parsing and standard handles belong to the adapter.
func (f *Files) Open(ctx context.Context, drive int, name string, mode byte) (byte, error) {
	return f.open(ctx, drive, name, mode, true)
}

func (f *Files) open(ctx context.Context, drive int, name string, mode byte, allowProtected bool) (byte, error) {
	if mode&^7 != 0 {
		return 255, InvalidSubfunction
	}
	if !f.fs.Available(drive) {
		return 255, InvalidDrive
	}
	h, id, err := f.available()
	if err != nil {
		return 255, err
	}
	info, err := f.fs.Stat(ctx, drive, name)
	if err != nil {
		return 255, err
	}
	if info.IsDir() {
		return 255, DirectoryExists
	}
	if info.Type&diskfs.TypeRegular == 0 {
		return 255, diskfs.ErrNotSupported
	}
	flags := diskfs.OpenRead
	readonly := info.Attributes&diskfs.AttributeReadOnly != 0
	if mode&1 == 0 && !readonly {
		flags |= diskfs.OpenWrite
	}
	cap, err := f.fs.Open(ctx, drive, name, diskfs.OpenOptions{Flags: flags})
	if allowProtected && errors.Is(err, diskfs.ErrWriteProtected) {
		// DOS can open a protected file for an intended write. The
		// volume reports write protection when data actually changes.
		cap, err = f.fs.Open(ctx, drive, name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
	}
	if err != nil {
		return 255, err
	}
	// Metadata belongs to the opened object, including races with host renames.
	opened, err := cap.Stat(ctx)
	if err != nil {
		_ = cap.Close()
		return 255, err
	}
	if opened.Type&diskfs.TypeRegular == 0 {
		_ = cap.Close()
		return 255, diskfs.ErrNotSupported
	}
	if opened.Size > sn.MaxUint32 {
		_ = cap.Close()
		return 255, diskfs.ErrNotSupported
	}
	if readonly {
		opened.Attributes |= diskfs.AttributeReadOnly
	}
	f.adopt(h, id, cap, drive, mode, opened)
	f.names[f.load(objectOffset(id), 8)] = name
	return h, nil
}

func (f *Files) adopt(h, id byte, cap diskfs.Handle, drive int, mode byte, info diskfs.Info) byte {
	token := f.nextToken()
	o := objectOffset(id)
	for i := 0; i < objectSize; i++ {
		f.put(o+i, 0)
	}
	f.store(o, 8, token)
	f.put(o+12, mode&3)
	// The high nibble is the logical letter reported to the guest. The
	// low nibble pins file operations to the originally opened volume.
	f.put(o+14, byte(drive)<<4|byte(f.fs.PhysicalDrive(drive)))
	if info.Attributes&diskfs.AttributeReadOnly != 0 {
		f.put(o+15, 1)
	}
	f.caps[token] = cap
	f.put(handleOffset(h), id)
	f.put(handleOffset(h)+1, mode&4)
	return h
}

func (f *Files) Dup(h byte) (byte, error) {
	if err := f.ValidateHandle(h); err != nil {
		return 255, err
	}
	n, err := f.freeHandle()
	if err != nil {
		return 255, err
	}
	f.put(handleOffset(n), f.get(handleOffset(h)))
	f.put(handleOffset(n)+1, f.get(handleOffset(h)+1))
	return n, nil
}

func (f *Files) Ensure(ctx context.Context, h byte) error {
	o, cap, err := f.object(h)
	if err != nil {
		return err
	}
	if err := cap.Sync(ctx); err != nil {
		return err
	}
	f.put(o+13, 0)
	return nil
}

func (f *Files) CloseHandle(ctx context.Context, h byte) error {
	return f.closeHandle(ctx, h, nil)
}

func (f *Files) CloseHandleAt(ctx context.Context, h byte, when time.Time) error {
	return f.closeHandle(ctx, h, &when)
}

func (f *Files) closeHandle(ctx context.Context, h byte, when *time.Time) error {
	o, cap, err := f.object(h)
	if err == DeadHandle {
		return f.closeDead(h, o)
	}
	if err != nil {
		return err
	}
	if _, err := f.usedObjects(); err != nil {
		return err
	}
	if when == nil {
		err = f.Ensure(ctx, h)
	} else {
		err = f.EnsureAt(ctx, h, *when)
	}
	if errors.Is(err, diskfs.ErrMediaChanged) {
		err = nil // The image was synchronized before invalidating this handle.
	}
	id := f.get(handleOffset(h))
	f.put(handleOffset(h), 0)
	f.put(handleOffset(h)+1, 0)
	used, refErr := f.usedObjects()
	if refErr != nil {
		return errors.Join(err, refErr)
	}
	if used[id] {
		return err
	}
	token := f.load(o, 8)
	delete(f.caps, token)
	delete(f.names, token)
	for i := 0; i < objectSize; i++ {
		f.put(o+i, 0)
	}
	return errors.Join(err, cap.Close())
}

// ValidateHandle checks the table entry for DUP and zero-length transfers.
// A dead copy still has a number, but no file capability.
func (f *Files) ValidateHandle(h byte) error {
	_, _, err := f.object(h)
	if err == DeadHandle {
		return nil
	}
	return err
}

func (f *Files) Read(ctx context.Context, h byte, p []byte) (int, error) {
	return f.read(ctx, h, p, true)
}

// PeekByte checks redirected character input without moving the shared cursor.
func (f *Files) PeekByte(ctx context.Context, h byte) (byte, error) {
	var data [1]byte
	_, err := f.read(ctx, h, data[:], false)
	return data[0], err
}

func (f *Files) read(ctx context.Context, h byte, p []byte, advance bool) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, f.ValidateHandle(h)
	}
	o, cap, err := f.object(h)
	if err != nil {
		return 0, err
	}
	if f.get(o+12)&2 != 0 {
		return 0, AccessViolation
	}
	pos := f.load(o+8, 4)
	if device, ok := cap.(*deviceHandle); ok {
		if device.kind == Null && !f.DeviceASCII(h) {
			for i := range p {
				p[i] = 26
			}
			if advance {
				f.SetDeviceEOF(h, false)
				f.store(o+8, 4, uint64(uint32(pos)+uint32(len(p))))
			}
			return len(p), nil
		}
		if advance {
			f.SetDeviceEOF(h, true)
		}
		return 0, EndOfFile
	}
	// A partial last read succeeds. The next read reports EOF.
	if uint64(len(p)) > sn.MaxUint32-pos {
		p = p[:int(sn.MaxUint32-pos)]
		if len(p) == 0 {
			return 0, EndOfFile
		}
	}
	n, err := cap.ReadAt(p, int64(pos))
	if n < 0 || n > len(p) {
		return 0, diskfs.ErrCorrupt
	}
	if advance {
		f.store(o+8, 4, uint64(uint32(pos)+uint32(n)))
	}
	if errors.Is(err, io.EOF) {
		if n > 0 {
			return n, nil
		}
		return 0, EndOfFile
	}
	if err == nil && n == 0 {
		return 0, EndOfFile
	}
	return n, err
}

// Write returns the accepted byte count. Disk-file bytes remain literal.
func (f *Files) Write(ctx context.Context, h byte, p []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, f.ValidateHandle(h)
	}
	o, cap, err := f.object(h)
	if err != nil {
		return 0, err
	}
	if f.get(o+12)&1 != 0 {
		return 0, AccessViolation
	}
	_, device := cap.(*deviceHandle)
	if !device && f.get(o+15) != 0 {
		return 0, ReadOnly
	}
	pos := f.load(o+8, 4)
	if !device && uint64(len(p)) > sn.MaxUint32-pos {
		return 0, DiskFull // the admitted file would exceed this profile's size limit
	}
	if device {
		f.store(o+8, 4, uint64(uint32(pos)+uint32(len(p))))
		return len(p), nil
	}
	n, err := cap.WriteAt(p, int64(pos))
	if n < 0 || n > len(p) {
		return 0, diskfs.ErrCorrupt
	}
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	f.store(o+8, 4, uint64(uint32(pos)+uint32(n)))
	if n > 0 {
		f.put(o+13, 1)
	}
	return n, err
}

func (f *Files) Seek(ctx context.Context, h byte, method byte, offset int32) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	o, cap, err := f.object(h)
	if err != nil {
		return 0, err
	}
	_, device := cap.(*deviceHandle)
	var base uint64
	switch method {
	case 0:
	case 1:
		base = f.load(o+8, 4)
	case 2, 3:
		if !device {
			info, e := cap.Stat(ctx)
			if e != nil {
				return 0, e
			}
			base = info.Size
		}
	default:
		return 0, InvalidSubfunction
	}
	if base > sn.MaxUint32 {
		return 0, diskfs.ErrNotSupported
	}
	// The public position is an unsigned 32-bit word and the displacement is
	// signed. Original-DOS2 witnesses cover underflow and overflow in all three
	// origins; SEEK changes only this shared record, never a huge host file.
	pos := uint32(base) + uint32(offset)
	f.store(o+8, 4, uint64(pos))
	return pos, nil
}

// Close closes every capability, even if an earlier close reported an error.
func (f *Files) Close(ctx context.Context, when time.Time) error {
	if f.closed {
		return nil
	}
	var result error
	if f.process != nil {
		plan, err := f.prepareJoin(0, 0, nil)
		if err == nil {
			err = f.finishJoin(ctx, plan, when, false)
		}
		result = err
	}
	for h := range HandleCount {
		if f.get(handleOffset(byte(h))) != 0 {
			result = errors.Join(result, f.CloseHandleAt(ctx, byte(h), when))
		}
	}
	for token, handle := range f.caps {
		result = errors.Join(result, handle.Close())
		delete(f.caps, token)
		delete(f.names, token)
	}
	f.dirs = nil
	f.opens.Release()
	f.closed = true
	return result
}

// These helpers serialize our private FIB token/cursor, never native RAM dumps.
func tokenIn(p []byte) uint64 { return binary.LittleEndian.Uint64(p) }

// ReadBounded uses the actual remaining file length before changing position
// when the caller's declared size exceeds its writable guest buffer.
func (f *Files) ReadBounded(ctx context.Context, h byte, p []byte, size int) (int, error) {
	if size > len(p) {
		o, cap, err := f.object(h)
		if err != nil {
			return 0, err
		}
		if _, device := cap.(*deviceHandle); device {
			return 0, TransferAbove64K
		}
		if f.get(o+12)&2 != 0 {
			return 0, AccessViolation
		}
		info, err := cap.Stat(ctx)
		if err != nil {
			return 0, err
		}
		position := f.load(o+8, 4)
		if info.Size <= position {
			return 0, EndOfFile
		}
		remaining := info.Size - position
		if remaining > uint64(len(p)) {
			return 0, TransferAbove64K
		}
		p = p[:int(remaining)]
	}
	return f.Read(ctx, h, p)
}
