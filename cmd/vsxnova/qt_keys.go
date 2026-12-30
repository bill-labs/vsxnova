//go:build msxqt

package main

import "go.one-one.info/ukc"

// XKB native scan codes are evdev key numbers plus eight on the Linux Qt
// backends. Translate physical keys so the guest can apply its own layout.
func physicalKey(scan int) ukc.UKC {
	key := scan - 8
	switch {
	case key >= 2 && key <= 11:
		return ukc.UKC("1234567890"[key-2])
	case key >= 16 && key <= 25:
		return ukc.UKC("qwertyuiop"[key-16])
	case key >= 30 && key <= 38:
		return ukc.UKC("asdfghjkl"[key-30])
	case key >= 44 && key <= 50:
		return ukc.UKC("zxcvbnm"[key-44])
	case key >= 59 && key <= 68:
		return ukc.KeyF1 + ukc.UKC(key-59)
	}
	return specialKeys[key]
}

var specialKeys = map[int]ukc.UKC{
	1: ukc.KeyEscape, 12: ukc.KeyMinus, 13: ukc.KeyEqual, 14: ukc.KeyBackspace, 15: ukc.KeyTab,
	26: ukc.KeyBracketLeft, 27: ukc.KeyBracketRight, 28: ukc.KeyEnter, 29: ukc.KeyControlLeft,
	39: ukc.KeySemicolon, 40: ukc.KeyQuote, 41: ukc.KeyBackquote, 42: ukc.KeyShiftLeft, 43: ukc.KeyBackslash,
	51: ukc.KeyComma, 52: ukc.KeyPeriod, 53: ukc.KeySlash, 54: ukc.KeyShiftRight, 55: ukc.KeyNumpadMultiply,
	56: ukc.KeyAltLeft, 57: ukc.KeySpace, 58: ukc.KeyCapsLock,
	69: ukc.KeyNumLock, 70: ukc.KeyScrollLock, 71: ukc.KeyNumpad7, 72: ukc.KeyNumpad8, 73: ukc.KeyNumpad9,
	74: ukc.KeyNumpadSubtract, 75: ukc.KeyNumpad4, 76: ukc.KeyNumpad5, 77: ukc.KeyNumpad6, 78: ukc.KeyNumpadAdd,
	79: ukc.KeyNumpad1, 80: ukc.KeyNumpad2, 81: ukc.KeyNumpad3, 82: ukc.KeyNumpad0, 83: ukc.KeyNumpadDecimal,
	86: ukc.KeyIntlBackslash, 87: ukc.KeyF11, 88: ukc.KeyF12,
	89: ukc.KeyIntlBackslash, 93: ukc.KeySwitchLanguage,
	96: ukc.KeyNumpadEnter, 97: ukc.KeyControlRight, 98: ukc.KeyNumpadDivide, 99: ukc.KeySysRq,
	100: ukc.KeyAltRight, 102: ukc.KeyHome, 103: ukc.KeyArrowUp, 104: ukc.KeyPageUp,
	105: ukc.KeyArrowLeft, 106: ukc.KeyArrowRight, 107: ukc.KeyEnd, 108: ukc.KeyArrowDown,
	109: ukc.KeyPageDown, 110: ukc.KeyInsert, 111: ukc.KeyDelete, 119: ukc.KeyPause, 124: ukc.KeyBackslash,
	125: ukc.KeyMetaLeft, 126: ukc.KeyMetaRight,
}
