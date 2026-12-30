package vsx

import (
	"sort"

	"go.one-one.info/emulation/diskfs/vbdos"
	msx "go.one-one.info/vsxnova/core"
)

type fcbRequest struct {
	fn             byte
	address, count uint16
}

type liveFCBMemory struct {
	vbdos.Guest
	dmaCapacity   int
	page1UnderROM bool
}

func nativeFCBMemory(m *msx.Machine) liveFCBMemory {
	return liveFCBMemory{Guest: guestMemory{m}, dmaCapacity: 0x10000, page1UnderROM: true}
}

func (d *dosSession) fcbMemory() liveFCBMemory {
	maxSize := max(0, d.memoryLimit()-int(d.dma))
	// Block reads validate the bytes actually returned by DOS, which may
	// be fewer than requested. Snapshot the largest valid DMA prefix.
	firstInvalid := sort.Search(maxSize+1, func(size int) bool { return !d.valid(d.dma, size) })
	return liveFCBMemory{Guest: d, dmaCapacity: max(0, firstInvalid-1), page1UnderROM: !d.active}
}

type fcbMemoryWrite struct {
	address uint16
	value   byte
	block   []byte
}

// FCB updates are visible to overlapping DMA even when two guest windows
// map the same physical RAM bank. Only writes are replayed on completion.
type stagedFCBGuest struct {
	data        [0x10000]byte
	pageOffsets [msx.WindowCount]uint16
	writes      []fcbMemoryWrite
	dma         uint16
	drive       byte
	dmaCapacity int
}

func (g *stagedFCBGuest) DMA() uint16        { return g.dma }
func (g *stagedFCBGuest) DefaultDrive() byte { return g.drive }

func (g *stagedFCBGuest) index(a uint16) uint16 {
	if a == 0xffff {
		return a // the secondary slot register has its own address
	}
	return g.pageOffsets[a/msx.PageSize] + a%msx.PageSize
}

func (g *stagedFCBGuest) LoadByte(a uint16) byte { return g.data[g.index(a)] }

func (g *stagedFCBGuest) StoreByte(a uint16, value byte) {
	g.data[g.index(a)] = value
	g.writes = append(g.writes, fcbMemoryWrite{address: a, value: value})
}

func (g *stagedFCBGuest) ReadBlock(a uint16, size int) ([]byte, bool) {
	if a != g.dma || size < 0 || size > g.dmaCapacity {
		return nil, false
	}
	data := make([]byte, size)
	for i := range data {
		data[i] = g.LoadByte(a + uint16(i))
	}
	return data, true
}

func (g *stagedFCBGuest) WriteBlock(a uint16, data []byte) bool {
	if a != g.dma || len(data) > g.dmaCapacity {
		return false
	}
	if len(data) != 0 {
		g.captureBlock(a, data)
		g.writes = append(g.writes, fcbMemoryWrite{address: a, block: append([]byte(nil), data...)})
	}
	return true
}

func (g *stagedFCBGuest) captureBlock(a uint16, data []byte) {
	for i, value := range data {
		g.data[g.index(a+uint16(i))] = value
	}
}

func (g *stagedFCBGuest) commit(live vbdos.Guest) {
	for _, write := range g.writes {
		if write.block != nil {
			live.WriteBlock(write.address, write.block)
		} else {
			live.StoreByte(write.address, write.value)
		}
	}
}

func (r fcbRequest) writeSize(guest vbdos.Guest) int {
	switch r.fn {
	case 0x15, 0x22, 0x28:
		return 128
	case 0x26:
		at := r.address + vbdos.FCBS2
		record := word(guest.LoadByte(at), guest.LoadByte(at+1))
		return int(min(uint32(r.count)*uint32(record), 0x10001))
	}
	return 0
}

func (r fcbRequest) stage(m *msx.Machine, live liveFCBMemory) *stagedFCBGuest {
	g := &stagedFCBGuest{dma: live.DMA(), drive: live.DefaultDrive(), dmaCapacity: live.dmaCapacity}
	var banks [msx.WindowCount]msx.RAMBank
	var mapped [msx.WindowCount]bool
	for page := range g.pageOffsets {
		base := uint16(page * msx.PageSize)
		g.pageOffsets[page] = base
		banks[page], mapped[page] = m.Memory.MappedRAM(base)
		if page == 1 && live.page1UnderROM {
			banks[page], mapped[page] = m.DOSRAMBank(base), true
		}
		if mapped[page] {
			for prior := range page {
				if mapped[prior] && banks[prior] == banks[page] {
					g.pageOffsets[page] = g.pageOffsets[prior]
					break
				}
			}
		}
	}
	if r.fn != 0x12 {
		for offset := range uint16(37) {
			address := r.address + offset
			g.data[g.index(address)] = live.LoadByte(address)
		}
	}
	if size := r.writeSize(g); size != 0 && size <= g.dmaCapacity {
		if data, ok := live.ReadBlock(g.dma, size); ok {
			g.captureBlock(g.dma, data)
		}
	}
	return g
}

func (r fcbRequest) run(m *msx.Machine, live liveFCBMemory, call func(vbdos.Guest) vbdos.FCBResult,
	finish func(vbdos.FCBResult) msx.TrapDisposition) msx.TrapDisposition {
	if !m.HostIOEnabled() || r.fn == 0x24 {
		return finish(call(live.Guest))
	}
	staged := r.stage(m, live)
	var result vbdos.FCBResult
	return m.AwaitHostIO(func() {
		result = call(staged)
	}, func() msx.TrapDisposition {
		staged.commit(live)
		return finish(result)
	})
}
