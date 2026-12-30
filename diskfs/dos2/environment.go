// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"bytes"
	"slices"

	"go.one-one.info/oem"

	"go.one-one.info/emulation/diskfs"
)

const (
	EnvironmentHeaderSize = 8
	EnvironmentMaxSize    = 16384 // our explicit caller storage budget, not native allocation
	EnvironmentMaxString  = 254   // original 2.20 validator includes NUL in its 255-byte limit
)

// Environment borrows one canonical table in DOS kernel RAM. The shell and
// guest file services can share it while their calls are serialized.
type Environment struct {
	ram   Memory
	codec *oem.Codec
	base  uint16
	size  int
}

// NewEnvironment initializes a zeroed span or validates its existing table.
func NewEnvironment(ram Memory, base uint16, size int, codec *oem.Codec) (*Environment, error) {
	if ram == nil || codec == nil || base < 0xc000 || size < EnvironmentHeaderSize ||
		size > EnvironmentMaxSize || int(base)+size > 0x10000 {
		return nil, diskfs.ErrInvalidArgument
	}
	e := &Environment{ram: ram, codec: codec, base: base, size: size}
	for i := 0; i < size; i++ {
		if e.eget(i) != 0 {
			if _, err := e.environmentState(); err != nil {
				return nil, err
			}
			return e, nil
		}
	}
	e.eput(0, 'E')
	e.eput(1, 'V')
	e.eput(2, 1)
	return e, nil
}

// BindEnvironment borrows canonical environment storage across Files lifetimes.
func (f *Files) BindEnvironment(base uint16, size int) error {
	if f.closed {
		return NotOpen
	}
	if f.environment != nil {
		return diskfs.ErrBusy
	}
	start, end := int(base), int(base)+size
	if int(f.base) < end && start < int(f.base)+StateSize+wholePathSize {
		return diskfs.ErrInvalidArgument
	}
	env, err := NewEnvironment(f.ram, base, size, f.codec)
	if err == nil {
		f.environment = env
	}
	return err
}

func (f *Files) environmentReady() error {
	if f.closed {
		return NotOpen
	}
	if f.environment == nil {
		return diskfs.ErrNotSupported
	}
	return nil
}

func (f *Files) GetEnvironment(name, buffer []byte) (int, error) {
	if err := f.environmentReady(); err != nil {
		return 0, err
	}
	return f.environment.GetEnvironment(name, buffer)
}

func (f *Files) FindEnvironment(index uint16, buffer []byte) (int, error) {
	if err := f.environmentReady(); err != nil {
		return 0, err
	}
	return f.environment.FindEnvironment(index, buffer)
}

func (f *Files) SetEnvironment(name, value []byte) error {
	if err := f.environmentReady(); err != nil {
		return err
	}
	return f.environment.SetEnvironment(name, value)
}

func (f *Files) SetEnvironmentItems(names, values [][]byte) error {
	if err := f.environmentReady(); err != nil {
		return err
	}
	return f.environment.SetEnvironmentItems(names, values)
}

func (f *Files) SetProgramEnvironment(program, parameters []byte) error {
	if err := f.environmentReady(); err != nil {
		return err
	}
	return f.environment.SetProgramEnvironment(program, parameters)
}

type EnvironmentEntry struct{ Name, Value string }

// ReplaceEntries validates the replacement before changing the guest table.
func (e *Environment) ReplaceEntries(entries []EnvironmentEntry) error {
	current, err := e.Entries()
	if err != nil {
		return err
	}
	names := make([][]byte, 0, len(entries)+len(current))
	values := make([][]byte, 0, cap(names))
	kept := make(map[string]bool, len(entries))
	for _, entry := range slices.Backward(entries) {
		name, err := e.codec.Encode([]byte(entry.Name))
		if err != nil {
			return err
		}
		key, length, err := e.environmentName(name)
		if err != nil {
			return err
		}
		canonical := string(key[:length])
		if length == 0 || kept[canonical] {
			return InvalidEnvironment
		}
		value, err := e.codec.Encode([]byte(entry.Value))
		if err != nil {
			return err
		}
		names, values = append(names, name), append(values, value)
		kept[canonical] = true
	}
	for _, entry := range current {
		name, err := e.codec.Encode([]byte(entry.Name))
		if err != nil {
			return err
		}
		if !kept[string(name)] {
			names, values = append(names, name), append(values, nil)
		}
	}
	return e.SetEnvironmentItems(names, values)
}

