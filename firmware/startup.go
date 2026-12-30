package firmware

import (
	"bytes"
	"fmt"

	msx "go.one-one.info/vsxnova/core"
)

// NativeStartup prepares the startup code for the guest-visible slot map.
func NativeStartup(model string, roms msx.ROMSet) (msx.ROMSet, error) {
	switch model {
	case "msx2plus":
		prepareMSX2PlusOpening(&roms)
	case "turbor":
		sub, err := TurboRTextBoot(roms.XBIOS)
		if err != nil {
			return roms, err
		}
		const openingHook = 0x2cb3
		original := []byte{0xfd, 0x21, 0, 0x8c, 0xdd, 0x21, 0, 0x79, 0xc3, 0x1c, 0}
		if len(sub) >= openingHook+len(original) && bytes.Equal(sub[openingHook:openingHook+len(original)], original) {
			if len(roms.TurboROpening) == 0 || roms.Layout == msx.YIS805 && len(roms.Painter) >= 2*msx.PageSize {
				sub[openingHook] = 0xc9 // RET from H.NMI if its ROM is absent.
			} else {
				sub[openingHook+3] = 0x83 // Slot 3-0. The entry at 7900h stays the same.
			}
		} else if len(roms.TurboROpening) != 0 {
			return roms, fmt.Errorf("msx: unsupported Turbo R Sub-ROM opening hook")
		}
		roms.XBIOS = sub
	}
	return roms, nil
}

func prepareMSX2PlusOpening(roms *msx.ROMSet) {
	const readSystemFlags = 0x146a
	const openingSlot = 0x2c8d
	const openingHook = 0x2cb9
	// Panasonic's RDRES complements F4h. Its Sub-ROM copies the opening
	// hook to RAM and fills the IY high byte with EXBRSA, the Sub-ROM slot.
	read := []byte{0xdb, 0xf4, 0x2f, 0xc9}
	selectSlot := []byte{0x3a, 0xf8, 0xfa, 0x32, 0x61, 0xf5}
	hook := []byte{0xfd, 0x21, 0, 0, 0xdd, 0x21, 0, 0x7a, 0xc3, 0x1c, 0}
	if len(roms.BIOS) != msx.PageSize || len(roms.XBIOS) != msx.PageSize ||
		!bytes.Equal(roms.BIOS[readSystemFlags:readSystemFlags+len(read)], read) ||
		!bytes.Equal(roms.XBIOS[openingSlot:openingSlot+len(selectSlot)], selectSlot) ||
		!bytes.Equal(roms.XBIOS[openingHook:openingHook+len(hook)], hook) {
		return
	}
	roms.InvertSystemFlags = true
	roms.XBIOS = bytes.Clone(roms.XBIOS)
	if len(roms.KNJDRV) == 0 {
		roms.XBIOS[openingHook] = 0xc9 // RET from H.NMI if its ROM is absent.
	} else {
		// LD A,86h; NOP replaces LD A,(EXBRSA) with the Kanji driver slot.
		copy(roms.XBIOS[openingSlot:], []byte{0x3e, 0x86, 0})
	}
}
