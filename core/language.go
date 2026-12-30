package msx

import (
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/ukc"
)

const languageFetch uint16 = 0x181

// LanguageROM describes the ROM hooks and character tables for the selected
// profile. The native keyboard scanner and H.KEYC run before translation.
// BIOS queues and language/case locks remain in guest RAM.
type LanguageROM struct {
	Codec                             *msxtext.Codec
	Translate, Toggle, SpecialPublish uint16
	Init, SpecialReturn, CapsPublish  uint16
	KeyClickReturn                    uint16
	InitPage                          ROMPage
	IndexInE                          bool
	NativeKeyboard                    bool
	Tables                            [8][48]byte
	Dead                              [8][48]rune
	AltGrCaps                         [8][48]bool
}

func (m *Machine) installLanguage(roms ROMSet) {
	l := roms.Language
	if l == nil {
		return
	}
	m.Traps.RegisterFetch(languageFetch, func(m *Machine, call TrapCall) (disposition TrapDisposition) {
		if call.Address == l.Init {
			m.InitializeLanguage()
			m.Memory.ClearROMTrap(l.InitPage, l.Init&(PageSize-1))
			return TrapContinue
		}
		if l.CapsPublish != 0 && call.Address == l.CapsPublish {
			if m.CPU.HL() == 0xfcab {
				m.writeCapsLED(m.Read(0xfcab) != 0)
			}
			m.CPU.Cycles += 10 // RET
			return TrapReturn
		}
		if l.KeyClickReturn != 0 {
			// A translated key bypasses the native insertion into the BIOS
			// queue. Keep the subsequent firmware click and its own timing.
			put := m.Read(biosKeyPutPointer)
			defer func() {
				if disposition == TrapReturn && put != m.Read(biosKeyPutPointer) {
					m.CPU.PC = l.KeyClickReturn
					disposition = TrapContinue
				}
			}()
		}
		if call.Address == l.SpecialPublish {
			value := m.CPU.A
			if m.kanaRomaji && m.romaji != "" {
				switch value {
				case 8, 0x7f:
					m.romaji = m.romaji[:len(m.romaji)-1]
					value = 0
				case 0x1b:
					m.romaji = ""
				case 0:
				default:
					m.finishRomaji()
				}
			}
			if value != 0 || l.SpecialReturn != 0 && !m.kanaRomaji {
				if value < 0x20 || value == 0x7f {
					pending := m.languageCompose.Pending()
					m.languageCompose.Reset()
					if (value != 8 && value != 0x7f) || !pending {
						m.putLanguageByte(value)
					}
				} else if r, ok := l.Codec.Rune(value); ok {
					m.publishLanguageRune(r)
				} else {
					m.putLanguageByte(value)
				}
			}
			if l.SpecialReturn != 0 {
				m.CPU.PC = l.SpecialReturn
				return TrapContinue
			}
			return TrapReturn
		}
		if call.Address == l.Toggle {
			if l.Codec.Locale().HasNationalLayout() {
				if m.japaneseKeyboard() && m.Read(0xfbeb)&1 == 0 {
					active := !m.kanaRomaji
					m.SetNationalLayout(active)
					m.kanaRomaji = active
				} else {
					m.SetNationalLayout(m.Read(0xfcac) == 0)
				}
			}
			return TrapReturn
		}
		index := m.CPU.C
		if l.IndexInE {
			index = m.CPU.E
		}
		if index >= 48 {
			return TrapUnhandled
		}
		modifiers := m.Read(0xfbeb)
		if m.japaneseKeyboard() && modifiers&2 != 0 {
			if modifiers&4 == 0 {
				if r := japaneseGraph[index]; r != ' ' {
					m.publishLanguageRune(r)
				}
				return TrapReturn
			}
			if m.Read(0xfcac) != 0 {
				if m.kanaRomaji {
					m.typeRomaji(l.Tables[0][index])
				} else {
					m.publishLanguageRune(directKana(index, modifiers&1 == 0, m.Read(0xfcad) != 0, m.Read(0xfcab) != 0))
				}
				return TrapReturn
			}
		}
		plane := 0
		if modifiers&1 == 0 {
			plane++
		}
		if modifiers&2 != 0 {
			if modifiers&4 == 0 {
				plane += 4
				if m.Read(0xfcac) != 0 {
					plane += 2
				}
			} else if m.Read(0xfcac) != 0 {
				plane += 2
			}
		}
		glyph := l.Tables[plane][index]
		if glyph == 0 {
			return TrapReturn
		}
		if modifiers&2 == 0 {
			m.languageCompose.Reset()
			glyph &= 0x1f
		} else if (plane < 4 || l.AltGrCaps[plane][index]) && m.Read(0xfcab) != 0 {
			glyph = l.Codec.SwapCase(glyph)
		}
		if modifiers&2 == 0 {
			m.putLanguageByte(glyph)
		} else if dead := l.Dead[plane][index]; dead != 0 {
			if modifier := m.Keyboard.layout.DeadKey(index, modifiers&1 == 0, modifiers&0x10 == 0); modifier != 0 {
				dead = modifier
			}
			m.publishLanguageRune(dead)
		} else if r, ok := l.Codec.Rune(glyph); ok {
			m.publishLanguageRune(r)
		}
		return TrapReturn
	})
	if !l.NativeKeyboard {
		for _, address := range []uint16{l.Translate, l.Toggle, l.SpecialPublish} {
			m.Memory.ArmROMTrap(ROMBIOS, address, languageFetch)
		}
		if l.CapsPublish != 0 {
			m.Memory.ArmROMTrap(ROMBIOS, l.CapsPublish, languageFetch)
		}
	}
	m.Memory.ArmROMTrap(l.InitPage, l.Init&(PageSize-1), languageFetch)
}