// Entries snapshots the table as decoded text for shell listings.
func (e *Environment) Entries() ([]EnvironmentEntry, error) {
	used, err := e.environmentState()
	if err != nil {
		return nil, err
	}
	var entries []EnvironmentEntry
	var buffer [EnvironmentMaxString]byte
	decode := func(at, length int) (string, error) {
		for i := range length {
			buffer[i] = e.eget(at + i)
		}
		value, err := e.codec.Decode(buffer[:length])
		return string(value), err
	}
	for p := EnvironmentHeaderSize; p < EnvironmentHeaderSize+used; {
		nameLen, valueLen := int(e.eget(p)), int(e.eget(p+1))
		name, err := decode(p+2, nameLen)
		if err != nil {
			return nil, err
		}
		value, err := decode(p+2+nameLen, valueLen)
		if err != nil {
			return nil, err
		}
		entries = append(entries, EnvironmentEntry{Name: name, Value: value})
		p += 2 + nameLen + valueLen
	}
	return entries, nil
}

func (e *Environment) Lookup(name string) (string, error) {
	key, err := e.codec.Encode([]byte(name))
	if err != nil {
		return "", err
	}
	var buffer [EnvironmentMaxString + 1]byte
	n, err := e.GetEnvironment(key, buffer[:])
	if err != nil {
		return "", err
	}
	value, err := e.codec.Decode(buffer[:n-1])
	return string(value), err
}

// Snapshot copies the environment table for lookups that outlive the caller's
// access to the DOS kernel workspace.
func (e *Environment) Snapshot() *Environment {
	ram := NewKernelMemory()
	for i := range e.size {
		ram.StoreByte(e.base+uint16(i), e.eget(i))
	}
	return &Environment{ram: ram, codec: e.codec, base: e.base, size: e.size}
}

func (e *Environment) Set(name, value string) error {
	apply, err := e.PrepareSet(name, value)
	if err == nil {
		apply()
	}
	return err
}

// PrepareSet validates an assignment before a caller commits external state.
// Apply the returned change before making other changes to this environment.
func (e *Environment) PrepareSet(name, value string) (apply func(), err error) {
	key, err := e.codec.Encode([]byte(name))
	if err != nil {
		return nil, err
	}
	data, err := e.codec.Encode([]byte(value))
	if err != nil {
		return nil, err
	}
	change, err := e.environmentChange(key, data)
	if err != nil {
		return nil, err
	}
	if change.nameLen == 0 {
		return func() {}, nil
	}
	return e.prepareEnvironmentChange([]environmentChange{change})
}

func (e *Environment) eget(i int) byte    { return e.ram.LoadByte(e.base + uint16(i)) }
func (e *Environment) eput(i int, b byte) { e.ram.StoreByte(e.base+uint16(i), b) }

func (e *Environment) environmentByte(b byte, trail bool) (upper byte, nextTrail, valid bool) {
	if trail {
		return b, false, b != 0
	}
	if dos2LeadByte(e.codec.Codepage(), b) {
		return b, true, true
	}
	if b <= 0x20 || b == 0x7f || b == 0xff || bytes.IndexByte([]byte(":;.,=+\\<>|/\"[]"), b) >= 0 {
		return 0, false, false
	}
	upper, valid = upperCharacter(e.codec, b)
	return upper, false, valid
}

func (e *Environment) environmentName(name []byte) ([EnvironmentMaxString]byte, int, error) {
	var result [EnvironmentMaxString]byte
	var trail bool
	for i, b := range name {
		upper, nextTrail, ok := e.environmentByte(b, trail)
		if !ok {
			return result, 0, InvalidEnvironment
		}
		if i >= len(result) {
			return result, 0, EnvironmentTooLong
		}
		result[i], trail = upper, nextTrail
	}
	return result, len(name), nil
}

func (e *Environment) environmentEqual(a, b, n int) bool {
	for i := 0; i < n; i++ {
		if e.eget(a+i) != e.eget(b+i) {
			return false
		}
	}
	return true
}
func (e *Environment) environmentMatches(offset int, name []byte) bool {
	if int(e.eget(offset)) != len(name) {
		return false
	}
	for i, b := range name {
		if e.eget(offset+2+i) != b {
			return false
		}
	}
	return true
}

