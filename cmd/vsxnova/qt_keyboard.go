//go:build msxqt

package main

/*
#include <stdint.h>
*/
import "C"

import (
	"fmt"
	"strings"
	"unicode"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/ukc"
)

const defaultInputShortcut = "Ctrl+Shift"

const (
	modifierCtrl = 1 << iota
	modifierShift
	modifierAlt
	modifierMeta
)

var shortcutModifiers = []struct {
	name string
	mask byte
}{{"Ctrl", modifierCtrl}, {"Shift", modifierShift}, {"Alt", modifierAlt}, {"Meta", modifierMeta}}

func keyboardModifier(key ukc.UKC) byte {
	switch key {
	case ukc.KeyControlLeft, ukc.KeyControlRight:
		return modifierCtrl
	case ukc.KeyShiftLeft, ukc.KeyShiftRight:
		return modifierShift
	case ukc.KeyAltLeft, ukc.KeyAltRight:
		return modifierAlt
	case ukc.KeyMetaLeft, ukc.KeyMetaRight:
		return modifierMeta
	}
	return 0
}

var hostKeyNames = map[ukc.UKC]string{
	ukc.KeyBackquote: "`", ukc.KeyMinus: "-", ukc.KeyEqual: "=", ukc.KeyBracketLeft: "[",
	ukc.KeyBracketRight: "]", ukc.KeyBackslash: "\\", ukc.KeySemicolon: ";", ukc.KeyQuote: "'",
	ukc.KeyComma: ",", ukc.KeyPeriod: ".", ukc.KeySlash: "/", ukc.KeyIntlBackslash: "ISO/Ro",
	ukc.KeyShiftLeft: "Left Shift", ukc.KeyShiftRight: "Right Shift", ukc.KeyControlLeft: "Left Ctrl",
	ukc.KeyControlRight: "Right Ctrl", ukc.KeyAltLeft: "Left Alt", ukc.KeyAltRight: "Right Alt",
	ukc.KeyCapsLock: "Caps Lock", ukc.KeySwitchLanguage: "Kana", ukc.KeySpace: "Space",
	ukc.KeyEscape: "Esc", ukc.KeyTab: "Tab", ukc.KeyBackspace: "Backspace", ukc.KeyEnter: "Enter",
	ukc.KeyHome: "Home", ukc.KeyEnd: "End", ukc.KeyInsert: "Insert", ukc.KeyDelete: "Delete",
	ukc.KeyPause: "Pause", ukc.KeyPageUp: "Page Up", ukc.KeyPageDown: "Page Down",
	ukc.KeyArrowLeft: "Left", ukc.KeyArrowRight: "Right", ukc.KeyArrowUp: "Up", ukc.KeyArrowDown: "Down",
	ukc.KeyNumpadAdd: "Numpad +", ukc.KeyNumpadSubtract: "Numpad -", ukc.KeyNumpadMultiply: "Numpad *",
	ukc.KeyNumpadDivide: "Numpad /", ukc.KeyNumpadDecimal: "Numpad .", ukc.KeyNumpadEnter: "Numpad Enter",
}

func hostKeyName(key ukc.UKC) string {
	switch {
	case key >= ukc.Key0 && key <= ukc.Key9:
		return string(rune(key))
	case key >= ukc.KeyA && key <= ukc.KeyZ:
		return string(unicode.ToUpper(rune(key)))
	case key >= ukc.KeyF1 && key <= ukc.KeyF12:
		return fmt.Sprintf("F%d", key-ukc.KeyF1+1)
	case key >= ukc.KeyNumpad0 && key <= ukc.KeyNumpad9:
		return fmt.Sprintf("Numpad %d", key-ukc.KeyNumpad0)
	}
	return hostKeyNames[key]
}

type inputShortcut struct {
	key  ukc.UKC
	mods byte
}

func parseInputShortcut(value string) (inputShortcut, error) {
	var shortcut inputShortcut
	for _, part := range strings.Split(value, "+") {
		var modifier byte
		for _, item := range shortcutModifiers {
			if item.name == part {
				modifier = item.mask
				break
			}
		}
		if modifier != 0 && shortcut.mods&modifier == 0 && shortcut.key == 0 {
			shortcut.mods |= modifier
			continue
		}
		if shortcut.key == 0 && part != "" {
			for key := ukc.UKC(1); key < 256; key++ {
				if hostKeyName(key) == part && keyboardModifier(key) == 0 && key != ukc.KeyEscape && key != ukc.KeyCapsLock && key != ukc.KeySwitchLanguage && key != ukc.KeyF11 && key != ukc.KeyF12 && key != ukc.KeyPause {
					shortcut.key = key
					break
				}
			}
			if shortcut.key != 0 {
				continue
			}
		}
		return inputShortcut{}, localize.New("Choose a key with modifiers, two modifiers, or an F1–F10 key.")
	}
	if shortcut.mods == modifierCtrl|modifierAlt && shortcut.key == 0 ||
		shortcut.key == 0 && shortcut.mods&(shortcut.mods-1) == 0 ||
		shortcut.mods == 0 && (shortcut.key < ukc.KeyF1 || shortcut.key > ukc.KeyF10) {
		return inputShortcut{}, localize.New("Choose a key with modifiers, two modifiers, or an F1–F10 key. Ctrl+Alt releases the mouse.")
	}
	return shortcut, nil
}

