//go:build msxqt

package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const qtROMDirectoryKey = "rom-directory"

type qtSettingChange struct {
	Key, Label, Before, After string
}

type qtROMRequirement struct {
	Key, Path, Picker string
	DownloadURL       string `json:",omitempty"`
	Collection        bool   `json:",omitempty"`
}

type qtCompatibilityOption struct {
	Label    string
	Changes  []qtSettingChange
	ROM      *qtROMRequirement
	profile  qtProfile
	checkROM bool
}

type qtCompatibilityProposal struct {
	key     string
	options []qtCompatibilityOption
}

func (d *qtDesktop) changeDraftField(key, value, deviceName string) (map[string]any, error) {
	requested := *d.draft
	requested.Values = maps.Clone(requested.Values)
	var err error
	if slices.Contains(qtPortKeys[:], key) {
		err = requested.setInputPort(key, value, deviceName)
	} else {
		err = requested.set(key, value)
	}
	if err != nil {
		return nil, err
	}
	return d.checkDraftChange(key, requested)
}

// A draft needs the board and its role for slot and ROM checks. The user
// can only enter the endpoint after selecting the connection that reveals it.
// Check the complete, unmodified link when saving or launching the machine.
func (p qtProfile) compatibilityOptions(locale string) (options, error) {
	if p.value("adapter") != "off" {
		p.Values = maps.Clone(p.Values)
		p.Values["serial-backend"] = "off"
		p.Values["classroom-backend"] = "off"
	}
	opts, _, err := p.launchOptions(locale)
	return opts, err
}

func (d *qtDesktop) checkDraftChange(key string, requested qtProfile) (map[string]any, error) {
	before := *d.draft
	next := requested
	next.Values = maps.Clone(requested.Values)
	next.resolveCompatibility(key)
	if next.ID == "" && before.value("machine") != next.value("machine") {
		next.Name = d.availableMachineName(qtMachineModelName(next.value("machine")))
	}

	// Where practical, let the user keep IDE media or keep slot 1 available.
	candidates := []qtCompatibilityOption{{profile: next}}
	if key == "adapter" && requested.classroomAdapter() &&
		requested.value("disks") == "images" && requested.value("disk") == "nextor" &&
		(requested.value("ide-1") != "" || requested.value("ide-2") != "") {
		sunrise := next
		sunrise.Values = maps.Clone(next.Values)
		sunrise.Values["disk"] = "sunrise"
		sunrise.resolveSunriseSlot("disk")
		candidates[0].Label = "dos1"
		candidates = append(candidates, qtCompatibilityOption{Label: "sunrise", profile: sunrise})
	}

	var options []qtCompatibilityOption
	var firstError error
	for _, option := range candidates {
		opts, err := option.profile.compatibilityOptions(d.locale)
		if err != nil {
			if firstError == nil {
				firstError = err
			}
			continue
		}
		option.checkROM = before.needsROMCheck(option.profile) || qtSlotSetting(key) ||
			isQtDriveKey(key) && before.hasLogicalDrives() != option.profile.hasLogicalDrives()
		if option.checkROM {
			option.ROM, err = option.profile.configureSlots(opts, key != "expand-slot1")
			if err != nil {
				if firstError == nil {
					firstError = err
				}
				continue
			}
		}
		option.Changes = before.compatibilityChanges(option.profile, key)
		forced := !maps.Equal(requested.Values, option.profile.Values)
		if len(candidates) == 1 && option.ROM == nil && !forced &&
			!slices.ContainsFunc(option.Changes, func(change qtSettingChange) bool {
				return change.Key != key && !(isQtDriveKey(key) && change.Key == key+"-controller")
			}) {
			*d.draft = option.profile
			return map[string]any{"Profile": d.draft.describe()}, nil
		}
		options = append(options, option)
	}
	if len(options) == 0 {
		return nil, firstError
	}
	d.compatibility = &qtCompatibilityProposal{key: key, options: options}
	return map[string]any{"Compatibility": options}, nil
}

