package msxtext

import "go.one-one.info/ukc"

// LayoutChord recognizes a modifier-only Ctrl+Shift release, once per chord.
// A character or a focus reset cancels it; left/right modifiers stay distinct.
type LayoutChord struct {
	modifiers uint8
	used      bool
}

func (c *LayoutChord) Reset() { *c = LayoutChord{} }

func (c *LayoutChord) Feed(event ukc.UKC) bool {
	if !event.IsRaw() {
		return false
	}
	var mask uint8
	switch event.Code() {
	case ukc.KeyControlLeft:
		mask = 1
	case ukc.KeyControlRight:
		mask = 2
	case ukc.KeyShiftLeft:
		mask = 4
	case ukc.KeyShiftRight:
		mask = 8
	default:
		if !event.Released() {
			c.used = true
		}
		return false
	}
	before := c.modifiers
	if event.Released() {
		c.modifiers &^= mask
		if before&mask != 0 && before&3 != 0 && before&12 != 0 && !c.used {
			c.used = true
			return true
		}
	} else {
		if before == 0 {
			c.used = false
		}
		c.modifiers |= mask
	}
	return false
}
