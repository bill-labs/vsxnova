package msxtext

import "golang.org/x/text/unicode/norm"

// Composer owns only a pending dead accent. Both native KEYCOD and host-decoded
// input use the machine's same instance; locale/font and BIOS locks stay fixed.
type Composer struct{ pending rune }

func DeadSpacing(r rune) (rune, bool) {
	switch r {
	case '\u0300':
		return '`', true
	case '\u0301':
		return '´', true
	case '\u0302':
		return '^', true
	case '\u0308':
		return '¨', true
	}
	return r, false
}

func (c *Composer) Pending() bool { return c.pending != 0 }

func (c *Composer) Reset() { c.pending = 0 }

func (c *Composer) Feed(codec *Codec, r rune) []rune {
	previous := c.pending
	if _, dead := DeadSpacing(r); dead {
		c.pending = r
		if previous == r {
			c.pending = 0
		}
		if previous != 0 {
			spacing, _ := DeadSpacing(previous)
			return []rune{spacing}
		}
		return nil
	}
	c.pending = 0
	if previous == 0 {
		return []rune{r}
	}
	spacing, _ := DeadSpacing(previous)
	if r == ' ' {
		return []rune{spacing}
	}
	combined := []rune(norm.NFC.String(string([]rune{r, previous})))
	if len(combined) == 1 {
		if _, ok := codec.Glyph(combined[0]); ok {
			return combined
		}
	}
	return []rune{spacing, r}
}