func (p qtProfile) resolveCompatibility(key string) {
	v := p.value
	if v("disks") == "vsx" && p.Values["disk-basic"] == "on" && v("firmware") == "builtin" {
		if key == "disk-basic" {
			p.Values["firmware"] = "native"
		} else if key == "firmware" {
			p.Values["disk-basic"] = "off"
		}
	}
	if p.classroomAdapter() {
		switch {
		case key == "firmware" && v("firmware") == "builtin",
			key == "disk-basic" && v("disk-basic") == "off",
			key == "disk" && v("disk") == "nextor",
			key == "sfg" && v("sfg") != "off":
			p.Values["adapter"] = "off"
		default:
			if v("firmware") == "builtin" {
				p.Values["firmware"] = "native"
				if v("disks") == "images" {
					p.Values["disk"] = "dos1"
				}
			}
			if v("disks") == "vsx" && v("disk-basic") != "on" {
				p.Values["disk-basic"] = "on"
			}
			if v("disk") == "nextor" {
				p.Values["disk"] = "dos1"
			}
			if v("sfg") != "off" {
				p.Values["sfg"] = "off"
			}
		}
	}
	if v("disks") == "vsx" && v("disk-basic") == "on" && v("compat") == "cpm22" {
		p.Values["compat"] = "dos1"
	}
	if v("sfg") != "off" && v("adapter") == "svi" {
		if key == "adapter" {
			p.Values["sfg"] = "off"
		} else {
			p.Values["adapter"] = "off"
		}
	}
	if v("mmm") == "on" && v("ethernet") == "denyonet" {
		if key == "mmm" {
			p.Values["ethernet"] = "off"
		} else {
			p.Values["mmm"] = "off"
		}
	}
	if ports := p.inputPorts(); ports[0] == ports[1] && ports[0] != "auto" && ports[0] != "off" {
		other := "port-2"
		if key == other {
			other = "port-1"
		}
		_ = p.setInputPort(other, "off", "")
	}
	if p.usesCBIOSNextor() {
		if ram, err := strconv.Atoi(v("ram")); err == nil && ram < cbiosNextorMinRAM {
			p.Values["ram"] = strconv.Itoa(cbiosNextorMinRAM)
		}
	}
	if v("disks") == "vsx" {
		p.resolveDriveControllers(key)
	}
	p.resolveSunriseSlot(key)
}

func (p qtProfile) resolveSunriseSlot(key string) {
	if p.value("disk") != "sunrise" {
		return
	}
	// The current Sunrise layout masks the slot options. The draft's raw
	// value records which option the user wants to turn on.
	requestSlot := (key == "expand-slot1" || key == "removable-cartridge") && p.Values[key] == "on"
	if !requestSlot && key != "disk" && key != "disks" && key != "firmware" {
		return
	}
	for _, setting := range [...]string{"expand-slot1", "removable-cartridge"} {
		if setting != key && p.Values[setting] == "on" {
			p.Values[setting] = "off"
		}
	}
	if requestSlot {
		p.Values["disk"] = "dos1"
		if !p.classroomAdapter() && (p.value("ide-1") != "" || p.value("ide-2") != "") {
			p.Values["disk"] = "nextor"
		}
	}
}

