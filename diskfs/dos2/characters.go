// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"unicode/utf8"

	"go.one-one.info/oem"
	"go.one-one.info/emulation/diskfs"
)

// upperCharacter uses the session's immutable character policy. Missing
// uppercase glyphs keep their representable original byte.
func upperCharacter(codec *oem.Codec, b byte) (byte, bool) {
	if b >= 'a' && b <= 'z' {
		return b - ('a' - 'A'), true
	}
	if b < 128 {
		return b, true
	}
	decoded, err := codec.Decode([]byte{b})
	if err == nil {
		r, _ := utf8.DecodeRune(decoded)
		if upper, ok := codec.EncodeUpperRune(r); ok && len(upper) == 1 {
			return upper[0], true
		}
	}
	return b, false
}

func (f *Files) leadByte(b byte) bool {
	return dos2LeadByte(f.fs.Codepage(), b)
}

func dos2LeadByte(codepage uint32, b byte) bool {
	// The International DOS2 byte API accepts these lead ranges even on a
	// non-Japanese BIOS. Locale-specific filename encoding stays independent.
	return codepage == oem.MSXInternational &&
		(b >= 0x80 && b < 0xa0 || b >= 0xe0 && b < 0xfd)
}

func (f *Files) guestUpper(b byte) byte {
	if f.fs.Codepage() == oem.MSXInternational && b >= 0x80 {
		return b
	}
	upper, _ := upperCharacter(f.codec, b)
	return upper
}

// CheckCharacter implements 5Dh's byte-oriented parser state. A second byte
// is opaque except that NUL always terminates the string.
func (f *Files) CheckCharacter(flags, character byte) (byte, byte, error) {
	if f.closed {
		return flags, character, NotOpen
	}
	if f.environment == nil {
		return flags, character, diskfs.ErrNotSupported
	}
	result := flags & 9 // case suppression and volume-name selection
	if flags&2 != 0 {
		result |= 4
		if character == 0 {
			result |= 16
		}
		return result, character, nil
	}
	if f.leadByte(character) {
		return result | 2, character, nil
	}
	valid := filenameByte(character)
	if flags&8 != 0 {
		valid = volumeByte(character)
	}
	if !valid {
		result |= 16
	}
	if flags&1 == 0 {
		character = f.guestUpper(character)
	}
	return result, character, nil
}
