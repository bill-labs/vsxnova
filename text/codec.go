// Package msxtext translates between UTF-8 and a session's fixed MSX character
// set. Glyph indices in VRAM and character sequences sent to BIOS are distinct.
package msxtext

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"go.one-one.info/oem"
)

type Locale string

const (
	English    Locale = "en"
	Russian    Locale = "ru"
	Ukrainian  Locale = "uk"
	Belarusian Locale = "be"
	German     Locale = "de"
	French     Locale = "fr"
	Italian    Locale = "it"
	Japanese   Locale = "ja"
)

func (l Locale) Validate() error {
	if _, ok := l.Profile(); !ok {
		return fmt.Errorf("msx: unsupported locale %q (use en, ru, uk, be, de, fr, it or ja)", l)
	}
	return nil
}

// Codec is immutable after construction. Video glyphs and BIOS controls
// are separate representations. Japanese MSX-DOS uses Shift JIS filenames.
type Codec struct {
	locale Locale
	page   uint32
	glyphs [256]rune
	encode map[rune]byte
}

func New(locale Locale) (*Codec, error) {
	if err := locale.Validate(); err != nil {
		return nil, err
	}
	profile, _ := locale.Profile()
	var glyphs [256]rune
	if locale == Japanese {
		glyphs = japaneseGlyphs()
	} else {
		var err error
		glyphs, err = oem.MSXGlyphs(profile.Codepage)
		if err != nil {
			return nil, err
		}
	}
	c := &Codec{locale: locale, page: profile.Codepage, glyphs: glyphs, encode: make(map[rune]byte, 254)}
	for i, r := range c.glyphs {
		if r != utf8.RuneError {
			c.encode[r] = byte(i)
		}
	}
	return c, nil
}

func (c *Codec) Locale() Locale { return c.locale }

// OEMCodepage selects this session's exact glyph identities for DOS names and
// environment strings. BIOS control sequences remain a separate encoding.
func (c *Codec) OEMCodepage() uint32 {
	return c.page
}

func (c *Codec) Glyph(r rune) (byte, bool) {
	glyph, ok := c.encode[r]
	return glyph, ok
}

func (c *Codec) Rune(glyph byte) (rune, bool) {
	r := c.glyphs[glyph]
	return r, r != utf8.RuneError
}

// AppendRune appends the BIOS representation of one printable rune. Unknown
// runes display as '?' without changing the caller's original UTF-8 text.
func (c *Codec) AppendRune(dst []byte, r rune) []byte {
	glyph, ok := c.Glyph(r)
	if !ok {
		return append(dst, '?')
	}
	if glyph < 0x20 {
		return append(dst, 1, 0x40+glyph)
	}
	return append(dst, glyph)
}

var messagePunctuation = strings.NewReplacer(
	"«", `"`, "»", `"`, "“", `"`, "”", `"`, "„", `"`,
	"‘", "'", "’", "'", "ʼ", "'", "—", "-", "–", "-", "−", "-",
	"…", "...", "\u00a0", " ", "\u202f", " ",
)

// MessagePunctuation maps typographic punctuation to glyphs available in all
// guest fonts. Program data and DOS filenames keep their original spelling.
func MessagePunctuation(text string) string { return messagePunctuation.Replace(text) }

// EncodeUTF8 produces a CHPUT stream. LF becomes CR LF (existing CR LF stays
// one pair); TAB and CR retain their console meaning. Other controls display
// as '?' rather than being mistaken for graphic glyph indices or escapes.
func (c *Codec) EncodeUTF8(text string) ([]byte, error) {
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("msx: invalid UTF-8 output")
	}
	dst := make([]byte, 0, len(text))
	previous := rune(0)
	for _, r := range text {
		switch r {
		case '\n':
			if previous != '\r' {
				dst = append(dst, '\r')
			}
			dst = append(dst, '\n')
		case '\r', '\t':
			dst = append(dst, byte(r))
		default:
			dst = c.AppendRune(dst, r)
		}
		previous = r
	}
	return dst, nil
}

// DecodeBIOS converts text bytes, including GRAPH prefixes, back to UTF-8.
// Malformed sequences and unmapped glyphs are errors; screen controls must be
// interpreted by a terminal, not silently converted into printable glyphs.
func (c *Codec) DecodeBIOS(src []byte) (string, error) {
	var dst strings.Builder
	for i := 0; i < len(src); i++ {
		b := src[i]
		if b == 1 {
			i++
			if i == len(src) || src[i] < 0x40 || src[i] > 0x5f {
				return "", fmt.Errorf("msx: invalid GRAPH sequence at byte %d", i-1)
			}
			b = src[i] - 0x40
		} else if b < 0x20 {
			if b != '\r' && b != '\n' && b != '\t' && b != '\b' {
				return "", fmt.Errorf("msx: screen control %02x is not text", b)
			}
			dst.WriteByte(b)
			continue
		}
		r, ok := c.Rune(b)
		if !ok {
			return "", fmt.Errorf("msx: unmapped text byte %02x", b)
		}
		dst.WriteRune(r)
	}
	return dst.String(), nil
}
