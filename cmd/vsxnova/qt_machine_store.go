//go:build msxqt

package main

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const qtMachineVersion = 1

type qtProfile struct {
	Version          int                 `json:"version"`
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	Values           map[string]string   `json:"values"`
	SoundFonts       []soundFontSpec     `json:"soundfonts,omitempty"`
	EthernetForwards []qtEthernetForward `json:"ethernetForwards,omitempty"`
	SlotPlan         *msx.SlotPlan       `json:"slots"`

	directory      string
	snapshot       string
	uiLocale       string
	regionDefaults map[string]string
	romRoot        string
}

type qtPreferences struct {
	Language          string            `json:"language,omitempty"`
	MachinesDirectory string            `json:"machinesDirectory,omitempty"`
	ROMDirectory      string            `json:"romDirectory,omitempty"`
	Region            map[string]string `json:"region,omitempty"`
}

type qtDesktop struct {
	settingsPath, locale                          string
	defaultMachinesDirectory, defaultROMDirectory string
	preferences                                   qtPreferences
	settingsDraft                                 *qtSettingsDraft
	profiles                                      map[string]qtProfile
	draft                                         *qtProfile
	draftFolder                                   os.FileInfo
	compatibility                                 *qtCompatibilityProposal
	diskJob                                       *qtDiskJob
	romDownload                                   *qtROMDownloadJob
	launchROM                                     *qtROMRequirement
	draftMIDI                                     qtDraftMIDI
	cli                                           []string
}

func (p qtProfile) resolvePath(path string) string {
	if path == "" || p.directory == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(p.directory, path)
}

func (p qtProfile) storePath(path string) string {
	if p.directory != "" && filepath.IsAbs(path) {
		if relative, err := filepath.Rel(p.directory, path); err == nil && filepath.IsLocal(relative) {
			return relative
		}
	}
	return path
}

func (p qtProfile) nvramPath() string {
	return p.resolvePath(p.value("nvram"))
}

var qtMediaPath = regexp.MustCompile(`^(cartridge|tape|gr8net-rom|moonsound-rom|opna-rom|msx-audio-rom|fs-ca1-rom|sfg-0[15]-rom|munt-(control|pcm)-rom|drive-[a-h]|(floppy|ide)-[12])$`)

func (p qtProfile) copyPathsFrom(source qtProfile) {
	for key, value := range p.Values {
		if qtMediaPath.MatchString(key) || qtNetdevPath(key) {
			p.Values[key] = source.resolvePath(value)
		}
	}
	for i := range p.SoundFonts {
		p.SoundFonts[i].Path = source.resolvePath(p.SoundFonts[i].Path)
	}
	delete(p.Values, "nvram")
}

func openQtDesktop(settingsPath, defaultMachinesDirectory, defaultROMDirectory string) (*qtDesktop, error) {
	d := &qtDesktop{settingsPath: settingsPath, defaultMachinesDirectory: defaultMachinesDirectory, defaultROMDirectory: defaultROMDirectory}
	data, err := os.ReadFile(settingsPath)
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &d.preferences); err != nil {
		return nil, localize.Errorf("%s: %w", settingsPath, err)
	}
	if path := d.preferences.MachinesDirectory; path != "" && !filepath.IsAbs(path) {
		return nil, localize.Errorf("Machines folder must be an absolute path: %s", path)
	}
	if path := d.preferences.ROMDirectory; path != "" && !filepath.IsAbs(path) {
		return nil, localize.Errorf("ROM folder must be an absolute path: %s", path)
	}
	return d, nil
}

func (d *qtDesktop) machinesDirectory() string {
	if d.preferences.MachinesDirectory != "" {
		return d.preferences.MachinesDirectory
	}
	return d.defaultMachinesDirectory
}

func (d *qtDesktop) romDirectory() string {
	if d.preferences.ROMDirectory != "" {
		return d.preferences.ROMDirectory
	}
	return d.defaultROMDirectory
}

func readQtProfile(directory string) (qtProfile, error) {
	path := filepath.Join(directory, "machine.json")
	p := qtProfile{directory: directory}
	data, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, localize.Errorf("%s: %w", path, err)
	}
	if p.Version != qtMachineVersion || p.ID == "" || strings.TrimSpace(p.Name) == "" {
		return p, localize.Errorf("%s: invalid machine configuration", path)
	}
	if p.Values == nil {
		p.Values = make(map[string]string)
	}
	delete(p.Values, "roms")
	p.snapshot = string(data)
	return p, nil
}