//export msxShortcutKeyName
func msxShortcutKeyName(scan C.int) *C.char {
	key := physicalKey(int(scan))
	if key == ukc.KeyNumpadAdd {
		return C.CString("")
	}
	return C.CString(hostKeyName(key))
}

func (p qtProfile) languageSwitchAvailable(locale string) bool {
	switch msxtext.Locale(p.guestLocale(locale)) {
	case msxtext.Russian, msxtext.Ukrainian, msxtext.Belarusian, msxtext.Japanese:
		return true
	}
	return false
}

func (p qtProfile) keyboardMode(locale string) string {
	mode := p.value("keyboard-mode")
	if mode == "system" || mode == "physical" {
		return mode
	}
	if mode == "shortcut" && p.languageSwitchAvailable(locale) {
		return "shortcut"
	}
	return "system"
}

// The assigned shortcut owns its modifier prefix until the next edge tells
// us whether to send those modifiers to the guest or consume the whole chord.
type shortcutInput struct {
	pending    []ukc.UKC
	down       [256]bool
	suppressed [256]bool
	committed  bool
	modifiers  byte
}

func (s *shortcutInput) feed(m *msx.Machine, event ukc.UKC, shortcut inputShortcut) {
	key, down := event.Code(), !event.Released()
	if s.down[key] == down {
		return
	}
	before := s.modifiers
	s.down[key] = down
	modifier := keyboardModifier(key)
	if modifier != 0 {
		s.modifiers = 0
		for code, held := range s.down {
			if held && !s.suppressed[code] {
				s.modifiers |= keyboardModifier(ukc.UKC(code))
			}
		}
	}
	if s.suppressed[key] {
		if !down {
			s.suppressed[key] = false
		}
		return
	}
	match := down && modifier == 0 && key == shortcut.key && before == shortcut.mods ||
		!down && modifier != 0 && shortcut.key == 0 && before == shortcut.mods && s.modifiers != before
	if !s.committed && match {
		for _, press := range s.pending {
			s.suppressed[press.Code()] = s.down[press.Code()]
		}
		s.suppressed[key] = down
		s.pending = s.pending[:0]
		s.modifiers = 0
		if national, ready := m.NationalLayout(); ready {
			m.SetNationalLayout(!national)
		}
		return
	}
	if !s.committed && down && modifier != 0 && modifier&shortcut.mods != 0 {
		s.pending = append(s.pending, event)
		return
	}
	for _, press := range s.pending {
		m.FeedPhysicalInput(press)
	}
	s.pending = s.pending[:0]
	s.committed = s.modifiers != 0
	m.FeedPhysicalInput(event)
}

func inputAlphabet(r rune) int {
	if unicode.IsLetter(r) {
		if unicode.In(r, unicode.Cyrillic) {
			return 2
		}
		if unicode.In(r, unicode.Latin) {
			return 1
		}
	}
	return 0
}

func (g *qtGuest) syncKeyboardAlphabet(alphabet int) {
	if alphabet == 0 || alphabet == g.keyboardAlphabet || g.session.opts.qtKeyboardMode != "system" {
		return
	}
	switch msxtext.Locale(g.session.opts.locale) {
	case msxtext.Russian, msxtext.Ukrainian, msxtext.Belarusian:
		m := g.session.machine
		if current, ready := m.NationalLayout(); ready {
			g.keyboardAlphabet = alphabet
			if current != (alphabet == 2) {
				m.SetNationalLayout(alphabet == 2)
			}
		}
	}
}

//export msxHostAlphabet
func msxHostAlphabet(handle C.uintptr_t, alphabet, authoritative C.int) C.int {
	g := bridgeGuest(handle)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || !g.focused || g.paused {
		return 0
	}
	if g.session.opts.qtKeyboardMode != "system" {
		return 1
	}
	g.keyboardSourceKnown = authoritative != 0 && alphabet != 0
	g.syncKeyboardAlphabet(int(alphabet))
	if _, ready := g.session.machine.NationalLayout(); !ready && alphabet != 0 {
		return 0
	}
	return 1
}