// InitializeLanguage runs after BIOS RAM initialization, before late startup.
// Reset constructs a fresh core with the same fixed profile.
func (m *Machine) InitializeLanguage() {
	if m.language == nil || m.languageReady {
		return
	}
	m.languageReady = true
	if m.japaneseKeyboard() && !m.language.NativeKeyboard {
		mode := byte(0)
		if m.Keyboard.layout == KeyboardJIS {
			mode = 1
		}
		m.Write(0xfcad, mode)
	}
	m.SetNationalLayout(m.language.Codec.Locale().StartsNational())
}

func (m *Machine) NationalLayout() (bool, bool) {
	return m.Read(0xfcac) != 0, m.language != nil && m.languageReady
}

func (m *Machine) CapsLock() (bool, bool) {
	return m.Read(0xfcab) != 0, m.language != nil && m.languageReady
}

func (m *Machine) SetCapsLock(caps bool) {
	if m.language == nil || !m.languageReady {
		return
	}
	value := byte(0)
	if caps {
		value = 0xff
	}
	m.Write(0xfcab, value)
	m.writeCapsLED(caps)
}

func (m *Machine) writeCapsLED(caps bool) {
	command := byte(0x0d)
	if caps {
		command = 0x0c
	}
	m.Out(0xab, command) // Active-low CAPS LED, preserving the other PPI pins.
}

func (m *Machine) SetNationalLayout(national bool) {
	if m.language == nil || !m.languageReady {
		return
	}
	m.languageCompose.Reset()
	m.kanaRomaji, m.romaji = false, ""
	value := byte(0)
	if national && m.language.Codec.Locale().HasNationalLayout() {
		value = 0xff
	}
	m.Write(0xfcac, value)
	// Kana/RUS LED is active low on PSG port B bit 7. Preserve joystick pins
	// and the current register selector, as other input devices share the PSG.
	pins := m.PSG.SaveRegisters()[15] | 0x80
	if value != 0 {
		pins &^= 0x80
	}
	m.PSG.WriteRegister(15, pins, m.MasterTicks())
}

