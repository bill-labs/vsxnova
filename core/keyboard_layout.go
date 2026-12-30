package msx

import (
	"strings"
	"unicode"

	"go.one-one.info/ukc"
)

// KeyboardLayout identifies the matrix wired to the guest PPI.
type KeyboardLayout string

const (
	KeyboardInternational KeyboardLayout = "international"
	KeyboardBritish       KeyboardLayout = "uk"
	KeyboardYamaha        KeyboardLayout = "yamaha"
	KeyboardFrench        KeyboardLayout = "fr"
	KeyboardGerman        KeyboardLayout = "de"
	KeyboardJIS           KeyboardLayout = "jis"
	Keyboard50on          KeyboardLayout = "50on"
)

func (l KeyboardLayout) Valid() bool {
	switch l {
	case KeyboardInternational, KeyboardBritish, KeyboardYamaha, KeyboardFrench, KeyboardGerman, KeyboardJIS, Keyboard50on:
		return true
	}
	return false
}

func (l KeyboardLayout) Japanese() bool { return l == KeyboardJIS || l == Keyboard50on }

func (l KeyboardLayout) BIOSCode() byte {
	switch l {
	case KeyboardJIS, Keyboard50on:
		return 0
	case KeyboardFrench:
		return 2
	case KeyboardBritish:
		return 3
	case KeyboardGerman:
		return 4
	case KeyboardYamaha:
		return 5
	default:
		return 1
	}
}

// Each eight-character group is a PPI row in bit 0 to bit 7 order.
// Entries name PC physical keys by their unshifted US labels. The angle
// bracket denotes the ISO key next to left Shift. A space is an unused cell.
const internationalContacts = "01234567" + "89-=\\[];" + "'`,./<ab" + "cdefghij" + "klmnopqr" + "stuvwxyz"
const japaneseContacts = internationalContacts // PC aliases for ¥, @, [ and ろ.
const yamahaContacts = "9;123456" + "780=-h'v" + "\\.b[,/fi" + "swuapr]o" + "ldxt<zjk" + "yegmc`nq"
const frenchContacts = "01234567" + "89-\\<[];" + "'`,.= ab" + "cdefghij" + "klmnopqr" + "stuvwxyz"
const germanContacts = "01234567" + "89-=<[];" + "'\\,./ ab" + "cdefghij" + "klmnopqr" + "stuvwxyz"

func matrixKeys(l KeyboardLayout) string {
	switch l {
	case KeyboardFrench:
		return frenchContacts
	case KeyboardGerman:
		return germanContacts
	case KeyboardJIS, Keyboard50on:
		return japaneseContacts
	case KeyboardYamaha:
		return yamahaContacts
	default:
		return internationalContacts
	}
}

func matrixHostLabel(key ukc.UKC) byte {
	if key >= ukc.Key0 && key <= ukc.Key9 || key >= ukc.KeyA && key <= ukc.KeyZ {
		return byte(key)
	}
	if key >= ukc.KeyBackquote && key <= ukc.KeySlash {
		return "`-=[]\\;',./"[key-ukc.KeyBackquote]
	}
	if key == ukc.KeyIntlBackslash {
		return '<'
	}
	return 0
}

var commonContacts = map[ukc.UKC]uint16{
	ukc.KeyShiftLeft: msxKeyShift, ukc.KeyShiftRight: msxKeyShift,
	ukc.KeyControlLeft: msxKeyControl, ukc.KeyControlRight: msxKeyControl,
	ukc.KeyAltRight: msxKeyGraph, ukc.KeyAltLeft: msxKeyRus, ukc.KeyCapsLock: msxKeyCaps,
	ukc.KeyF1: msxKeyF1, ukc.KeyF2: msxKeyF2, ukc.KeyF3: msxKeyF3, ukc.KeyF4: msxKeyF4, ukc.KeyF5: msxKeyF5,
	ukc.KeyTab: msxKeyTab, ukc.KeyBackspace: msxKeyBackspace, ukc.KeyEnter: msxKeyEnter,
	ukc.KeyEscape: msxKeyEscape, ukc.KeySpace: msxKeySpace, ukc.KeyDelete: msxKeyDelete,
	ukc.KeyArrowUp: msxKeyUp, ukc.KeyArrowDown: msxKeyDown, ukc.KeyArrowRight: msxKeyRight, ukc.KeyArrowLeft: msxKeyLeft,
	ukc.KeyInsert: msxKeyInsert, ukc.KeyHome: msxKeyHome, ukc.KeyEnd: msxKeySelect, ukc.KeyF12: msxKeyStop,
	ukc.KeyNumpadMultiply: 72, ukc.KeyNumpadAdd: 73, ukc.KeyNumpadDivide: 74,
	ukc.KeyNumpad0: 75, ukc.KeyNumpad1: 76, ukc.KeyNumpad2: 77, ukc.KeyNumpad3: 78, ukc.KeyNumpad4: 79,
	ukc.KeyNumpad5: 80, ukc.KeyNumpad6: 81, ukc.KeyNumpad7: 82, ukc.KeyNumpad8: 83, ukc.KeyNumpad9: 84,
	ukc.KeyNumpadSubtract: 85, ukc.KeyNumpadDecimal: 87, ukc.KeyNumpadEnter: msxKeyEnter,
}

