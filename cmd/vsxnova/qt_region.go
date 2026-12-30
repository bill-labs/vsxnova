//go:build msxqt

package main

import (
	"maps"
	"slices"

	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
)

func (p qtProfile) regionFields(inherit bool) []qtField {
	var fields []qtField
	add := func(key, label, effective string, choices ...qtChoice) {
		f := qtField{Key: key, Label: label, Group: "region", Value: effective, Choices: choices}
		if inherit && len(choices) > 0 {
			f.InheritedLabel = effective
			for _, choice := range choices {
				if choice.Value == effective {
					f.InheritedLabel = choice.Label
					break
				}
			}
			if p.Values[key] == "" {
				f.Value = ""
			}
			f.Effective = effective
			f.Choices = append([]qtChoice{{"", "Default"}}, choices...)
		}
		fields = append(fields, f)
	}
	languages := []qtChoice{
		{"host", "Interface language"}, {"en", "English"}, {"ru", "Русский"},
		{"uk", "Українська"}, {"be", "Беларуская"}, {"it", "Italiano"}, {"de", "Deutsch"}, {"fr", "Français"},
	}
	if japaneseGuestLocaleAvailable {
		languages = append(languages, qtChoice{string(msxtext.Japanese), "日本語"})
	}
	add("locale", "Machine language", p.value("locale"), languages...)
	add("rtc-zone-mode", "Time zone", p.value("rtc-zone-mode"),
		qtChoice{"saved", "Saved time zone"}, qtChoice{"system", "System time zone"},
		qtChoice{"iana", "Zone from tzdata"}, qtChoice{"offset", "Fixed UTC offset"})
	if !inherit || p.Values["rtc-zone-mode"] != "" {
		switch p.value("rtc-zone-mode") {
		case "iana":
			add("rtc-zone-name", "IANA time zone", p.value("rtc-zone-name"))
		case "offset":
			add("rtc-zone-offset", "UTC offset", p.value("rtc-zone-offset"))
		}
	} else if p.value("rtc-zone-mode") == "iana" {
		fields[len(fields)-1].InheritedLabel = p.value("rtc-zone-name")
	} else if p.value("rtc-zone-mode") == "offset" {
		fields[len(fields)-1].InheritedLabel = p.value("rtc-zone-offset")
	}
	layouts := append([]qtChoice{{"auto", "Automatic"}}, qtKeyboardLayouts...)
	add("keyboard", "Keyboard layout", p.value("keyboard"), layouts...)
	modes := []qtChoice{{"system", "Follow system layout"}, {"physical", "Emulate physical keyboard"}}
	if p.languageSwitchAvailable(p.uiLocale) {
		modes = slices.Insert(modes, 1, qtChoice{"shortcut", "Assign shortcut"})
	}
	mode := p.keyboardMode(p.uiLocale)
	add("keyboard-mode", "Keyboard input mode", mode, modes...)
	if mode == "shortcut" {
		if !inherit || p.Values["keyboard-mode"] != "" || p.regionDefaults["keyboard-mode"] == "" {
			add("keyboard-shortcut", "Language switch shortcut", p.value("keyboard-shortcut"))
		} else {
			fields[len(fields)-1].InheritedLabel = p.value("keyboard-shortcut")
		}
	}
	return fields
}

func (p *qtProfile) setFieldValue(key, value string) {
	if value == "" {
		switch key {
		case "keyboard-mode":
			delete(p.Values, "keyboard-shortcut")
		case "rtc-zone-mode":
			delete(p.Values, "rtc-zone-name")
			delete(p.Values, "rtc-zone-offset")
		}
		switch key {
		case "locale", "keyboard", "keyboard-mode", "rtc-zone-mode":
			delete(p.Values, key)
			return
		}
	}
	p.Values[key] = value
}

func (d *qtDesktop) regionProfile() qtProfile {
	return qtProfile{Values: d.preferences.Region, uiLocale: d.locale}
}

func (d *qtDesktop) setRegionPreference(key, value string) (map[string]any, error) {
	p := d.regionProfile()
	if err := p.setRegion(key, value); err != nil {
		return nil, err
	}
	preferences := d.preferences
	preferences.Region = p.Values
	if err := d.applyPreferences(preferences); err != nil {
		return nil, err
	}
	return map[string]any{"RegionFields": p.regionFields(false)}, nil
}

func (p *qtProfile) setRegion(key, value string) error {
	fields := p.regionFields(false)
	if !slices.ContainsFunc(fields, func(f qtField) bool {
		return f.Key == key && (len(f.Choices) == 0 || slices.ContainsFunc(f.Choices, func(c qtChoice) bool {
			return c.Value == value
		}))
	}) {
		return localize.New("Invalid language or region setting.")
	}
	p.Values = maps.Clone(p.Values)
	if p.Values == nil {
		p.Values = make(map[string]string)
	}
	return p.set(key, value)
}