// FeedKeyboardCharacter selects a matrix contact using the active BIOS
// character table. Its press and release keep the identity of the host key.
func (m *Machine) FeedKeyboardCharacter(event ukc.UKC, character rune) {
	if event.IsRaw() && !event.Released() && m.languageReady && !m.japaneseKeyboard() {
		if glyph, ok := m.language.Codec.Glyph(character); ok && glyph != 0 {
			plane := 0
			if m.Read(0xfcac) != 0 {
				plane = 2
			}
			if m.Read(0xfcab) != 0 {
				glyph = m.language.Codec.SwapCase(glyph)
			}
			for shift := 0; shift < 2; shift++ {
				for index, value := range m.language.Tables[plane+shift] {
					if value == glyph && m.language.Dead[plane+shift][index] == 0 {
						m.Keyboard.enqueueBinding(event, byte(index)|byte(shift)*characterShift|characterBinding)
						return
					}
				}
			}
		}
	}
	m.FeedPhysicalInput(event)
}

const (
	biosKeyBufferStart = 0xfbf0
	biosKeyBufferEnd   = 0xfc18
	biosKeyPutPointer  = 0xf3f8
	biosKeyGetPointer  = 0xf3fa
)

func (m *Machine) keyboardPointers() (put, get uint16, valid bool) {
	put = uint16(m.Read(biosKeyPutPointer)) | uint16(m.Read(biosKeyPutPointer+1))<<8
	get = uint16(m.Read(biosKeyGetPointer)) | uint16(m.Read(biosKeyGetPointer+1))<<8
	return put, get, put >= biosKeyBufferStart && put < biosKeyBufferEnd &&
		get >= biosKeyBufferStart && get < biosKeyBufferEnd
}

// BIOSKeyboardEmpty reports whether the initialized BIOS ring has no pending input.
func (m *Machine) BIOSKeyboardEmpty() bool {
	put, get, valid := m.keyboardPointers()
	return valid && put == get
}

// BIOSKeyboardByte peeks at the next byte without consuming guest typeahead.
func (m *Machine) BIOSKeyboardByte() (byte, bool) {
	put, get, valid := m.keyboardPointers()
	if !valid || put == get {
		return 0, false
	}
	return m.Read(get), true
}

// DiscardBIOSKeyboard drops queued typeahead from an initialized BIOS ring.
func (m *Machine) DiscardBIOSKeyboard() {
	put, _, valid := m.keyboardPointers()
	if valid {
		m.Write(biosKeyGetPointer, byte(put))
		m.Write(biosKeyGetPointer+1, byte(put>>8))
	}
}

// QueueBIOSKeyboard appends as many bytes as fit in KEYBUF and publishes them
// together. The caller must own the machine for the duration of the call.
func (m *Machine) QueueBIOSKeyboard(data []byte) int {
	put, get, valid := m.keyboardPointers()
	if !valid {
		return 0
	}
	count := 0
	for _, value := range data {
		next := put + 1
		if next == biosKeyBufferEnd {
			next = biosKeyBufferStart
		}
		if next == get {
			break
		}
		m.Write(put, value)
		put = next
		count++
	}
	if count > 0 {
		m.Write(biosKeyPutPointer, byte(put))
		m.Write(biosKeyPutPointer+1, byte(put>>8))
	}
	return count
}

func (m *Machine) putLanguageByte(value byte) { m.QueueBIOSKeyboard([]byte{value}) }

// ComposeLanguageInput shares transient dead-key state across console owners.
func (m *Machine) ComposeLanguageInput(r rune) []rune {
	if m.language == nil {
		return []rune{r}
	}
	return m.languageCompose.Feed(m.language.Codec, r)
}

func (m *Machine) CancelLanguageComposition() bool {
	pending := m.languageCompose.Pending()
	m.languageCompose.Reset()
	return pending
}

func (m *Machine) publishLanguageRune(r rune) {
	for _, ch := range m.ComposeLanguageInput(r) {
		for _, b := range m.language.Codec.AppendRune(nil, ch) {
			m.putLanguageByte(b)
		}
	}
}
