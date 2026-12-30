//go:build msxqt

package main

import (
	"path/filepath"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/firmware"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/ukc"
)

type diagramKey struct {
	Legend string
	Hosts  []string
	Width  float64
}

func (p qtProfile) keyboardDiagram(locale string) map[string]any {
	layout := msx.KeyboardLayout(p.value("keyboard"))
	if !layout.Valid() {
		var roms msx.ROMSet
		language := msxtext.Locale(p.guestLocale(locale))
		if language == msxtext.English && p.value("firmware") == "native" && p.romRoot != "" {
			model := p.value("machine")
			if model == "msx2plus" {
				model = "msx2p"
			}
			roms.BIOS, _ = readImage(filepath.Join(p.romRoot, model, "bios.rom"), msx.PageSize)
		}
		layout = firmware.DefaultKeyboard(roms, language)
	}
	rows := mapKeyboardRows(layout)
	return map[string]any{"Rows": rows}
}

func mapKeyboardRows(layout msx.KeyboardLayout) [][]diagramKey {
	// Use PC position names to reference the shared bindings, then display
	// the guest's legends. The Yamaha top row follows the Cyrillic positions.
	letters := []string{"qwertyuiop[]", "asdfghjkl;'\\", "zxcvbnm,./"}
	if layout == msx.KeyboardYamaha {
		letters = []string{"jcukeng]<zh-", "fywaproldv\\", "qcsmitxb[,./"}
	}
	row := func(keys string) []ukc.UKC {
		var result []ukc.UKC
		for _, key := range keys {
			if key == '<' {
				result = append(result, ukc.KeyIntlBackslash)
				continue
			}
			code := ukc.UKC(key)
			for host, label := range hostKeyNames {
				if string(key) == label {
					code = host
					break
				}
			}
			result = append(result, code)
		}
		return result
	}
	var rows = [][]ukc.UKC{
		{ukc.KeyEscape, ukc.KeyF1, ukc.KeyF2, ukc.KeyF3, ukc.KeyF4, ukc.KeyF5, ukc.KeyF12, ukc.KeyHome, ukc.KeyInsert, ukc.KeyDelete, ukc.KeyEnd},
		append(row("`1234567890-="), ukc.KeyBackspace),
		append([]ukc.UKC{ukc.KeyTab}, row(letters[0])...),
		append(append([]ukc.UKC{ukc.KeyCapsLock}, row(letters[1])...), ukc.KeyEnter),
		append(append([]ukc.UKC{ukc.KeyShiftLeft, ukc.KeyIntlBackslash}, row(letters[2])...), ukc.KeyArrowUp),
		{ukc.KeyControlLeft, ukc.KeyAltRight, ukc.KeySpace, ukc.KeyAltLeft, ukc.KeyArrowLeft, ukc.KeyArrowDown, ukc.KeyArrowRight},
	}
	// All layout-specific remappings participate, including aliases. A key
	// without a host assignment remains visible with an empty list.
	var hosts [88][]string
	for key := ukc.UKC(1); key < 256; key++ {
		pin, ok := layout.HostContact(key)
		if name := hostKeyName(key); ok && name != "" && int(pin) < len(hosts) {
			hosts[pin] = append(hosts[pin], name)
		}
	}
	var diagram [][]diagramKey
	var placed [88]bool
	for _, keys := range rows {
		var line []diagramKey
		for _, key := range keys {
			pin, ok := layout.HostContact(key)
			if !ok || placed[pin] {
				continue
			}
			width := 1.0
			switch key {
			case ukc.KeySpace:
				width = 6
			case ukc.KeyShiftLeft, ukc.KeyBackspace, ukc.KeyEnter, ukc.KeyCapsLock:
				width = 1.55
			}
			placed[pin] = true
			legend := layout.ContactLegend(pin)
			if key >= ukc.KeyF1 && key <= ukc.KeyF5 {
				legend += "/" + hostKeyName(key+5)
			}
			line = append(line, diagramKey{legend, hosts[pin], width})
		}
		diagram = append(diagram, line)
	}
	var extra []diagramKey
	for pin := 0; pin < 48; pin++ {
		if legend := layout.ContactLegend(byte(pin)); !placed[pin] && legend != "" {
			extra = append(extra, diagramKey{legend, hosts[pin], 1})
		}
	}
	if len(extra) != 0 {
		diagram = append(diagram, extra)
	}
	for _, pins := range [][]byte{{72, 73, 74, 85}, {82, 83, 84}, {79, 80, 81}, {76, 77, 78}, {75, 86, 87}} {
		var line []diagramKey
		for _, pin := range pins {
			line = append(line, diagramKey{layout.ContactLegend(pin), hosts[pin], 1})
		}
		diagram = append(diagram, line)
	}
	return diagram
}
