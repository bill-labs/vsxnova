// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"context"
	"errors"
	"time"

	"go.one-one.info/emulation/diskfs"
)

const (
	ProcessLimit      = 32 // our bounded storage limit, not a native DOS2 promise
	processHeaderSize = 8
	processFrameSize  = 2 + HandleCount*handleSize // saved parent PID, marker, handles
	ProcessStateSize  = processHeaderSize + (ProcessLimit-1)*processFrameSize
)

type processLayout struct{ base uint16 }

func (f *Files) pget(i int) byte    { return f.ram.LoadByte(f.process.base + uint16(i)) }
func (f *Files) pput(i int, b byte) { f.ram.StoreByte(f.process.base+uint16(i), b) }
func frameOffset(level int) int     { return processHeaderSize + level*processFrameSize }

// EnableProcesses binds a disjoint caller-reserved span. The original state
// keeps the active handle table and one common object pool. Saved frames hold
// suspended parents' handle tables, never copies of open-object state.
func (f *Files) EnableProcesses(base uint16) error {
	if f.closed {
		return NotOpen
	}
	if f.process != nil {
		return diskfs.ErrInvalidArgument
	}
	end := int(base) + ProcessStateSize
	if base < 0xc000 || end > 0x10000 ||
		int(base) < int(f.base)+StateSize+wholePathSize && int(f.base) < end ||
		f.environment != nil && int(base) < int(f.environment.base)+f.environment.size && int(f.environment.base) < end {
		return diskfs.ErrInvalidArgument
	}
	f.process = &processLayout{base: base}
	for i := 0; i < ProcessStateSize; i++ {
		f.pput(i, 0)
	}
	f.pput(0, 1) // root PID
	f.pput(2, 1) // allocation cursor, authoritative in RAM
	f.pput(6, 0xa5)
	f.pput(7, 1)
	return nil
}

func (f *Files) processState() (byte, int, error) {
	if f.closed {
		return 0, 0, NotOpen
	}
	if f.process == nil {
		return 0, 0, diskfs.ErrNotSupported
	}
	pid, depth := f.pget(0), int(f.pget(1))
	if pid == 0 || depth >= ProcessLimit || f.pget(6) != 0xa5 || f.pget(7) != 1 {
		return 0, 0, diskfs.ErrCorrupt
	}
	var seen [256]bool
	seen[pid] = true
	for i := 0; i < depth; i++ {
		o := frameOffset(i)
		parent := f.pget(o)
		if parent == 0 || seen[parent] || f.pget(o+1) != 1 {
			return 0, 0, diskfs.ErrCorrupt
		}
		seen[parent] = true
	}
	return pid, depth, nil
}

func (f *Files) CurrentProcess() (byte, error) { pid, _, err := f.processState(); return pid, err }

func (f *Files) freeHandle() (byte, error) {
	if f.closed {
		return 0, NotOpen
	}
	for i := 0; i < HandleCount; i++ {
		if f.get(handleOffset(byte(i))) == 0 {
			return byte(i), nil
		}
	}
	return 0, NoHandles
}

// usedObjects derives references from the active table and every saved parent.
// There is no Go reference count and no copied persistent process state.
func (f *Files) usedObjects() ([objectCount + 1]bool, error) {
	var used [objectCount + 1]bool
	for i := 0; i < HandleCount; i++ {
		id := f.get(handleOffset(byte(i)))
		if id > objectCount && f.process != nil {
			return used, diskfs.ErrCorrupt
		}
		if id <= objectCount {
			used[id] = true
		}
	}
	if f.process != nil {
		_, depth, err := f.processState()
		if err != nil {
			return used, err
		}
		for i := 0; i < depth; i++ {
			for h := 0; h < HandleCount; h++ {
				id := f.pget(frameOffset(i) + 2 + h*handleSize)
				if id > objectCount {
					return used, diskfs.ErrCorrupt
				}
				used[id] = true
			}
		}
	}
	return used, nil
}

