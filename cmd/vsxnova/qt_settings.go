//go:build msxqt

package main

import "go.one-one.info/vsxnova/internal/localize"

type qtSettingsDraft struct {
	preferences qtPreferences
	locale      string
}

func (d *qtDesktop) settingsDescription() map[string]any {
	return map[string]any{"Language": d.preferences.Language, "MachinesDirectory": d.machinesDirectory(),
		"DefaultMachinesDirectory": d.defaultMachinesDirectory, "RegionFields": d.regionProfile().regionFields(false),
		"ROMDirectory": d.romDirectory(), "DefaultROMDirectory": d.defaultROMDirectory}
}

func (d *qtDesktop) editSettingsDraft(action, a, b string) (map[string]any, error) {
	draft := d.settingsDraft
	if draft == nil {
		return nil, localize.New("The settings proposal is no longer available.")
	}
	region := qtProfile{Values: draft.preferences.Region, uiLocale: draft.locale}
	switch action {
	case "settings-draft-language":
		if a != "system" && !qtLocalePattern.MatchString(a) || !qtLocalePattern.MatchString(b) {
			return nil, localize.New("Invalid language or region setting.")
		}
		draft.preferences.Language, draft.locale, region.uiLocale = a, b, b
	case "settings-draft-region":
		if err := region.setRegion(a, b); err != nil {
			return nil, err
		}
		draft.preferences.Region = region.Values
	case "settings-draft-keyboard":
		return region.keyboardDiagram(draft.locale), nil
	case "settings-draft-save":
		p := draft.preferences
		var err error
		if p.MachinesDirectory, err = qtCheckMachinesDirectory(a); err != nil {
			return nil, err
		}
		p.ROMDirectory = b
		if b != "" {
			if p.ROMDirectory, err = qtCheckROMDirectory(b); err != nil {
				return nil, err
			}
		}
		if p.ROMDirectory != d.preferences.ROMDirectory && d.compatibility != nil {
			return nil, localize.New("Confirm or cancel the proposed settings first.")
		}
		if err := d.applyPreferences(p); err != nil {
			return nil, err
		}
		d.settingsDraft = nil
		return map[string]any{"Language": p.Language}, nil
	}
	return map[string]any{"RegionFields": region.regionFields(false)}, nil
}