func (p qtProfile) resolveDriveControllers(key string) {
	changed := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(key, "-controller"), "-bus"), "-port")
	if !isQtDriveKey(changed) {
		return
	}
	v := p.value
	controller := v(changed + "-controller")
	if v(changed) == "" || controller == "" {
		return
	}
	floppy := controller == "virt" && v(changed+"-bus") == "floppy"
	port := v(changed + "-port")
	for _, letter := range qtDriveLetters {
		drive := "drive-" + string(letter)
		other := v(drive + "-controller")
		if drive == changed || v(drive+"-type") != "image" || other == "" {
			continue
		}
		otherFloppy := other == "virt" && v(drive+"-bus") == "floppy"
		otherPort := v(drive + "-port")
		sameImage := p.sameDriveImage(drive, p.resolvePath(v(changed)))
		differentIDEControllers := !floppy && !otherFloppy && controller != other
		differentPortsForSameImage := sameImage && (floppy != otherFloppy || port != "" && otherPort != "" && port != otherPort)
		occupiedPort := !sameImage && floppy == otherFloppy && port != "" && port == otherPort
		if differentIDEControllers || differentPortsForSameImage || occupiedPort {
			if v(drive) == "" {
				p.setLogicalMedium(drive, "", vsxImageSpec{})
			} else {
				p.Values[drive+"-controller"] = ""
			}
		}
	}
}

func (p qtProfile) needsROMCheck(next qtProfile) bool {
	return next.value("firmware") == "native" && (p.value("firmware") != "native" ||
		p.value("machine") != next.value("machine")) ||
		next.value("disk-basic") == "on" && p.value("disk-basic") != "on" ||
		(next.value("disk") == "sunrise" || next.value("disk") == "nextor") && p.value("disk") != next.value("disk") ||
		next.value("adapter") != "off" && p.value("adapter") != next.value("adapter") ||
		next.value("sfg") != "off" && p.value("sfg") != next.value("sfg")
}

func qtSlotSetting(key string) bool {
	switch key {
	case "machine", "firmware", "disks", "disk-basic", "disk", "sunrise-floppy", "controller", "adapter", "role",
		"sfg", "sfg-01-rom", "sfg-05-rom", "msx-audio", "msx-audio-model", "msx-audio-rom", "fs-ca1-rom",
		"mmm", "ethernet", "gr8net-rom", "expand-slot1", "removable-cartridge", "floppy-1", "floppy-2",
		"scc-snatcher", "scc-sd-snatcher", "scc-expanded":
		return true
	}
	return false
}

// configureSlots is called from the editor, including when a draft is saved.
func (p *qtProfile) configureSlots(opts options, offerExpansion bool) (*qtROMRequirement, error) {
	roms, err := readROMs(opts)
	if err != nil {
		return qtMissingROM(opts, err)
	}
	if p.SlotPlan != nil && roms.ValidateSlots(*p.SlotPlan) == nil {
		return nil, nil
	}
	plan, err := roms.PlanSlots()
	var capacity *msx.SlotCapacityError
	if offerExpansion && !opts.expandCartridgeSlot && opts.disk != "sunrise" && errors.As(err, &capacity) {
		roms.ExpandCartridgeSlot = true
		if expanded, expandedErr := roms.PlanSlots(); expandedErr == nil {
			p.Values["expand-slot1"] = "on"
			plan, err = expanded, nil
		}
	}
	if err != nil {
		return nil, err
	}
	p.SlotPlan = &plan
	return nil, nil
}

func qtMissingROM(opts options, err error) (*qtROMRequirement, error) {
	if errors.Is(err, errFSCA1ROM) {
		return &qtROMRequirement{Key: "fs-ca1-rom", Path: fsCA1FirmwareROM, Picker: "file", Collection: true}, nil
	}
	if errors.Is(err, errGR8NetROM) {
		return &qtROMRequirement{Key: "gr8net-rom", Path: "update.bin", Picker: "file", DownloadURL: gr8netFirmwareURL}, nil
	}
	var missing *os.PathError
	if errors.Is(err, os.ErrNotExist) && errors.As(err, &missing) {
		if opts.ethernet.kind == "gr8net" && missing.Path == opts.ethernet.rom {
			return &qtROMRequirement{Key: "gr8net-rom", Path: missing.Path, Picker: "file", DownloadURL: gr8netFirmwareURL}, nil
		}
		if opts.fsCA1 && opts.msxAudioROM == missing.Path {
			return &qtROMRequirement{Key: "fs-ca1-rom", Path: missing.Path, Picker: "file", Collection: true}, nil
		}
		if opts.sfg != "" && (missing.Path == opts.sfgROM || missing.Path == soundROMPath(opts.roms, opts.sfg+".rom")) {
			return &qtROMRequirement{Key: opts.sfg + "-rom", Path: missing.Path, Picker: "file", Collection: true}, nil
		}
		if relative, err := filepath.Rel(opts.roms, missing.Path); err == nil && filepath.IsLocal(relative) {
			return &qtROMRequirement{Key: qtROMDirectoryKey, Path: relative, Picker: "folder", Collection: true}, nil
		}
	}
	return nil, err
}