func (f *Files) validProcessHandles(depth int) error {
	check := func(id byte) bool {
		if id == 0 {
			return true
		}
		return id <= objectCount && (f.get(objectOffset(id)+12)&deadObject != 0 || f.caps[f.load(objectOffset(id), 8)] != nil)
	}
	for h := 0; h < HandleCount; h++ {
		if !check(f.get(handleOffset(byte(h)))) {
			return diskfs.ErrCorrupt
		}
	}
	for i := 0; i < depth; i++ {
		for h := 0; h < HandleCount; h++ {
			if !check(f.pget(frameOffset(i) + 2 + h*handleSize)) {
				return diskfs.ErrCorrupt
			}
		}
	}
	return nil
}

// Fork implements the handle-table part of 60h. It returns the parent PID,
// leaves the child current, and does not load code or change Z80 execution.
func (f *Files) Fork() (byte, error) {
	pid, depth, err := f.processState()
	if err != nil {
		return 0, err
	}
	if depth == ProcessLimit-1 {
		return 0, NoRAM
	}
	if err = f.validProcessHandles(depth); err != nil {
		return 0, err
	}
	next := f.pget(2)
	for {
		next++
		if next == 0 {
			next = 1
		}
		busy := next == pid
		for i := 0; i < depth; i++ {
			busy = busy || next == f.pget(frameOffset(i))
		}
		if !busy {
			break
		}
	}
	o := frameOffset(depth)
	f.pput(o, pid)
	f.pput(o+1, 1)
	for h := 0; h < HandleCount; h++ {
		a := handleOffset(byte(h))
		b := f.get(a)
		flags := f.get(a + 1)
		f.pput(o+2+h*handleSize, b)
		f.pput(o+3+h*handleSize, flags)
		if flags&4 == 0 {
			f.put(a, 0)
			f.put(a+1, 0)
		}
	}
	f.pput(0, next)
	f.pput(1, byte(depth+1))
	f.pput(2, next)
	f.pput(3, 0)
	f.pput(4, 0)
	return pid, nil
}

// RecordTermination records codes only. CPU return/abort dispatch is separate.
func (f *Files) RecordTermination(primary, secondary byte) error {
	if _, _, err := f.processState(); err != nil {
		return err
	}
	f.pput(3, primary)
	f.pput(4, secondary)
	return nil
}

// JoinAt restores the parent table and closes the abandoned capabilities.
// release is called on the machine lane for each departing process identity.
func (f *Files) JoinAt(ctx context.Context, parent byte, when time.Time, release func(byte)) (byte, byte, error) {
	return f.JoinWithinAt(ctx, parent, 0, when, release)
}

// PrepareJoinAt restores the parent on the machine lane. The returned work
// synchronizes and closes the capabilities before the parent can issue I/O.
func (f *Files) PrepareJoinAt(parent byte, when time.Time, release func(byte)) (func(context.Context) error, error) {
	plan, err := f.prepareJoin(parent, 0, release)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error { return f.finishJoin(ctx, plan, when, true) }, nil
}

// JoinWithinAt limits a guest JOIN to the process started by its launcher.
// JOIN 0 resets that process and its descendants while the launcher retains
// its saved descriptor table. Boundary zero means there is no launcher frame.
func (f *Files) JoinWithinAt(ctx context.Context, parent, boundary byte, when time.Time, release func(byte)) (byte, byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	plan, err := f.prepareJoin(parent, boundary, release)
	if err != nil {
		return 0, 0, err
	}
	return plan.primary, plan.secondary, f.finishJoin(ctx, plan, when, true)
}

type retiredProcessObject struct {
	cap    diskfs.Handle
	record [objectSize]byte
}
type sharedProcessObject struct {
	cap    diskfs.Handle
	offset int
}
type joinPlan struct {
	primary, secondary byte
	root               bool
	outgoing           []retiredProcessObject
	remaining          []sharedProcessObject
}

// checkJoin is read-only and belongs to the machine lane when mapper guards
// are live. Invalid targets must not consult the clock or partially detach.
func (f *Files) checkJoin(parent byte) (depth, target int, err error) {
	_, depth, err = f.processState()
	if err != nil {
		return 0, 0, err
	}
	if err = f.validProcessHandles(depth); err != nil {
		return 0, 0, err
	}
	target = -1
	if parent != 0 {
		for i := 0; i < depth; i++ {
			if f.pget(frameOffset(i)) == parent {
				target = i
				break
			}
		}
		if target < 0 {
			return 0, 0, InvalidProcess
		}
	}
	return depth, target, nil
}