func (d *qtDesktop) loadProfiles() ([]qtProfile, []string, error) {
	root := d.machinesDirectory()
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	profiles := make([]qtProfile, 0, len(entries))
	var problems []string
	d.profiles = make(map[string]qtProfile, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		p, err := readQtProfile(filepath.Join(root, entry.Name()))
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			problems = append(problems, localize.ErrorText(d.locale, err))
		case d.profiles[p.ID].ID != "":
			problems = append(problems, localize.Format(d.locale, "%s: duplicate machine ID %s", p.directory, p.ID))
		default:
			p.uiLocale, p.regionDefaults, p.romRoot = d.locale, d.preferences.Region, d.romDirectory()
			profiles = append(profiles, p)
			d.profiles[p.ID] = p
		}
	}
	slices.SortFunc(profiles, func(a, b qtProfile) int {
		if order := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return profiles, problems, nil
}

func (d *qtDesktop) profile(id string) (qtProfile, error) {
	p, found := d.profiles[id]
	if !found {
		return qtProfile{}, localize.New("The machine no longer exists.")
	}
	current, err := readQtProfile(p.directory)
	if err != nil {
		return current, err
	}
	if current.ID != id {
		return current, localize.New("The machine no longer exists.")
	}
	current.uiLocale, current.regionDefaults, current.romRoot = d.locale, d.preferences.Region, d.romDirectory()
	return current, nil
}

func writeQtJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (d *qtDesktop) savePreferences(p qtPreferences) error {
	if err := os.MkdirAll(filepath.Dir(d.settingsPath), 0700); err != nil {
		return err
	}
	if err := writeQtJSON(d.settingsPath, p); err != nil {
		return err
	}
	d.preferences = p
	return nil
}

func qtCheckMachinesDirectory(path string) (string, error) {
	if path != "" {
		if !filepath.IsAbs(path) {
			return "", localize.New("Select an absolute path for the machines folder.")
		}
		path = filepath.Clean(path)
		dir, err := os.Open(path)
		if err != nil {
			return "", err
		}
		_, readErr := dir.ReadDir(1)
		_ = dir.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", readErr
		}
	}
	return path, nil
}

func (d *qtDesktop) setMachinesDirectory(path string) error {
	path, err := qtCheckMachinesDirectory(path)
	if err != nil {
		return err
	}
	p := d.preferences
	p.MachinesDirectory = path
	return d.applyPreferences(p)
}

func (d *qtDesktop) applyPreferences(p qtPreferences) error {
	machinesChanged := p.MachinesDirectory != d.preferences.MachinesDirectory
	if machinesChanged && d.draftFolder != nil {
		return localize.New("Finish editing the new machine first.")
	}
	if machinesChanged && d.diskJob != nil {
		return localize.New("Wait for the current disk operation to finish.")
	}
	if err := d.savePreferences(p); err != nil {
		return err
	}
	if machinesChanged {
		d.profiles, d.draft, d.compatibility = nil, nil, nil
	} else if d.draft != nil {
		d.draft.regionDefaults = p.Region
		d.draft.romRoot = d.romDirectory()
	}
	return nil
}

func qtCheckROMDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", localize.New("Select an absolute path for the ROM folder.")
	}
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", localize.New("Select a ROM folder.")
	}
	return path, nil
}

func (d *qtDesktop) setROMDirectory(path string) error {
	if path != "" {
		var err error
		if path, err = qtCheckROMDirectory(path); err != nil {
			return err
		}
	}
	p := d.preferences
	p.ROMDirectory = path
	return d.savePreferences(p)
}

