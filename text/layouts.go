package msxtext

import (
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"unicode"

	"go.one-one.info/ukc"
)

// The portable 47-key profiles use QWERTZ, AZERTY and Italian QWERTY.
// Combining characters designate dead keys. AltGr comma/period provide
// angle brackets for hosts with ANSI keyboards.
// Empty AltGr cells retain MSX GRAPH instead of producing a second text stream.
//
//go:embed layouts.json
var layoutJSON []byte

var languageOverrides = loadLanguageOverrides()

func loadLanguageOverrides() map[string]map[string][]string {
	var data map[string]map[string][]string
	if err := json.Unmarshal(layoutJSON, &data); err != nil {
		panic(err)
	}
	return data
}

func caseRune(r rune, caps bool) rune {
	if !caps {
		return r
	}
	if r == 'ß' {
		return 'ẞ'
	}
	if r == 'ẞ' {
		return 'ß'
	}
	upper := unicode.ToUpper(r)
	if upper != r {
		return upper
	}
	return unicode.ToLower(r)
}

func profileKey(tag string, key ukc.UKC, shift, caps, altgr bool) (rune, bool) {
	d := ukc.NewDecoder()
	physical, ok := d.ToCharacter(ukc.TypeSpecial | key).Rune()
	if !ok {
		return 0, false
	}
	levels := languageOverrides[tag][string(physical)]
	level := 0
	if shift {
		level++
	}
	if altgr {
		level += 2
	}
	if level < len(levels) && levels[level] != "" {
		runes := []rune(levels[level])
		if len(runes) != 1 {
			panic("msx: invalid language layout cell")
		}
		return caseRune(runes[0], caps), true
	}
	if altgr {
		return 0, false
	}
	flags := ukc.TypeSpecial
	if shift {
		flags |= ukc.ModShift
	}
	if caps {
		flags |= ukc.ModCapsLock
	}
	if tag == "uk" {
		d = ukc.NewDecoder(ukc.BuiltinLayouts()...)
		d.LockLayout(d.LayoutIndex(tag))
	}
	return d.ToCharacter(flags | key).Rune()
}

func languageLayouts() []ukc.Layout {
	var layouts []ukc.Layout
	for _, layout := range ukc.BuiltinLayouts() {
		if _, overridden := languageOverrides[layout.Tag()]; !overridden {
			layouts = append(layouts, layout)
		}
	}
	for _, tag := range []string{"de", "fr", "it", "uk"} {
		blob := make([]byte, 8+ukc.LayoutKeyCount*ukc.LayoutPlanes*2)
		copy(blob, "ZKBL")
		binary.LittleEndian.PutUint16(blob[4:], ukc.LayoutVersion)
		binary.LittleEndian.PutUint16(blob[6:], ukc.LayoutKeyCount)
		keys := make([]ukc.UKC, 0, ukc.LayoutKeyCount)
		for key := ukc.Key0; key <= ukc.Key9; key++ {
			keys = append(keys, key)
		}
		for key := ukc.KeyA; key <= ukc.KeyZ; key++ {
			keys = append(keys, key)
		}
		for key := ukc.KeyBackquote; key <= ukc.KeySlash; key++ {
			keys = append(keys, key)
		}
		for i, key := range keys {
			for plane := range ukc.LayoutPlanes {
				r, _ := profileKey(tag, key, plane&1 != 0, plane&2 != 0, plane&4 != 0)
				binary.LittleEndian.PutUint16(blob[8+(i*8+plane)*2:], uint16(r))
			}
		}
		layout, err := ukc.ParseLayout(tag, blob)
		if err != nil {
			panic(err)
		}
		layouts = append(layouts, layout)
	}
	return layouts
}

var allLanguageLayouts = languageLayouts()
