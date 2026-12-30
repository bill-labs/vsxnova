package msx

const (
	MegaRAMBankSize      = 0x2000
	MegaRAMBanks         = 128
	MegaRAMSlot     byte = 1
)

// MegaRAM is the xzx2022-compatible 1MiB RAM cartridge, independent of the
// standard 16KiB mapper. Its four bank registers and write mode are hardware
// state, not guest system variables. Untouched banks read zero without allocation.
type MegaRAM struct {
	pages        [MegaRAMBanks][]byte
	banks        [4]byte
	writeEnabled bool
	live         int
}

func (r *MegaRAM) read(address uint16) byte {
	window := (int(address) - 0x4000) / MegaRAMBankSize
	page := r.pages[r.banks[window]]
	if page == nil {
		return 0
	}
	return page[int(address)&(MegaRAMBankSize-1)]
}

func (r *MegaRAM) write(address uint16, value byte) {
	window := (int(address) - 0x4000) / MegaRAMBankSize
	if !r.writeEnabled {
		r.banks[window] = value & (MegaRAMBanks - 1)
		return
	}
	bank := r.banks[window]
	if r.pages[bank] == nil {
		r.pages[bank] = make([]byte, MegaRAMBankSize)
		r.live++
	}
	r.pages[bank][int(address)&(MegaRAMBankSize-1)] = value
}

func (r *MegaRAM) enableWrites() byte { r.writeEnabled = true; return 0xff }
func (r *MegaRAM) selectBanks()       { r.writeEnabled = false }

// MegaRAMLive counts physically written 8KiB banks, separately from mapper RAM.
func (m *Memory) MegaRAMLive() int { return m.megaRAM.live }
