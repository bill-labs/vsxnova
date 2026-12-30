// Copyright (c) 2008 Eric Boon.  All rights reserved.
//
// Redistribution and use in source and binary forms, with or without
// modification, are permitted provided that the following conditions
// are met:
// 1. Redistributions of source code must retain the above copyright
//    notice, this list of conditions and the following disclaimer.
// 2. Redistributions in binary form must reproduce the above copyright
//    notice, this list of conditions and the following disclaimer in the
//    documentation and/or other materials provided with the distribution.
//
// THIS SOFTWARE IS PROVIDED BY THE AUTHOR ``AS IS'' AND ANY EXPRESS OR
// IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES
// OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE DISCLAIMED.
// IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR ANY DIRECT, INDIRECT,
// INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT
// NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
// DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
// THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
// (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF
// THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
//

package msxtext

import "go.one-one.info/ukc"

// Graph identities follow the BSD-2-Clause C-BIOS US key tables (Eric Boon,
// C-BIOS project). They are character data, not an original firmware routine.
// Their matrix is translated through the same physical bindings as ordinary
// keys; no second host text stream enters the native BIOS queue.
const graphKeys = "0123456789-=\\[];'`,./\x00abcdefghijklmnopqrstuvwxyz"

var graph = [2][48]byte{
	{9, 0xac, 0xab, 0xba, 0xef, 0xbd, 0xf4, 0xfb, 0xec, 7, 0x17, 0xf1, 0x1e, 1, 0x0d, 6,
		5, 0xbb, 0xf3, 0xf2, 0x1d, 0, 0xc4, 0x11, 0xbc, 0xc7, 0xcd, 0x14, 0x15, 0x13, 0xdc, 0xc6,
		0xdd, 0xc8, 0x0b, 0x1b, 0xc2, 0xdb, 0xcc, 0x18, 0xd2, 0x12, 0xc0, 0x1a, 0xcf, 0x1c, 0x19, 0x0f},
	{0x0a, 0, 0xfd, 0xfc, 0, 0, 0xf5, 0, 0, 8, 0x1f, 0xf0, 0x16, 2, 0x0e, 4,
		3, 0xf7, 0xae, 0xaf, 0xf6, 0, 0xfe, 0, 0xfa, 0xc1, 0xce, 0xd4, 0x10, 0xd6, 0xdf, 0xca,
		0xde, 0xc9, 0x0c, 0xd3, 0xc3, 0xd7, 0xcb, 0xa9, 0xd1, 0, 0xc5, 0xd5, 0xd0, 0xf9, 0xaa, 0xf8},
}

// KeyRune is the common identity source for ROM compilation and decoded input.
// Combining marks are dead keys, not directly printable glyphs.
func (c *Codec) KeyRune(key ukc.UKC, shift, national, graphics bool) (rune, bool) {
	if key == ukc.KeyIntlBackslash && !graphics {
		if shift {
			return '>', true
		}
		return '<', true
	}
	if graphics && national {
		if r, ok := c.NationalAltGr(key, shift, false); ok {
			return r, true
		}
	}
	d := c.locale.Decoder()
	if !national {
		d.LockLayout(0)
	}
	flags := ukc.TypeSpecial
	if shift {
		flags |= ukc.ModShift
	}
	if !graphics {
		r, ok := d.ToCharacter(flags | key).Rune()
		if !ok {
			return 0, false
		}
		return r, true
	}
	d.LockLayout(0)
	r, ok := d.ToCharacter(ukc.TypeSpecial | key).Rune()
	if !ok {
		return 0, false
	}
	for i, ch := range graphKeys {
		if ch != r {
			continue
		}
		plane := 0
		if shift {
			plane = 1
		}
		glyph := graph[plane][i]
		if glyph == 0 {
			return 0, false
		}
		english, _ := New(English)
		identity, ok := english.Rune(glyph)
		if !ok {
			return 0, false
		}
		return identity, true
	}
	return 0, false
}

// NationalAltGr exposes only explicitly assigned national third-level cells.
// Missing cells fall back to MSX GRAPH, rather than UKC's ASCII fallback.
func (c *Codec) NationalAltGr(key ukc.UKC, shift, caps bool) (rune, bool) {
	return profileKey(string(c.locale), key, shift, caps, true)
}

// KeyGlyph compiles the spacing representation into the machine's ROM table.
func (c *Codec) KeyGlyph(key ukc.UKC, shift, national, graphics bool) (byte, bool) {
	r, ok := c.KeyRune(key, shift, national, graphics)
	if !ok {
		return 0, false
	}
	r, _ = DeadSpacing(r)
	return c.Glyph(r)
}

// Character applies the same GRAPH policy as the compiled BIOS key tables.
// Ordinary national keys and modifier locks are decoded by the shared UKC data.
func (c *Codec) Character(decoder *ukc.Decoder, event ukc.UKC) ukc.UKC {
	if event.IsRaw() && event.Code() == ukc.KeyIntlBackslash {
		event = decoder.ToSpecial(event)
	}
	key := event.Code()
	if !event.IsSymbol() && key == ukc.KeyIntlBackslash && event&ukc.TypeSpecial != 0 &&
		event&(ukc.ModAlt|ukc.ModMeta1|ukc.ModMeta2|ukc.ModCtrl|ukc.ModAltGr) == 0 {
		r, _ := c.KeyRune(key, event&ukc.ModShift != 0, decoder.ActiveLayout() != 0, false)
		return ukc.Symbol(r)
	}
	printable := key >= ukc.Key0 && key <= ukc.Key9 || key >= ukc.KeyA && key <= ukc.KeyZ || key >= ukc.KeyBackquote && key <= ukc.KeySlash
	if !event.IsSymbol() && event&ukc.ModAltGr != 0 && event&ukc.ModCtrl == 0 && printable {
		if decoder.ActiveLayout() != 0 {
			if r, ok := c.NationalAltGr(key, event&ukc.ModShift != 0, event&ukc.ModCapsLock != 0); ok {
				return ukc.Symbol(r)
			}
		}
		r, ok := c.KeyRune(key, event&ukc.ModShift != 0, false, true)
		if !ok {
			return ukc.Null
		}
		if _, ok := c.Glyph(r); !ok {
			return ukc.Null
		}
		return ukc.Symbol(r)
	}
	return decoder.ToCharacter(event)
}
