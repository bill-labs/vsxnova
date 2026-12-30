// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import (
	"go.one-one.info/dos83"
)

// FilenameParse is one operation's expanded filename and input-relative end.
// Flags include the parsed-character bit returned by original DOS2 2.20;
// that observed bit differs from the manual's statement about PFILE bit0.
type FilenameParse struct {
	Name  dos83.Name
	End   int
	Flags byte
}

func (f *Files) parseFilename(raw []byte) FilenameParse {
	var r FilenameParse
	for i := range r.Name {
		r.Name[i] = ' '
	}
	// Dot directory components are whole names, rather than extensions.
	if len(raw) != 0 && raw[0] == '.' {
		n := 1
		if len(raw) > 1 && raw[1] == '.' {
			n = 2
		}
		if n == len(raw) || raw[n] != '.' && !filenameByte(raw[n]) {
			copy(r.Name[:], raw[:n])
			r.End, r.Flags = n, 1|8|64
			if n == 2 {
				r.Flags |= 128
			}
			return r
		}
	}
	part := func(base, size int, specified byte) {
		position := 0
		for r.End < len(raw) && filenameByte(raw[r.End]) {
			b := raw[r.End]
			r.End++
			r.Flags |= 1 | specified
			if f.leadByte(b) && r.End < len(raw) && raw[r.End] != 0 {
				if position+1 < size {
					r.Name[base+position], r.Name[base+position+1] = b, raw[r.End]
				}
				position += 2
				r.End++
				continue
			}
			if b == '*' || b == '?' {
				r.Flags |= 32
			}
			if b == '*' {
				for position < size {
					r.Name[base+position] = '?'
					position++
				}
			} else if position < size {
				r.Name[base+position] = f.guestUpper(b)
				position++
			}
		}
	}
	part(0, 8, 8)
	if r.End < len(raw) && raw[r.End] == '.' {
		r.End++
		r.Flags |= 16
		part(8, 3, 0)
	}
	return r
}

// ParseFilename implements 5Ch's string-only expansion. Truncation and wildcard
// expansion do not perform host name resolution or modify the source string.
func (f *Files) ParseFilename(raw []byte) (FilenameParse, error) {
	if f.closed {
		return FilenameParse{}, NotOpen
	}
	return f.parseFilename(raw), nil
}
