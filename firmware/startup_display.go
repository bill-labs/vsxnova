package firmware

import (
	"bytes"

	msx "go.one-one.info/vsxnova/core"
	msxtext "go.one-one.info/vsxnova/text"
)

// StartupDisplay identifies the CALL instructions for the opening in a known
// firmware. The first call shows the replacement, and later calls are skipped.
type StartupDisplay struct {
	Page  msx.ROMPage
	Calls []uint16
	RTC   bool
}

type bannerPrint struct {
	address uint16
	text    uint16
}

// StartupDisplayEntry leaves unrecognized firmware's opening intact.
func StartupDisplayEntry(model string, roms msx.ROMSet) (StartupDisplay, bool) {
	if roms.CBIOS != nil {
		// Replace the opening print and let C-BIOS print its console banner
		// again after initializing the default screen.
		if model == "msx1" {
			return textOpening(msx.ROMBIOS, roms.BIOS, 0x108e,
				bannerPrint{0x0dcf, 0x3900})
		}
		return textOpening(msx.ROMBIOS, roms.BIOS, 0x1133,
			bannerPrint{0x0dd2, 0x3900})
	}
	switch model {
	case "msx1":
		return textOpening(msx.ROMBASIC, roms.BASIC, 0x6678,
			bannerPrint{0x7cf0, 0x7ed8}, bannerPrint{0x7cfc, 0x7ee4}, bannerPrint{0x7d08, 0x7efd})
	case "msx2":
		// The Yamaha opening ends with a jump to the RTC dialogue.
		return graphicOpening(roms.XBIOS, 0x0412, 0x1c54, "\xcd\x0e\x2a\x06\x02\x21\x00\x00")
	case "msx2plus":
		return panasonicOpening(roms.XBIOS, 0x2c97, 0x2d9a, "\xcd\xc4\x2c")
	case "turbor":
		return panasonicOpening(roms.XBIOS, 0x2c91, 0x2d94, "\xcd\xbe\x2c")
	}
	return StartupDisplay{}, false
}

func textOpening(page msx.ROMPage, data []byte, printer uint16, prints ...bannerPrint) (StartupDisplay, bool) {
	calls := make([]uint16, 0, len(prints))
	for _, print := range prints {
		// The opening loads a known message and calls the shared printer.
		offset := int(print.address & (msx.PageSize - 1))
		code := []byte{0x21, byte(print.text), byte(print.text >> 8), 0xcd, byte(printer), byte(printer >> 8)}
		if offset < 3 || offset+3 > len(data) || !bytes.Equal(data[offset-3:offset+3], code) {
			return StartupDisplay{}, false
		}
		calls = append(calls, print.address)
	}
	return StartupDisplay{Page: page, Calls: calls}, true
}

func panasonicOpening(data []byte, address, prompt uint16, settingsCall string) (StartupDisplay, bool) {
	// The second CALL follows the restoration of H.NMI and the palette.
	const opening = "\xcd\x9d\x27\x21\xc9\xc9\x22\xd6\xfd\x22\xd8\xfd\x3e\x02\x32\xaf\xfc\xe1"
	entry, ok := graphicOpening(data, address, prompt, opening+settingsCall+"\x06")
	if ok {
		entry.Calls = append(entry.Calls, address+uint16(len(opening)))
	}
	return entry, ok
}

func graphicOpening(data []byte, address, prompt uint16, code string) (StartupDisplay, bool) {
	offset := int(address & (msx.PageSize - 1))
	end := offset + len(code)
	const password = "Password:\x00"
	if end > len(data) || int(prompt)+len(password) > len(data) ||
		!bytes.Equal(data[offset:end], []byte(code)) || !bytes.Equal(data[prompt:][:len(password)], []byte(password)) {
		return StartupDisplay{}, false
	}
	return StartupDisplay{Page: msx.ROMSub, Calls: []uint16{address}, RTC: true}, true
}

// StartupFont uses the guest's Astra character set for the RTC bytes.
// The Japanese BIOS has its own font, so use Astra International there.
func StartupFont(roms msx.ROMSet) ([]byte, error) {
	locale := msxtext.English
	if roms.Language != nil && roms.Language.Codec.Locale() != msxtext.Japanese {
		locale = roms.Language.Codec.Locale()
	}
	profile, _ := locale.Profile()
	return languageFonts.ReadFile("fonts/" + profile.Font)
}
