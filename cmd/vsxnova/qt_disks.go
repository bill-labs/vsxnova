//go:build msxqt

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
)

const qtDriveLetters = "abcdefgh"

type qtImagePartition struct {
	Number uint32
	Size   uint64
	Error  string `json:",omitempty"`
}

func (d *qtDesktop) draftDiskCodepage() (uint32, error) {
	language := msxtext.Locale(d.draft.guestLocale(d.locale))
	if language == "" {
		language = hostLocale()
	}
	profile, ok := language.Profile()
	if !ok {
		return 0, language.Validate()
	}
	return profile.Codepage, nil
}

func (d *qtDesktop) inspectDraftImage(path string) (_ []qtImagePartition, err error) {
	codepage, err := d.draftDiskCodepage()
	if err != nil {
		return nil, err
	}
	storage := &vsxStorage{}
	medium, err := storage.openImage(d.draft.resolvePath(path), false)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, storage.close()) }()
	return qtImagePartitions(context.Background(), medium, codepage)
}

func qtImagePartitions(ctx context.Context, medium *mappedImage, codepage uint32) ([]qtImagePartition, error) {
	partitions, err := medium.image.InspectPartitions(ctx, codepage)
	if qtSectorOnlyVolume(err) {
		return []qtImagePartition{{Size: uint64(medium.info.Size())}}, nil
	}
	if err != nil {
		return nil, err
	}
	result := make([]qtImagePartition, 0, len(partitions))
	for _, p := range partitions {
		entry := qtImagePartition{Number: p.Number, Size: p.Size}
		if p.Err != nil && !qtSectorOnlyVolume(p.Err) {
			entry.Error = qtErrorText(p.Err)
		}
		result = append(result, entry)
	}
	return result, nil
}

func qtSectorOnlyVolume(err error) bool {
	return errors.Is(err, diskfs.ErrNotSupported) || errors.Is(err, diskfs.ErrCorrupt)
}

func isQtDriveKey(key string) bool {
	letter, ok := strings.CutPrefix(key, "drive-")
	return ok && len(letter) == 1 && strings.Contains(qtDriveLetters, letter)
}

const (
	qtCurrentDirectory = "cwd"
	qtEmptyDrive       = "empty"
)

func (p qtProfile) driveConfigured(key string) bool {
	kind := p.value(key + "-type")
	return p.value(key) != "" || kind == qtCurrentDirectory || kind == qtEmptyDrive ||
		kind == "image" && p.value(key+"-controller") != ""
}

type qtDriveEdit struct {
	Kind, Path, Controller, Bus, Port string
	Partition                         uint32
	Writable                          bool
}

func (p qtProfile) setLogicalMedium(key, root string, spec vsxImageSpec) {
	p.clearDrive(key)
	switch {
	case root == ".":
		p.Values[key+"-type"] = qtCurrentDirectory
	case root != "":
		p.Values[key], p.Values[key+"-type"] = p.storePath(root), "folder"
	case spec.path != "" || spec.controller != "":
		p.Values[key], p.Values[key+"-type"] = p.storePath(spec.path), "image"
		p.Values[key+"-partition"] = strconv.FormatUint(uint64(spec.partition), 10)
		if spec.path != "" {
			p.setDiskWriteMode(key, spec.writable)
			p.shareDriveWriteMode(key+"-write", p.Values[key+"-write"])
		}
		if spec.controller != "" {
			p.Values[key+"-controller"] = spec.controller
			if spec.controller == "virt" && spec.bus != "" {
				p.Values[key+"-bus"] = spec.bus
			}
			if spec.hasPort {
				p.Values[key+"-port"] = strconv.Itoa(spec.port)
			}
		}
	default:
		p.Values[key+"-type"] = qtEmptyDrive
	}
}

func (p qtProfile) setDiskWriteMode(key string, writable bool) {
	p.Values[key+"-write"] = "off"
	if writable {
		p.Values[key+"-write"] = "on"
	}
}

func (p qtProfile) rawDrive(key string) bool {
	switch key {
	case "floppy-1", "floppy-2":
		return p.value("disks") == "images" && (p.value("disk") != "sunrise" || p.value("sunrise-floppy") == "on")
	case "ide-1", "ide-2":
		return p.value("disks") == "images" && (p.value("disk") == "nextor" || p.value("disk") == "sunrise")
	}
	return false
}

