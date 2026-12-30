package main

import (
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/ukc"
)

type startupDialogue struct {
	label     []byte
	incorrect []byte
	password  *startupPassword
}

type startupResult uint8

const (
	startupWaiting startupResult = iota
	startupMasked
	startupAccepted
	startupRejected
)

// RTC block 3 holds one setting. Only SET TITLE uses the six text
// bytes at startup. SET PROMPT belongs to the BASIC command loop.
func readStartupDialogue(m *msx.Machine, codec *msxtext.Codec) startupDialogue {
	rtc := m.RTC
	switch rtc.Cell(13) {
	case 0:
		var title [6]byte
		for i := range title {
			title[i] = rtc.Cell(14+2*i) | rtc.Cell(15+2*i)<<4
			if title[i] == 0 {
				return startupDialogue{label: title[:i]}
			}
		}
		return startupDialogue{label: title[:]}
	case 1:
		if rtc.Cell(14) != 1 || rtc.Cell(15) != 2 || rtc.Cell(16) != 3 {
			break
		}
		var expected uint16
		for i := range 4 {
			expected |= uint16(rtc.Cell(17+i)) << (4 * i)
		}
		// The optional key cartridge identifies itself on port 7Fh.
		if rtc.Cell(21) != 0 {
			m.Out(0x7f, 0)
			if m.In(0x7f) == 0xaa {
				key := uint16(m.In(0x7f)) | uint16(m.In(0x7f))<<8
				if passwordCRC(passwordCRC(0, byte(key)), byte(key>>8)) == expected {
					break
				}
			}
		}
		// GRAPH and STOP held at power-on bypass the password.
		if m.Keyboard.Row(6)&4 == 0 && m.Keyboard.Row(7)&0x10 == 0 {
			break
		}
		password := &startupPassword{codec: codec, decoder: codec.Locale().Decoder(), expected: expected}
		if !codec.Locale().StartsNational() {
			password.decoder.LockLayout(0)
		}
		password.resetInput()
		language := string(codec.Locale())
		prompt, _ := codec.EncodeUTF8(localize.Text(language, "Password:"))
		incorrect, _ := codec.EncodeUTF8(localize.Text(language, "Incorrect!"))
		return startupDialogue{label: prompt, incorrect: incorrect, password: password}
	}
	return startupDialogue{}
}

func (d startupDialogue) accept(key ukc.UKC) startupResult {
	if d.password != nil {
		return d.password.accept(key)
	}
	if key.Released() || key.IsSymbol() {
		return startupWaiting
	}
	switch key.Code() {
	case ukc.KeyShiftLeft, ukc.KeyShiftRight, ukc.KeyControlLeft, ukc.KeyControlRight,
		ukc.KeyAltLeft, ukc.KeyAltRight, ukc.KeyCapsLock:
		if len(d.label) != 0 {
			return startupWaiting
		}
	}
	return startupAccepted
}

func (d startupDialogue) resetInput() {
	if d.password != nil {
		d.password.resetInput()
	}
}

type startupPassword struct {
	codec    *msxtext.Codec
	decoder  *ukc.Decoder
	chord    msxtext.LayoutChord
	compose  msxtext.Composer
	expected uint16
	crc      uint16
	length   int
}

func (p *startupPassword) resetInput() {
	p.decoder.Reset()
	p.decoder.ToSpecial(ukc.Press(ukc.KeyNumLock))
	p.chord.Reset()
	p.compose.Reset()
}

// SET PASSWORD stores the MSB-first CRC with polynomial 8005h and
// an initial remainder of zero. Keep only the running remainder.
func passwordCRC(crc uint16, value byte) uint16 {
	crc ^= uint16(value) << 8
	for range 8 {
		if crc&0x8000 != 0 {
			crc = crc<<1 ^ 0x8005
		} else {
			crc <<= 1
		}
	}
	return crc
}

func (p *startupPassword) accept(event ukc.UKC) startupResult {
	locale := p.codec.Locale()
	if locale.HasNationalLayout() && (p.chord.Feed(event) || event == ukc.Press(ukc.KeyAltLeft)) {
		layout := 0
		if p.decoder.ActiveLayout() == 0 {
			layout = p.decoder.LayoutIndex(string(locale))
		}
		p.decoder.LockLayout(layout)
		p.compose.Reset()
	}
	if event.Code() == ukc.KeyAltLeft {
		return startupWaiting
	}
	key := p.decoder.ToSpecial(event)
	if key == ukc.Null {
		return startupWaiting
	}
	if key.Code() == ukc.KeyEnter || key.Code() == ukc.KeyNumpadEnter {
		return p.check()
	}
	if key&ukc.ModCtrl != 0 && key.Code() >= ukc.KeyA && key.Code() <= ukc.KeyZ {
		return p.add(byte(key.Code()) & 31)
	}
	r, ok := p.codec.Character(p.decoder, key).Rune()
	if !ok {
		return startupWaiting
	}
	if r < 32 {
		return p.add(byte(r))
	}
	result := startupWaiting
	for _, ch := range p.compose.Feed(p.codec, r) {
		if glyph, ok := p.codec.Glyph(ch); ok {
			result = p.add(glyph)
			if result != startupMasked {
				return result
			}
		}
	}
	return result
}

func (p *startupPassword) add(value byte) startupResult {
	p.crc = passwordCRC(p.crc, value)
	p.length++
	if p.length == 255 {
		return p.check()
	}
	return startupMasked
}

func (p *startupPassword) check() startupResult {
	match := p.crc == p.expected
	p.crc, p.length = 0, 0
	p.compose.Reset()
	if match {
		return startupAccepted
	}
	return startupRejected
}
