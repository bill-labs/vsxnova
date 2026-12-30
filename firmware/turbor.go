package firmware

import (
	"bytes"
	"fmt"
)

// TurboRTextBoot prepares the GT Sub-ROM's default RTC setup. The firmware
// initializes the RTC and restores its saved screen settings normally.
func TurboRTextBoot(subROM []byte) ([]byte, error) {
	const setupTable = 0x0578
	defaults := []byte{0x0a, 0x00, 0x00, 0x01, 0x0d, 0x01, 0x0f, 0x04, 0x07, 0x03, 0xff}
	if len(subROM) < setupTable+len(defaults) || !bytes.Equal(subROM[setupTable:setupTable+len(defaults)], defaults) {
		return nil, fmt.Errorf("msx: unsupported Turbo R Sub-ROM startup settings")
	}
	patched := bytes.Clone(subROM)
	patched[setupTable+3] &^= 1 // SCREEN 0 (TEXT 1)
	const columns = 40
	patched[setupTable+4] = columns & 0x0f
	patched[setupTable+5] = columns >> 4
	return patched, nil
}