func (p qtProfile) compatibilityChanges(next qtProfile, requested string) []qtSettingChange {
	before, after := p.fields(), next.fields()
	find := func(fields []qtField, key string) qtField {
		for _, field := range fields {
			if field.Key == key {
				return field
			}
		}
		return qtField{}
	}
	value := func(field qtField) string {
		if field.DeviceName != "" {
			return field.DeviceName
		}
		for _, choice := range field.Choices {
			if choice.Value == field.Value {
				return choice.Label
			}
		}
		return field.Value
	}
	var changes []qtSettingChange
	add := func(key string, includeHidden bool) {
		a, b := find(before, key), find(after, key)
		if a.Key == "" && b.Key == "" || !includeHidden && (a.Key == "" || b.Key == "") {
			return
		}
		if (a.Key == "" && (b.Value == "off" || b.Value == "none") ||
			b.Key == "" && (a.Value == "off" || a.Value == "none")) && key != requested {
			return
		}
		if isQtDriveKey(key) || strings.HasPrefix(key, "ide-") || strings.HasPrefix(key, "floppy-") || key == "cartridge" {
			if a.Value != "" {
				a.Value = filepath.Base(a.Value)
			}
			if b.Value != "" {
				b.Value = filepath.Base(b.Value)
			}
		}
		if isQtDriveKey(key) {
			for _, entry := range []struct {
				field   *qtField
				profile qtProfile
			}{{&a, p}, {&b, next}} {
				if entry.profile.value(key+"-type") == qtCurrentDirectory {
					entry.field.Value = "Current directory"
				} else if entry.profile.driveConfigured(key) && entry.profile.value(key) == "" {
					entry.field.Value = "Empty"
				}
			}
		}
		if value(a) != value(b) {
			label := a.Label
			if b.Label != "" {
				label = b.Label
			}
			changes = append(changes, qtSettingChange{Key: key, Label: label, Before: value(a), After: value(b)})
		}
	}
	add(requested, true)
	if before, after := p.romRoot, next.romRoot; before != after {
		changes = append(changes, qtSettingChange{Key: qtROMDirectoryKey, Before: before, After: after})
	}
	for _, key := range []string{"firmware", "ram", "disks", "disk-basic", "disk", "sunrise-floppy", "compat", "adapter", "sfg", "sfg-01-rom", "sfg-05-rom", "mmm", "ethernet", "port-1", "port-2",
		"expand-slot1", "removable-cartridge", "cartridge",
		"floppy-1", "floppy-2", "ide-1", "ide-2"} {
		if key != requested {
			if key == "cartridge" && p.value("disk") != "sunrise" && next.value("disk") != "sunrise" {
				add(key, false)
			} else if key == "compat" || strings.HasSuffix(key, "-rom") {
				add(key, strings.HasSuffix(key, "-rom") && next.Values[key] != p.Values[key])
			} else {
				add(key, true)
			}
		}
	}
	if p.value("expand-slot1") != "on" && next.value("expand-slot1") == "on" && next.SlotPlan != nil {
		for i, device := range next.SlotPlan.Slot1 {
			if device == "" {
				continue
			}
			label := device
			if board := slices.IndexFunc(qtSCCBoards, func(choice qtChoice) bool { return choice.Value == device }); board >= 0 {
				label = qtSCCBoards[board].Label
			}
			changes = append(changes, qtSettingChange{Label: "1-" + strconv.Itoa(i+1), After: label})
		}
	}
	if requested != "midi-engine" && (len(p.SoundFonts) > 0 || p.value("midi-engine") == "munt") {
		add("midi-engine", true)
	}
	for _, letter := range qtDriveLetters {
		drive := "drive-" + string(letter)
		if drive != requested {
			add(drive, true)
		}
		if drive+"-controller" != requested {
			add(drive+"-controller", false)
		}
	}
	return changes
}

