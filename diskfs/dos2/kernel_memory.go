// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

// KernelMemory is the private HLE kernel's sole backing store. Its offsets are
// implementation details, not CPU addresses, mapper segments or guest ABI.
// Memory-bound services can instead use real MSX RAM when that binding is part
// of their caller's contract. IO workers still use operation-local snapshots.
type KernelMemory struct{ data [16384]byte }

func NewKernelMemory() *KernelMemory { return &KernelMemory{} }
func (m *KernelMemory) LoadByte(a uint16) byte {
	if a < 0xc000 {
		panic("DOS2 private state offset outside kernel arena")
	}
	return m.data[a-0xc000]
}
func (m *KernelMemory) StoreByte(a uint16, v byte) {
	if a < 0xc000 {
		panic("DOS2 private state offset outside kernel arena")
	}
	m.data[a-0xc000] = v
}