// Structural/canonical validation reads the list in RAM. No host string map,
// index, used-byte counter or process-local environment mirror is retained.
func (e *Environment) environmentState() (int, error) {
	used := int(e.eget(4)) | int(e.eget(5))<<8
	if e.eget(0) != 'E' || e.eget(1) != 'V' || e.eget(2) != 1 || e.eget(3) != 0 || e.eget(6) != 0 || e.eget(7) != 0 || used > e.size-EnvironmentHeaderSize {
		return 0, diskfs.ErrCorrupt
	}
	end := EnvironmentHeaderSize + used
	for p := EnvironmentHeaderSize; p < end; {
		if p+2 > end {
			return 0, diskfs.ErrCorrupt
		}
		n, v := int(e.eget(p)), int(e.eget(p+1))
		if n < 1 || n > EnvironmentMaxString || v < 1 || v > EnvironmentMaxString || p+2+n+v > end {
			return 0, diskfs.ErrCorrupt
		}
		var trail bool
		for i := 0; i < n; i++ {
			b := e.eget(p + 2 + i)
			upper, nextTrail, ok := e.environmentByte(b, trail)
			if !ok || b != upper {
				return 0, diskfs.ErrCorrupt
			}
			trail = nextTrail
		}
		for i := 0; i < v; i++ {
			if e.eget(p+2+n+i) == 0 {
				return 0, diskfs.ErrCorrupt
			}
		}
		for q := EnvironmentHeaderSize; q < p; {
			qn, qv := int(e.eget(q)), int(e.eget(q+1))
			if qn == n && e.environmentEqual(p+2, q+2, n) {
				return 0, diskfs.ErrCorrupt
			}
			q += 2 + qn + qv
		}
		p += 2 + n + v
	}
	return used, nil
}

// copyEnvironment writes exactly the actual prefix. A short buffer has no
// artificial NUL and reports ELONG, including a zero-sized missing-item read.
func (e *Environment) copyEnvironment(offset, length int, buffer []byte) (int, error) {
	n := min(length, len(buffer))
	var transfer [EnvironmentMaxString]byte // only this read's prefix, never persistent state
	for i := 0; i < n; i++ {
		transfer[i] = e.eget(offset + i)
	}
	copy(buffer, transfer[:n])
	if n == len(buffer) {
		return n, EnvironmentTooLong
	}
	buffer[n] = 0
	return n + 1, nil
}

// GetEnvironment is the byte-buffer core of 6Bh. Inputs are encoded payloads
// without a NUL. The returned count includes NUL on success, otherwise the
// actual truncated prefix. Unknown and empty names return an empty string.
func (e *Environment) GetEnvironment(name, buffer []byte) (int, error) {
	normal, n, err := e.environmentName(name)
	if err != nil {
		return 0, err
	}
	used, err := e.environmentState()
	if err != nil {
		return 0, err
	}
	for p := EnvironmentHeaderSize; p < EnvironmentHeaderSize+used; {
		nameLen, valueLen := int(e.eget(p)), int(e.eget(p+1))
		if e.environmentMatches(p, normal[:n]) {
			return e.copyEnvironment(p+2+nameLen, valueLen, buffer)
		}
		p += 2 + nameLen + valueLen
	}
	return e.copyEnvironment(0, 0, buffer)
}

// FindEnvironment is 6Dh's one-based enumeration and caller-sized buffer core.
// FENV uses B just like GENV; the original parameter list accidentally omits it.
func (e *Environment) FindEnvironment(index uint16, buffer []byte) (int, error) {
	used, err := e.environmentState()
	if err != nil {
		return 0, err
	}
	var current uint16
	for p := EnvironmentHeaderSize; p < EnvironmentHeaderSize+used; {
		n, v := int(e.eget(p)), int(e.eget(p+1))
		current++
		if current == index {
			return e.copyEnvironment(p+2, n, buffer)
		}
		p += 2 + n + v
	}
	return e.copyEnvironment(0, 0, buffer)
}

type environmentChange struct {
	name, value       [EnvironmentMaxString]byte // only the new invocation's input snapshot
	nameLen, valueLen int
}

func (e *Environment) environmentChange(name, value []byte) (environmentChange, error) {
	var change environmentChange
	var err error
	change.name, change.nameLen, err = e.environmentName(name)
	if err != nil || change.nameLen == 0 {
		return change, err
	}
	if len(value) > EnvironmentMaxString {
		return change, EnvironmentTooLong
	}
	if bytes.IndexByte(value, 0) >= 0 {
		return change, diskfs.ErrInvalidArgument
	}
	change.valueLen = copy(change.value[:], value)
	return change, nil
}

// SetEnvironment is 6Ch's core. Empty name is the original 2.20 no-op, not an
// item; empty value deletes. Capacity failure preserves the previous record.
func (e *Environment) SetEnvironment(name, value []byte) error {
	change, err := e.environmentChange(name, value)
	if err != nil || change.nameLen == 0 {
		return err
	}
	return e.changeEnvironment([]environmentChange{change})
}