// prepareJoin commits process/mapper ownership on the machine lane. It never
// invokes a host file; IRQs and later abort handling see the new owner already.
func (f *Files) prepareJoin(parent, boundary byte, release func(byte)) (*joinPlan, error) {
	depth, target, err := f.checkJoin(parent)
	if err != nil {
		return nil, err
	}
	current := f.pget(0)
	reset := parent == 0
	floor := 0
	if boundary != 0 {
		for floor < depth && f.pget(frameOffset(floor)) != boundary {
			floor++
		}
		if floor == depth && current != boundary || !reset && target < floor {
			return nil, InvalidProcess
		}
	}
	if reset {
		target = floor
		parent = boundary
		if parent == 0 {
			parent = 1
		}
	}
	firstDiscard := target + 1
	if reset {
		firstDiscard = target
	}
	primary, secondary := f.pget(3), f.pget(4)
	var removed [256]bool
	removed[current] = true
	for i := firstDiscard; i < depth; i++ {
		removed[f.pget(frameOffset(i))] = true
	}
	var closing [objectCount + 1]bool
	for h := 0; h < HandleCount; h++ {
		closing[f.get(handleOffset(byte(h)))] = true
	}
	for i := firstDiscard; i < depth; i++ {
		for h := 0; h < HandleCount; h++ {
			closing[f.pget(frameOffset(i)+2+h*handleSize)] = true
		}
	}
	for h := 0; h < HandleCount; h++ {
		a := handleOffset(byte(h))
		f.put(a, 0)
		f.put(a+1, 0)
		if !reset {
			f.put(a, f.pget(frameOffset(target)+2+h*handleSize))
			f.put(a+1, f.pget(frameOffset(target)+3+h*handleSize))
		}
	}
	f.pput(0, parent)
	f.pput(1, byte(target))
	for i := target; i < depth; i++ {
		for j := 0; j < processFrameSize; j++ {
			f.pput(frameOffset(i)+j, 0)
		}
	}
	if release != nil {
		for pid, discarded := range removed {
			if discarded {
				release(byte(pid))
			}
		}
	}
	used, _ := f.usedObjects() // structure was validated, then written canonically
	plan := &joinPlan{primary: primary, secondary: secondary, root: reset}
	for token, cap := range f.caps {
		keep := false
		var record [objectSize]byte
		for id := 1; id <= objectCount; id++ {
			o := objectOffset(byte(id))
			if f.load(o, 8) != token {
				continue
			}
			if used[id] {
				keep = true
				if closing[id] {
					plan.remaining = append(plan.remaining, sharedProcessObject{cap, o})
				}
				continue
			}
			for j := 0; j < objectSize; j++ {
				record[j] = f.get(o + j)
				f.put(o+j, 0)
			}
		}
		if !keep {
			plan.outgoing = append(plan.outgoing, retiredProcessObject{cap, record})
			delete(f.caps, token)
			delete(f.names, token)
		}
	}
	return plan, nil
}

// finishJoin publishes dirty metadata and closes the discarded handles.
func (f *Files) finishJoin(ctx context.Context, plan *joinPlan, when time.Time, resetHandles bool) error {
	var result error
	for _, r := range plan.remaining {
		var err error
		if !when.IsZero() && f.get(r.offset+13) != 0 {
			err = writeMetadata(ctx, r.cap, when)
		}
		err = errors.Join(err, r.cap.Sync(ctx))
		if err == nil {
			f.put(r.offset+13, 0)
		}
		result = errors.Join(result, err)
	}
	for _, r := range plan.outgoing {
		if !when.IsZero() && r.record[13] != 0 {
			result = errors.Join(result, writeMetadata(ctx, r.cap, when))
		}
		result = errors.Join(result, r.cap.Sync(ctx), r.cap.Close())
	}
	if plan.root && resetHandles && result == nil {
		result = f.InitStandard()
	}
	return result
}