func (d *qtDesktop) editDraftDrive(p *qtProfile, key string, edit qtDriveEdit) error {
	logical := p.value("disks") == "vsx" && isQtDriveKey(key)
	if !logical && !p.rawDrive(key) {
		return localize.New("Invalid disk slot.")
	}
	if edit.Kind == qtEmptyDrive {
		if logical {
			return d.ejectDraftLogicalDrive(p, key)
		}
		p.clearDrive(key)
		return nil
	}
	if logical && edit.Kind == qtCurrentDirectory {
		return d.setDraftDrive(p, key, "", qtCurrentDirectory)
	}
	if edit.Path == "" {
		return localize.New("Enter a path or eject the disk.")
	}
	path := p.resolvePath(edit.Path)
	if logical && edit.Kind == "folder" {
		return d.setDraftDrive(p, key, path, "folder")
	}
	if edit.Kind != "image" {
		return localize.New("Invalid disk slot.")
	}
	if !logical {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return localize.New("Select a regular disk image file.")
		}
		p.Values[key] = p.storePath(path)
		p.setDiskWriteMode(key, edit.Writable)
		return nil
	}
	partition := strconv.FormatUint(uint64(edit.Partition), 10)
	previous := p.value(key + "-partition")
	if previous == "" {
		previous = "0"
	}
	if !p.sameDriveImage(key, path) || partition != previous {
		if _, err := d.validateDraftPartition(path, partition); err != nil {
			return err
		}
	}
	spec := vsxImageSpec{path: path, partition: edit.Partition, writable: edit.Writable,
		controller: edit.Controller, bus: edit.Bus, hasPort: edit.Port != ""}
	if spec.hasPort {
		var err error
		spec.port, err = strconv.Atoi(edit.Port)
		if err != nil {
			return localize.New("Invalid disk slot.")
		}
	}
	p.setLogicalMedium(key, "", spec)
	return nil
}

func (p qtProfile) hasLogicalDrives() bool {
	for _, letter := range qtDriveLetters {
		key := "drive-" + string(letter)
		if p.driveConfigured(key) {
			return true
		}
	}
	return false
}

func (p qtProfile) clearDrive(key string) {
	delete(p.Values, key)
	for setting := range p.Values {
		if strings.HasPrefix(setting, key+"-") {
			delete(p.Values, setting)
		}
	}
}

// Select an existing source for a logical drive.
func (d *qtDesktop) setDraftDrive(p *qtProfile, key, path, source string) error {
	if source == "edit" {
		var edit qtDriveEdit
		if err := json.Unmarshal([]byte(path), &edit); err != nil {
			return localize.New("Invalid disk slot.")
		}
		return d.editDraftDrive(p, key, edit)
	}
	if source == "eject" {
		return d.editDraftDrive(p, key, qtDriveEdit{Kind: qtEmptyDrive})
	}
	if source == "path" {
		return d.setDraftDrivePath(p, key, path)
	}
	if p.value("disks") != "vsx" || !isQtDriveKey(key) {
		return localize.New("Invalid disk slot.")
	}
	if source == qtCurrentDirectory {
		if _, err := os.Getwd(); err != nil {
			return err
		}
		p.clearDrive(key)
		p.Values[key+"-type"] = qtCurrentDirectory
		return nil
	}
	if path == "" {
		p.clearDrive(key)
		return nil
	}
	path = p.resolvePath(path)
	if source == "folder" {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return localize.New("Expected a folder.")
		}
		p.clearDrive(key)
		p.Values[key], p.Values[key+"-type"] = p.storePath(path), "folder"
		return nil
	}

	partition, err := d.validateDraftPartition(path, source)
	if err != nil {
		return err
	}
	if !p.sameDriveImage(key, path) {
		p.clearDrive(key)
		p.inheritDriveWriteMode(key, path)
	}
	p.Values[key], p.Values[key+"-type"] = p.storePath(path), "image"
	p.Values[key+"-partition"] = strconv.FormatUint(uint64(partition), 10)
	return nil
}

