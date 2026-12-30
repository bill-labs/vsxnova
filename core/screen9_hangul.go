package msx

import "encoding/binary"

type screen9Hangul struct {
	driver, font []byte
}

// The supported driver is the CPC-400 dump. Its tables map the Johab
// lead/trail bytes onto the two groups of precomposed glyphs in the font ROM.
func newScreen9Hangul(driver, font []byte) screen9Hangul {
	if len(driver) != 0x8000 || len(font) != KanjiDeviceROMBytes {
		return screen9Hangul{}
	}
	return screen9Hangul{driver, font}
}

func (h screen9Hangul) glyph(lead, trail byte) []byte {
	if h.driver == nil || !validJohab(lead, trail) {
		return nil
	}
	for _, group := range [...]struct{ index, codes, glyph int }{
		{0x97c0, 0x98f4, 0x581},
		{0x985a, 0x9e19, 0x1141},
	} {
		table := group.index - 0x4000 + 2*int(lead-0x88)
		first := int(binary.LittleEndian.Uint16(h.driver[table:]))
		last := int(binary.LittleEndian.Uint16(h.driver[table+2:]))
		codes := group.codes - 0x4000
		if first > last || codes+last >= len(h.driver) {
			continue
		}
		for i := first; i <= last; i++ {
			if h.driver[codes+i] == trail {
				offset := (group.glyph + i) * KanjiGlyphBytes
				if offset+KanjiGlyphBytes <= len(h.font) {
					return h.font[offset : offset+KanjiGlyphBytes]
				}
			}
		}
	}
	return nil
}

var johabVowels = [...]byte{3, 4, 5, 6, 7, 10, 11, 12, 13, 14, 15, 18, 19, 20, 21, 22, 23, 26, 27, 28, 29}
var johabFinals = [...]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29}

// EncodeScreen9Hangul encodes modern Hangul syllables for the 64-column
// console. The encoding is independent of the optional glyph provider.
func EncodeScreen9Hangul(r rune) (lead, trail byte, ok bool) {
	const first, last = '가', '힣'
	if r < first || r > last {
		return 0, 0, false
	}
	index := int(r - first)
	code := 0x8000 | (2+index/(21*28))<<10 |
		int(johabVowels[index/28%21])<<5 | int(johabFinals[index%28])
	return byte(code >> 8), byte(code), true
}

func validJohab(lead, trail byte) bool {
	const initials, vowels, finals = 0x1ffffc, 0x3cfcfcf8, 0x3ffbfffe
	if lead < 0x88 || lead > 0xd3 {
		return false
	}
	code := uint16(lead)<<8 | uint16(trail)
	return (initials>>(code>>10&31))&1 != 0 &&
		(vowels>>(code>>5&31))&1 != 0 && (finals>>(code&31))&1 != 0
}
