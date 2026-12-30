// SPDX-License-Identifier: GPL-3.0-or-later
package dos2

import "strings"

// PathParse is one string operation's result; offsets refer to the unchanged
// input, not a normalized path or a retained directory cursor.
type PathParse struct {
	End, Last    int
	Flags, Drive byte
}

func filenameByte(b byte) bool {
	return b > 0x20 && b != 0x7f && b != 0xff && !strings.ContainsRune(":;.,=+\\<>|/\"[]", rune(b))
}

func volumeByte(b byte) bool {
	return b >= 0x20 && b != 0x7f && b != 0xff && !strings.ContainsRune("/<>|", rune(b))
}

// ParsePath implements 5Bh string syntax without checking drive availability.
func (f *Files) ParsePath(selected byte, raw []byte, volume bool) (PathParse, error) {
	r := PathParse{}
	if f.closed {
		return r, NotOpen
	}
	r.Drive = selected + 1
	if r.Drive < 1 || r.Drive > 8 {
		return r, InvalidDrive
	}
	start := 0
	if len(raw) >= 2 && raw[1] == ':' {
		letter := f.guestUpper(raw[0])
		if letter >= 'A' && letter <= 'Z' {
			r.Drive, r.Flags, start = letter-'A'+1, 4, 2
		}
	}
	r.End, r.Last = start, start
	if volume {
		if r.End < len(raw) && raw[r.End] == ' ' {
			return r, nil
		}
		for r.End < len(raw) {
			b := raw[r.End]
			if !volumeByte(b) {
				break
			}
			r.End++
			if f.leadByte(b) && r.End < len(raw) && raw[r.End] != 0 {
				r.End++
			}
		}
		if r.End > r.Last {
			r.Flags |= 9
		}
		return r, nil
	}
	for {
		r.Last = r.End
		item := f.parseFilename(raw[r.End:])
		r.End += item.End
		r.Flags |= item.Flags
		if r.End == len(raw) || raw[r.End] != '\\' {
			break
		}
		r.Flags = r.Flags&7 | 3
		r.End++
	}
	return r, nil
}

// ParseInput snapshots a string through its first syntactic terminator. The
// parser may stop earlier (for example at a second dot). FFFF is never read.
func (f *Files) ParseInput(read func(uint16) byte, start uint16, path, volume bool) []byte {
	limit := 0xffff
	if path {
		limit = min(limit, int(start)+64)
	}
	raw := make([]byte, 0, 64)
	trail := false
	for address := int(start); address < limit; address++ {
		b := read(uint16(address))
		raw = append(raw, b)
		if b == 0 {
			break
		}
		if trail {
			trail = false
			continue
		}
		trail = f.leadByte(b)
		valid := filenameByte(b) || b == '.' || path && (b == '\\' || len(raw) == 2 && b == ':')
		if volume {
			valid = volumeByte(b)
		}
		if !valid {
			break
		}
	}
	return raw
}
