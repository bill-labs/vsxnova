package vsx

import (
	"bytes"
	"strings"

	msxtext "go.one-one.info/vsxnova/text"
)

// InitialCPMFCBs follows the CCP's two successive scans of the encoded
// command tail. A slash belongs to the name (e.g. STAT's $R/O switch).
func InitialCPMFCBs(tail []byte) [2][12]byte {
	var fcbs [2][12]byte
	for i := range fcbs {
		fcb := &fcbs[i]
		tail = bytes.TrimLeft(tail, " ")
		if len(tail) >= 2 && tail[1] == ':' {
			fcb[0] = tail[0] - 'A' + 1
			tail = tail[2:]
		}
		tail = cpmFCBField(fcb[1:9], tail)
		if len(tail) > 0 && tail[0] == '.' {
			tail = cpmFCBField(fcb[9:], tail[1:])
		} else {
			copy(fcb[9:], "   ")
		}
	}
	return fcbs
}

func cpmFCBField(field, tail []byte) []byte {
	end := bytes.IndexAny(tail, " =_.:;<>")
	if end < 0 {
		end = len(tail)
	}
	part := tail[:end]
	fill := byte(' ')
	if star := bytes.IndexByte(part, '*'); star >= 0 {
		part, fill = part[:star], '?'
	}
	for i := copy(field, part); i < len(field); i++ {
		field[i] = fill
	}
	return tail[end:]
}

// InitialFCB encodes the DOS drive and padded name shared by COMMAND.COM
// argument setup and Disk BASIC wildcard lookup.
func InitialFCB(codec *msxtext.Codec, arg string) [12]byte {
	result := [12]byte{0, ' ', ' ', ' ', ' ', ' ', ' ', ' ', ' ', ' ', ' ', ' '}
	blank := result
	arg = strings.ToUpper(arg)
	if len(arg) >= 2 && arg[1] == ':' {
		drive := arg[0]
		if drive < 'A' || drive > 'H' {
			return blank
		}
		result[0], arg = drive-'A'+1, arg[2:]
	}
	parts := strings.Split(arg, ".")
	if len(parts) > 2 || parts[0] == "" {
		return blank
	}
	for part, text := range parts {
		dst := result[1:9]
		if part == 1 {
			dst = result[9:12]
		}
		index := 0
		for _, r := range text {
			if r == '*' {
				for i := index; i < len(dst); i++ {
					dst[i] = '?'
				}
				break
			}
			glyph, ok := codec.Glyph(r)
			if !ok || index >= len(dst) || glyph <= ' ' || strings.ContainsRune("/\\:;=,+[]<>|\"", r) {
				return blank
			}
			dst[index] = glyph
			index++
		}
	}
	return result
}