func (d *qtDesktop) compatibilityChoice(value string) (*qtCompatibilityOption, error) {
	index, err := strconv.Atoi(value)
	if err != nil || d.compatibility == nil || index < 0 || index >= len(d.compatibility.options) {
		return nil, localize.New("The settings proposal is no longer available.")
	}
	return &d.compatibility.options[index], nil
}

func (d *qtDesktop) proposeROM(p qtProfile, rom *qtROMRequirement) map[string]any {
	options := []qtCompatibilityOption{{profile: p, ROM: rom, checkROM: true}}
	d.compatibility = &qtCompatibilityProposal{key: rom.Key, options: options}
	return map[string]any{"Compatibility": options}
}

func (d *qtDesktop) requestFieldROM(key string) (map[string]any, error) {
	if d.draft != nil && d.compatibility == nil {
		for _, field := range d.draft.fields() {
			if field.Key == key && field.Collection {
				return d.proposeROM(*d.draft, &qtROMRequirement{
					Key: key, Path: filepath.Base(field.BrowseFrom), Picker: "file", Collection: true,
				}), nil
			}
		}
	}
	return nil, localize.New("ROM collection is not required.")
}

func (d *qtDesktop) chooseCompatibilityROM(choice, path string) (map[string]any, error) {
	option, err := d.compatibilityChoice(choice)
	if err != nil {
		return nil, err
	}
	if option.ROM == nil || path == "" {
		return nil, localize.New("Choose a ROM folder.")
	}
	next := option.profile
	next.Values = maps.Clone(next.Values)
	if option.ROM.Key == qtROMDirectoryKey {
		if next.romRoot, err = qtCheckROMDirectory(path); err != nil {
			return nil, err
		}
	} else {
		next.Values[option.ROM.Key] = next.storePath(path)
	}
	opts, err := next.compatibilityOptions(d.locale)
	if err != nil {
		return nil, err
	}
	requirement, err := next.configureSlots(opts, d.compatibility.key != "expand-slot1")
	if err != nil {
		return nil, err
	}
	option.profile, option.ROM = next, requirement
	option.Changes = d.draft.compatibilityChanges(next, d.compatibility.key)
	return map[string]any{"Compatibility": d.compatibility.options}, nil
}

func (d *qtDesktop) acceptCompatibility(choice string) (map[string]any, error) {
	option, err := d.compatibilityChoice(choice)
	if err != nil {
		return nil, err
	}
	if option.ROM != nil {
		return nil, localize.New("Choose the required ROM first.")
	}
	if option.checkROM {
		opts, err := option.profile.compatibilityOptions(d.locale)
		if err != nil {
			return nil, err
		}
		requirement, err := option.profile.configureSlots(opts, false)
		if err != nil {
			return nil, err
		}
		if requirement != nil {
			option.ROM = requirement
			return map[string]any{"Compatibility": d.compatibility.options}, nil
		}
	}
	if root := option.profile.romRoot; root != d.romDirectory() {
		if err := d.setROMDirectory(root); err != nil {
			return nil, err
		}
	}
	*d.draft = option.profile
	d.compatibility = nil
	return map[string]any{"Profile": d.draft.describe()}, nil
}