var qtReservedFolder = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|(?:COM|LPT)[1-9¹²³])$`)

func qtMachineFolderBase(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	// Dot-prefixed folders are hidden from the manager. Windows also strips
	// trailing dots and spaces and rejects device names even with extensions.
	name = strings.Trim(name, " .")
	if name == "" {
		return "Machine"
	}
	stem, _, _ := strings.Cut(name, ".")
	if qtReservedFolder.MatchString(strings.TrimRight(stem, " ")) {
		return "_" + name
	}
	return name
}

func (d *qtDesktop) reserveMachineFolder(machineName string) (string, error) {
	root := d.machinesDirectory()
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	base := qtMachineFolderBase(machineName)
	for number := 1; ; number++ {
		suffix := ""
		if number > 1 {
			suffix = fmt.Sprintf(" (%d)", number)
		}
		const maxComponentBytes = 255
		name := base
		if limit := maxComponentBytes - len(suffix); len(name) > limit {
			name = qtMachineFolderBase(strings.ToValidUTF8(name[:limit], ""))
		}
		name += suffix
		if slices.ContainsFunc(entries, func(entry os.DirEntry) bool { return strings.EqualFold(entry.Name(), name) }) {
			continue
		}
		directory := filepath.Join(root, name)
		if err := os.Mkdir(directory, 0700); errors.Is(err, os.ErrExist) {
			continue
		} else if err != nil {
			return "", err
		}
		return directory, nil
	}
}

func (d *qtDesktop) createProfile(p qtProfile) (qtProfile, error) {
	newFolder := p.directory == ""
	if newFolder {
		var err error
		if p.directory, err = d.reserveMachineFolder(p.Name); err != nil {
			return p, err
		}
	}
	p.Version, p.ID = qtMachineVersion, rand.Text()
	if err := writeQtJSON(filepath.Join(p.directory, "machine.json"), p); err != nil {
		if newFolder {
			_ = os.Remove(p.directory)
		}
		return p, err
	}
	return p, nil
}

func (p qtProfile) save() error {
	lock, err := os.OpenFile(filepath.Join(p.directory, ".config-lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockImage(lock, true); err != nil {
		return err
	}
	current, err := readQtProfile(p.directory)
	if err != nil {
		return err
	}
	if current.snapshot != p.snapshot {
		return localize.New("The machine configuration changed on disk. Reopen the editor to edit the latest version.")
	}
	return writeQtJSON(filepath.Join(p.directory, "machine.json"), p)
}

func (p qtProfile) saveV9990SquarePixels(enabled bool) error {
	current, err := readQtProfile(p.directory)
	if err != nil {
		return err
	}
	if current.ID != p.ID {
		return localize.New("The machine no longer exists.")
	}
	value := "off"
	if enabled {
		value = "on"
	}
	current.setFieldValue("v9990-square-pixels", value)
	return current.save()
}

func (d *qtDesktop) startDraft(id, mode string) (map[string]any, error) {
	if d.draftFolder != nil {
		return nil, localize.New("Finish editing the new machine first.")
	}
	p := qtProfile{Values: make(map[string]string), uiLocale: d.locale,
		regionDefaults: d.preferences.Region, romRoot: d.romDirectory()}
	if id != "" {
		source, err := d.profile(id)
		if err != nil {
			return nil, err
		}
		p.Name, p.Values, p.SlotPlan = source.Name, maps.Clone(source.Values), source.SlotPlan
		p.SoundFonts = slices.Clone(source.SoundFonts)
		p.EthernetForwards = slices.Clone(source.EthernetForwards)
		if mode == "edit" {
			p.ID, p.Version, p.directory, p.snapshot = source.ID, source.Version, source.directory, source.snapshot
		} else {
			p.copyPathsFrom(source)
			if p.value("ethernet-mac") != "" {
				p.Values["ethernet-mac"] = qtDefaultMAC()
			}
		}
	} else {
		p.Name = qtMachineModelName(p.value("machine"))
		p.Values["drive-a-type"] = qtCurrentDirectory
	}
	if p.value("ethernet") != "off" && p.value("ethernet-mac") == "" {
		p.Values["ethernet-mac"] = qtDefaultMAC()
	}
	if p.ID == "" {
		p.Name = d.availableMachineName(p.Name)
	}
	d.draft = &p
	d.compatibility = nil
	return map[string]any{"Profile": p.describe()}, nil
}

func (d *qtDesktop) checkDraftFolder() error {
	if d.draft == nil || d.draft.ID != "" || d.draftFolder == nil {
		return localize.New("There is no new machine folder to remove.")
	}
	path := d.draft.directory
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || !os.SameFile(info, d.draftFolder) {
		return localize.New("The new machine folder changed on disk.")
	}
	if _, err := os.Lstat(filepath.Join(path, "machine.json")); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return localize.New("The new machine folder already contains a saved machine.")
	}
	return nil
}

func (d *qtDesktop) cancelDraft(keepFolder bool) (map[string]any, error) {
	if d.draftFolder != nil && !keepFolder {
		err := d.checkDraftFolder()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err == nil {
			path := d.draft.directory
			entries, err := os.ReadDir(path)
			if err != nil {
				return nil, err
			}
			if len(entries) == 1 && entries[0].Name() == "Disks" && entries[0].IsDir() {
				disks := filepath.Join(path, "Disks")
				images, err := os.ReadDir(disks)
				if err != nil {
					return nil, err
				}
				if len(images) == 0 {
					if err := os.Remove(disks); err != nil {
						return nil, err
					}
					entries = nil
				}
			}
			if len(entries) != 0 {
				return map[string]any{"Folder": path}, nil
			}
			if err := os.Remove(path); err != nil {
				return nil, err
			}
		}
	}
	d.cancelROMDownload()
	d.draft, d.draftFolder, d.compatibility = nil, nil, nil
	return nil, nil
}

func (d *qtDesktop) draftBrowseFolder(path string) string {
	p := *d.draft
	if p.directory == "" {
		p.directory = d.machinesDirectory()
	}
	if path == "" {
		path = p.directory
	} else {
		path = p.resolvePath(path)
	}
	for path != "" {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return ""
		}
		path = parent
	}
	return ""
}

func (d *qtDesktop) hasName(name, except string) bool {
	for _, p := range d.profiles {
		if p.ID != except && strings.EqualFold(p.Name, name) {
			return true
		}
	}
	return false
}

func (d *qtDesktop) availableMachineName(base string) string {
	name := base
	for n := 2; d.hasName(name, ""); n++ {
		name = fmt.Sprintf("%s (%d)", base, n)
	}
	return name
}

func (d *qtDesktop) saveDraft(name string) (map[string]any, error) {
	if d.compatibility != nil {
		return nil, localize.New("Confirm or cancel the proposed settings first.")
	}
	p := *d.draft
	p.Name = strings.TrimSpace(name)
	if p.Name == "" {
		return nil, localize.New("Enter a machine name.")
	}
	if _, _, err := d.loadProfiles(); err != nil {
		return nil, err
	}
	if d.hasName(p.Name, p.ID) {
		return nil, localize.New("A machine with that name already exists.")
	}
	opts, _, err := p.launchOptions(d.locale)
	if err != nil {
		return nil, err
	}
	requirement, err := p.configureSlots(opts, false)
	if err != nil {
		return nil, err
	}
	if requirement != nil {
		return d.proposeROM(p, requirement), nil
	}
	if p.ID == "" {
		if d.draftFolder != nil {
			if err := d.checkDraftFolder(); err != nil {
				return nil, err
			}
		}
		created, err := d.createProfile(p)
		if err != nil {
			return nil, err
		}
		p = created
	} else if err := p.save(); err != nil {
		return nil, err
	}
	d.profiles[p.ID] = p
	d.draft, d.draftFolder = nil, nil
	return map[string]any{"ID": p.ID, "V9990SquarePixels": p.value("v9990-square-pixels") == "on"}, nil
}

func (d *qtDesktop) action(action, a, b, c string) (map[string]any, error) {
	switch action {
	case "machine-launch-rom":
		return map[string]any{"ROM": d.launchROM}, nil
	case "rom-download-start":
		return d.startROMDownload(a, qtROMReleaseURL)
	case "rom-download-result":
		return d.romDownloadResult()
	case "rom-download-cancel":
		d.cancelROMDownload()
		return nil, nil
	case "machine-draft-disk-result":
		return d.diskJobResult()
	case "machine-draft-disk-cancel-read":
		d.cancelDiskRead()
		return nil, nil
	}
	if d.diskJob != nil && (strings.HasPrefix(action, "machine-draft") ||
		action == "setting" && a == "window" && b == "machines-directory") {
		return nil, localize.New("Wait for the current disk operation to finish.")
	}
	if d.compatibility != nil {
		switch action {
		case "machine-draft-field", "machine-draft-drive",
			"machine-draft-create-image", "machine-draft-edit-image":
			return nil, localize.New("Confirm or cancel the proposed settings first.")
		}
	}
	switch action {
	case "machines":
		profiles, problems, err := d.loadProfiles()
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(profiles))
		for _, p := range profiles {
			item := map[string]any{"ID": p.ID, "Name": p.Name, "Standard": p.value("machine")}
			if p.value("firmware") == "native" && (p.value("disks") != "vsx" || p.value("disk-basic") == "on") && p.classroomAdapter() {
				item["Role"] = p.value("role")
			}
			if _, _, err := p.launchOptions(d.locale); err != nil {
				item["Problem"] = localize.ErrorText(d.locale, err)
			}
			items = append(items, item)
		}
		return map[string]any{"Machines": items, "Problems": strings.Join(problems, "\n")}, nil
	case "profile", "machine-folder":
		p, err := d.profile(a)
		if err != nil {
			return nil, err
		}
		if action == "machine-folder" {
			return map[string]any{"Path": p.directory}, nil
		}
		return map[string]any{"Profile": p.describe()}, nil
	case "settings":
		return d.settingsDescription(), nil
	case "settings-draft":
		d.settingsDraft = &qtSettingsDraft{preferences: d.preferences, locale: d.locale}
		return d.settingsDescription(), nil
	case "settings-draft-cancel":
		if d.romDownload != nil && d.romDownload.choice == "" {
			d.cancelROMDownload()
		}
		d.settingsDraft = nil
		return nil, nil
	case "settings-draft-language", "settings-draft-region", "settings-draft-keyboard", "settings-draft-save":
		return d.editSettingsDraft(action, a, b)
	case "settings-region":
		return d.setRegionPreference(a, b)
	case "settings-region-keyboard":
		return d.regionProfile().keyboardDiagram(d.locale), nil
	case "setting":
		if a == "window" && b == "language" {
			p := d.preferences
			p.Language = c
			return nil, d.savePreferences(p)
		}
		if a == "window" && b == "machines-directory" {
			return nil, d.setMachinesDirectory(c)
		}
		if a == "window" && b == qtROMDirectoryKey {
			if d.compatibility != nil {
				return nil, localize.New("Confirm or cancel the proposed settings first.")
			}
			if err := d.setROMDirectory(c); err != nil {
				return nil, err
			}
			if d.draft != nil {
				d.draft.romRoot = d.romDirectory()
			}
			return nil, nil
		}
	case "machine-draft-rom-field":
		return d.requestFieldROM(a)
	case "machine-draft":
		return d.startDraft(a, b)
	case "machine-draft-cancel":
		return d.cancelDraft(a == "keep")
	case "machine-draft-trash-folder":
		if err := d.checkDraftFolder(); err != nil {
			return nil, err
		}
		return map[string]any{"Path": d.draft.directory}, nil
	case "machine-draft-disk-defaults":
		if d.draft != nil {
			return d.draftDiskDefaults(a, b)
		}
	case "machine-floppy-default":
		p, err := d.profile(a)
		if err != nil {
			return nil, err
		}
		return qtDiskDefaults(p.directory, b)
	case "machine-draft-compatibility-cancel":
		d.cancelROMDownload()
		d.compatibility = nil
		return nil, nil
	case "machine-draft-compatibility-rom":
		return d.chooseCompatibilityROM(a, b)
	case "machine-draft-compatibility-accept":
		return d.acceptCompatibility(a)
	case "machine-draft-keyboard":
		if d.draft != nil {
			return d.draft.keyboardDiagram(d.locale), nil
		}
	case "machine-draft-browse":
		if d.draft != nil {
			return map[string]any{"Folder": d.draftBrowseFolder(a)}, nil
		}
	case "machine-draft-inspect-image":
		if d.draft != nil {
			partitions, err := d.inspectDraftImage(a)
			return map[string]any{"Partitions": partitions}, err
		}
	case "machine-draft-image-layout", "machine-draft-create-image", "machine-draft-edit-image":
		if d.draft != nil {
			return d.startDiskJob(action, a, b, c), nil
		}
	case "machine-draft-drive":
		if d.draft != nil {
			next := *d.draft
			next.Values = maps.Clone(next.Values)
			if err := d.setDraftDrive(&next, a, b, c); err != nil {
				return nil, err
			}
			return d.checkDraftChange(a, next)
		}
	case "machine-draft-field":
		if d.draft != nil {
			return d.changeDraftField(a, b, c)
		}
	case "machine-draft-save":
		if d.draft != nil {
			return d.saveDraft(a)
		}
	}
	return nil, localize.New("Unknown desktop request.")
}
