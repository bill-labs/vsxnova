package msxtext

import (
	"go.one-one.info/oem"
	"go.one-one.info/ukc"
)

// Profile is immutable machine language data, independent of a BIOS family.
// A keyboard layout can change inside a profile; its character identities cannot.
type Profile struct {
	Locale   Locale
	Codepage uint32
	Layout   string
	Font     string
}

var profiles = [...]Profile{
	{English, oem.MSXInternational, "en", "international.bin"},
	{Russian, oem.MSXAstraCyrillic, "ru", "russian.bin"},
	{Ukrainian, oem.MSXAstraCyrillic, "uk", "russian.bin"},
	{Belarusian, oem.MSXAstraCyrillic, "be", "russian.bin"},
	{German, oem.MSXInternationalWestern, "de", "western.bin"},
	{French, oem.MSXInternationalWestern, "fr", "western.bin"},
	{Italian, oem.MSXInternationalWestern, "it", "western.bin"},
	{Japanese, 932, "ja", "japanese.bin"},
}

func (l Locale) Profile() (Profile, bool) {
	for _, p := range profiles {
		if p.Locale == l {
			return p, true
		}
	}
	return Profile{}, false
}

func (l Locale) HasNationalLayout() bool {
	p, ok := l.Profile()
	return ok && p.Layout != "en"
}

// StartsNational reports whether the machine starts with its national input
// layout. A Latin national layout (de, fr, it) is the keyboard itself; a
// Cyrillic one starts off, as the RUS lock of a Russian MSX is off at power-on,
// so BASIC's Latin keywords type at once (APP-MSX-037). Decoder stays locked
// to the national layout: it is the profile's, which ROM tables compile from.
func (l Locale) StartsNational() bool {
	p, ok := l.Profile()
	return ok && p.Layout != "en" && l != Japanese && p.Codepage != oem.MSXAstraCyrillic
}

func (l Locale) Decoder() *ukc.Decoder {
	p, _ := l.Profile()
	d := ukc.NewDecoder(allLanguageLayouts...)
	d.SetMode(ukc.ModeCharacter)
	d.LockLayout(d.LayoutIndex(p.Layout))
	return d
}

// SwapCase uses character identities rather than a BIOS-specific XOR trick.
// It covers Yo and future Ukrainian/Belarusian case pairs as well as Latin.
func (c *Codec) SwapCase(glyph byte) byte {
	r, ok := c.Rune(glyph)
	if !ok {
		return glyph
	}
	other := caseRune(r, true)
	if result, ok := c.Glyph(other); ok {
		return result
	}
	return glyph
}