// EnvironmentItemError names the item of a SetEnvironmentItems batch that
// could not be stored.
type EnvironmentItemError struct {
	Index int
	Err   error
}

func (e *EnvironmentItemError) Error() string { return e.Err.Error() }
func (e *EnvironmentItemError) Unwrap() error { return e.Err }

// SetEnvironmentItems sets several already DOS-encoded items as one RAM
// transaction: either every item is stored or none is. An invalid item fails
// with an *EnvironmentItemError naming its index; a capacity failure preserves
// every previous record. An empty value deletes its item, as in 6Ch.
func (e *Environment) SetEnvironmentItems(names, values [][]byte) error {
	if len(names) != len(values) {
		return diskfs.ErrInvalidArgument
	}
	changes := make([]environmentChange, 0, len(names))
	for i := range names {
		change, err := e.environmentChange(names[i], values[i])
		if err == nil && change.nameLen == 0 {
			err = diskfs.ErrInvalidArgument
		}
		if err != nil {
			return &EnvironmentItemError{Index: i, Err: err}
		}
		changes = append(changes, change)
	}
	return e.changeEnvironment(changes)
}

// SetProgramEnvironment prepares the loader-owned PROGRAM/PARAMETERS pair as
// one RAM transaction. Values are already DOS-encoded, not VFS paths or UTF-8.
// It does not load COM or write LOAD_FLAG; those are the future loader's job.
func (e *Environment) SetProgramEnvironment(program, parameters []byte) error {
	p, err := e.environmentChange([]byte("PROGRAM"), program)
	if err != nil {
		return err
	}
	q, err := e.environmentChange([]byte("PARAMETERS"), parameters)
	if err != nil {
		return err
	}
	return e.changeEnvironment([]environmentChange{p, q})
}

func (e *Environment) changeEnvironment(changes []environmentChange) error {
	apply, err := e.prepareEnvironmentChange(changes)
	if err == nil {
		apply()
	}
	return err
}

func (e *Environment) prepareEnvironmentChange(changes []environmentChange) (func(), error) {
	used, err := e.environmentState()
	if err != nil {
		return nil, err
	}
	remove := func(p int) bool {
		for _, change := range changes {
			if change.nameLen > 0 && e.environmentMatches(p, change.name[:change.nameLen]) {
				return true
			}
		}
		return false
	}
	added := 0
	for _, change := range changes {
		if change.nameLen > 0 && change.valueLen > 0 {
			added += 2 + change.nameLen + change.valueLen
		}
	}
	kept := 0
	for p := EnvironmentHeaderSize; p < EnvironmentHeaderSize+used; {
		size := 2 + int(e.eget(p)) + int(e.eget(p+1))
		if !remove(p) {
			kept += size
		}
		p += size
	}
	if added+kept > e.size-EnvironmentHeaderSize {
		return nil, NoRAM
	}
	if added == 0 && kept == used {
		return func() {}, nil
	}
	return func() { e.applyEnvironmentChange(changes, remove, used, added, kept) }, nil
}

func (e *Environment) applyEnvironmentChange(changes []environmentChange, remove func(int) bool, used, added, kept int) {
	// All errors precede writes. Compact survivors in RAM, then shift them once
	// and prepend new input records in reverse SENV order. No full-list Go copy.
	write := EnvironmentHeaderSize
	for p := EnvironmentHeaderSize; p < EnvironmentHeaderSize+used; {
		size := 2 + int(e.eget(p)) + int(e.eget(p+1))
		if !remove(p) {
			for i := 0; i < size; i++ {
				e.eput(write+i, e.eget(p+i))
			}
			write += size
		}
		p += size
	}
	for i := kept - 1; i >= 0; i-- {
		e.eput(EnvironmentHeaderSize+added+i, e.eget(EnvironmentHeaderSize+i))
	}
	write = EnvironmentHeaderSize
	for i := len(changes) - 1; i >= 0; i-- {
		change := &changes[i]
		if change.nameLen == 0 || change.valueLen == 0 {
			continue
		}
		e.eput(write, byte(change.nameLen))
		e.eput(write+1, byte(change.valueLen))
		write += 2
		for _, b := range change.name[:change.nameLen] {
			e.eput(write, b)
			write++
		}
		for _, b := range change.value[:change.valueLen] {
			e.eput(write, b)
			write++
		}
	}
	for i := added + kept; i < used; i++ {
		e.eput(EnvironmentHeaderSize+i, 0)
	}
	e.eput(4, byte(added+kept))
	e.eput(5, byte((added+kept)>>8))
}