func (l KeyboardLayout) binding(key ukc.UKC, shift bool) uint16 {
	if key >= ukc.KeyF6 && key <= ukc.KeyF10 {
		mapped := msxKeyF1 + uint16(key-ukc.KeyF6)
		if !shift {
			mapped |= msxKeyShiftToggle
		}
		return mapped
	}
	if l == KeyboardFrench && key == ukc.KeySlash {
		return 8 // The PC AZERTY ! key is the MSX !/8 contact.
	}
	if l == KeyboardGerman && key == ukc.KeyBackquote {
		return 11 // An ANSI host can reach the same dead key from the left.
	}
	if l.Japanese() && key == ukc.KeySwitchLanguage {
		return msxKeyRus
	}
	if key == ukc.KeyPageDown && (l.Japanese() || l == KeyboardInternational || l == KeyboardBritish) {
		return 0x15 // Make the extra key reachable on an ANSI PC keyboard.
	}
	if index, ok := commonContacts[key]; ok {
		return index
	}
	if label := matrixHostLabel(key); label != 0 {
		if index := strings.IndexByte(matrixKeys(l), label); index >= 0 {
			return uint16(index)
		}
	}
	return msxKeyNone
}

// HostContact returns the matrix contact wired to a physical host key.
func (l KeyboardLayout) HostContact(key ukc.UKC) (byte, bool) {
	mapped := l.binding(key, false)
	return byte(mapped), mapped != msxKeyNone
}

// ContactLegend describes what is printed on the selected guest keyboard.
func (l KeyboardLayout) ContactLegend(index byte) string {
	if index >= 48 {
		if index == msxKeyRus {
			switch l {
			case KeyboardYamaha:
				return "РУС"
			case KeyboardJIS, Keyboard50on:
				return "かな"
			default:
				return "CODE"
			}
		}
		names := [...]string{"SHIFT", "CTRL", "GRAPH", "CAPS", "", "F1", "F2", "F3", "F4", "F5", "ESC", "TAB", "STOP", "BS", "SELECT", "RETURN", "SPACE", "HOME", "INS", "DEL", "←", "↑", "↓", "→", "*", "+", "/", "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "-", ",", "."}
		if int(index)-48 < len(names) {
			return names[index-48]
		}
		return ""
	}
	var normal, shifted rune
	if r, ok := l.LatinCharacter(index, false); ok {
		normal = r
		shifted, _ = l.LatinCharacter(index, true)
	} else if l == KeyboardYamaha {
		normal = []rune(")+!\"#¤%&'($=-h*v\\>b@<?fiswuapr[oldxt]zjkyegmc|nq")[index]
		shifted = rune("9;123456780_^H:V\\.B@,/FISWUAPR{OLDXT}ZJKYEGMC~NQ"[index])
	} else {
		if index == 0x15 {
			return "DEAD"
		}
		normal = rune(internationalContacts[index])
		shifted = rune(")!@#$%^&*(_+|{}:\"~<>? ABCDEFGHIJKLMNOPQRSTUVWXYZ"[index])
	}
	legend := string(unicode.ToUpper(normal))
	if normal == 0 {
		legend = ""
	}
	if shifted != 0 && shifted != unicode.ToUpper(normal) {
		legend = strings.TrimSpace(legend + " " + string(shifted))
	}
	if l.Japanese() {
		legend = strings.TrimSpace(legend + " " + string(directKana(index, false, l == KeyboardJIS, false)))
	}
	if l == KeyboardYamaha {
		if national := []rune("            ЪХ ЖЭ БЮ  ФИСВУАПРШОЛДЬТЩЗЙКЫЕГМЦЧНЯ")[index]; national != ' ' {
			legend += " " + string(national)
		}
	}
	return legend
}

// LatinCharacter returns the documented base or shifted legend for the
// selected contact. Dead keys are handled separately by the composer.
func (l KeyboardLayout) LatinCharacter(index byte, shift bool) (rune, bool) {
	if index >= 48 {
		return 0, false
	}
	if l == KeyboardBritish && index == 0x11 && !shift {
		return '£', true
	}
	var normal, shifted string
	switch l {
	case KeyboardFrench:
		normal = "à&é\"'(§è!ç)-<¨$mù#;:= qbcdefghijkl,noparstuvzxyw"
		shifted = "0123456789°_>^*M%£./+ QBCDEFGHIJKL?NOPARSTUVZXYW"
	case KeyboardGerman:
		normal = "0123456789ß´<ü+öä#,.- abcdefghijklmnopqrstuvwxzy"
		shifted = "=!\"§$%&/()?`>Ü*ÖÄ^;:_ ABCDEFGHIJKLMNOPQRSTUVWXZY"
	case KeyboardJIS, Keyboard50on:
		normal = "0123456789-^\\@[;:],./ abcdefghijklmnopqrstuvwxyz"
		shifted = " !\"#$%&'()=~|`{+*}<>?_ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	default:
		return 0, false
	}
	plane := normal
	if shift {
		plane = shifted
	}
	r := []rune(plane)[index]
	if r == ' ' {
		return 0, true
	}
	return r, true
}

// DeadKey returns the combining mark selected on the physical accent key.
func (l KeyboardLayout) DeadKey(index byte, shift, code bool) rune {
	switch {
	case (l == KeyboardInternational || l == KeyboardBritish) && index == 0x15:
		if code && shift {
			return '\u0308'
		}
		if code {
			return '\u0302'
		}
		if shift {
			return '\u0301'
		}
		return '\u0300'
	case l == KeyboardFrench && index == 0x0d:
		if shift {
			return '\u0308'
		}
		return '\u0302'
	case l == KeyboardGerman && index == 0x0b:
		if shift {
			return '\u0300'
		}
		return '\u0301'
	}
	return 0
}