func (d *qtDesktop) setDraftDrivePath(p *qtProfile, key, path string) error {
	logical := p.value("disks") == "vsx" && isQtDriveKey(key)
	raw := p.rawDrive(key)
	if !logical && !raw {
		return localize.New("Invalid disk slot.")
	}
	kind, previous := p.value(key+"-type"), p.value(key)
	if previous == "" || kind == qtCurrentDirectory {
		return localize.New("Choose a folder or image before editing its path.")
	}
	if path == "" {
		return localize.New("Enter a path or eject the disk.")
	}
	path = p.resolvePath(path)
	if path == p.resolvePath(previous) {
		return nil
	}
	if logical && kind == "image" {
		partition := p.value(key + "-partition")
		if partition == "" {
			partition = "0"
		}
		if _, err := d.validateDraftPartition(path, partition); err != nil {
			return err
		}
		p.inheritDriveWriteMode(key, path)
	} else {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if logical && !info.IsDir() {
			return localize.New("Expected a folder.")
		}
		if raw && !info.Mode().IsRegular() {
			return localize.New("Select a regular disk image file.")
		}
	}
	p.Values[key] = p.storePath(path)
	return nil
}

func (d *qtDesktop) validateDraftPartition(path, source string) (uint32, error) {
	partition, err := strconv.ParseUint(source, 10, 32)
	if err != nil {
		return 0, localize.New("Invalid disk partition.")
	}
	codepage, err := d.draftDiskCodepage()
	if err != nil {
		return 0, err
	}
	storage := &vsxStorage{}
	medium, err := storage.openImage(path, false)
	if err != nil {
		return 0, err
	}
	_, mountErr := medium.image.OpenVolume(context.Background(), uint32(partition), codepage)
	if err := errors.Join(mountErr, storage.close()); err != nil {
		return 0, localize.Errorf("open disk volume: %w", err)
	}
	return uint32(partition), nil
}

func (p qtProfile) inheritDriveWriteMode(key, path string) {
	for _, letter := range qtDriveLetters {
		other := "drive-" + string(letter)
		if other != key && p.sameDriveImage(other, path) {
			p.Values[key+"-write"] = p.value(other + "-write")
			return
		}
	}
}

func (p qtProfile) sameDriveImage(key, path string) bool {
	other := p.resolvePath(p.value(key))
	if other == "" || p.value(key+"-type") != "image" {
		return false
	}
	if other == path {
		return true
	}
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	otherInfo, err := os.Stat(other)
	return err == nil && os.SameFile(info, otherInfo)
}

func (p qtProfile) shareDriveWriteMode(setting, value string) {
	key, ok := strings.CutSuffix(setting, "-write")
	if !ok || !isQtDriveKey(key) || p.value(key+"-type") != "image" {
		return
	}
	path := p.resolvePath(p.value(key))
	for _, letter := range qtDriveLetters {
		other := "drive-" + string(letter)
		if other != key && p.sameDriveImage(other, path) {
			p.Values[other+"-write"] = value
		}
	}
}

func (d *qtDesktop) ejectDraftLogicalDrive(p *qtProfile, key string) error {
	if p.value(key+"-type") != "image" || p.value(key+"-controller") == "" {
		p.setLogicalMedium(key, "", vsxImageSpec{})
		return nil
	}
	path := p.resolvePath(p.value(key))
	if path == "" {
		return nil
	}
	var aliases []int
	for slot, letter := range qtDriveLetters {
		if p.sameDriveImage("drive-"+string(letter), path) {
			aliases = append(aliases, slot)
		}
	}
	if len(aliases) <= 1 {
		delete(p.Values, key)
		delete(p.Values, key+"-write")
		return nil
	}

	// Resolve automatic ports with the same rules as at startup, without
	// locking the image files. Multiple partitions retain the same port.
	opts, err := p.compatibilityOptions(d.locale)
	if err != nil {
		return err
	}
	storage := vsxStorage{opts: opts}
	for slot, spec := range opts.vsxImages {
		if spec.path == "" {
			continue
		}
		for earlier := range slot {
			if p.sameDriveImage("drive-"+string(qtDriveLetters[earlier]), spec.path) {
				storage.drives[slot] = storage.drives[earlier]
				break
			}
		}
		if storage.drives[slot] == nil {
			storage.drives[slot] = &mappedImage{unit: -1}
		}
	}
	var ports [imageSlots]*mappedImage
	if err := storage.attachControllers(&ports); err != nil {
		return err
	}
	unit := storage.drives[strings.IndexByte(qtDriveLetters, key[len(key)-1])].unit
	for _, slot := range aliases {
		spec := opts.vsxImages[slot]
		spec.path, spec.writable = "", false
		if spec.controller != "" {
			base, _ := controllerPorts(spec.bus)
			spec.port, spec.hasPort = unit-base, true
		}
		p.setLogicalMedium("drive-"+string(qtDriveLetters[slot]), "", spec)
	}
	return nil
}
