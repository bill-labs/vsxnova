//go:build msxqt

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"go.one-one.info/vsxnova/cassette"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

type qtMediaDevice struct {
	Kind      string
	Source    string `json:",omitempty"`
	Index     int
	Path      string
	Label     string
	ReadOnly  bool
	Partition uint32 `json:",omitempty"`
	HardDisk  bool   `json:",omitempty"`
	Restart   bool   `json:",omitempty"`
}

type qtLogicalMedium struct {
	root  string
	image vsxImageSpec
}

type qtMediaPersistence struct {
	logical   func(map[int]qtLogicalMedium) error
	floppy    func(int, imageSpec) error
	hardDisk  func(int, imageSpec) error
	removable func(string, string) error
}

func (g *qtGuest) finishMediaChange(err error) (bool, error) {
	s := g.session
	if !s.coldReset {
		return false, err
	}
	s.resetToBASIC = false
	resetErr := g.reset()
	if resetErr != nil {
		g.err = resetErr
	} else {
		g.paused = false
	}
	g.notify()
	return resetErr == nil, errors.Join(err, resetErr)
}

func (s *machineSession) hasQtFloppies() bool {
	return s.opts.storage == "images" && s.roms.NativeBlockDisk && (s.opts.disk != "sunrise" || len(s.roms.Disk) != 0)
}

// Absent keys hide inapplicable disks. An empty path keeps a missing disk visible.
func (s *machineSession) qtFloppyTools() map[string]string {
	if !s.hasQtFloppies() {
		return nil
	}
	tools := make(map[string]string)
	add := func(key, name string) {
		tools[key] = ""
		if s.opts.roms == "" {
			return
		}
		path := filepath.Join(s.opts.roms, "media", name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			tools[key] = path
		}
	}
	if s.opts.disk == "nextor" {
		add("Nextor", "nextor-tools-3.0.dsk")
	}
	if s.opts.teacher && s.opts.classnet == "ym3802" {
		add("CPM", "msxcpm.dsk")
	}
	if s.opts.ethernet.kind != "" {
		add("Internet", "msxinet.dsk")
	}
	return tools
}

func (s *machineSession) hasQtHardDisks() bool {
	return s.opts.storage == "images" && (s.opts.disk == "nextor" || s.opts.disk == "sunrise")
}

func qtFixedVolume(image vsxImageSpec) bool {
	return image.bus == "ide" || image.bus != "floppy" && image.partition != 0
}

func (s *machineSession) qtMedia() []qtMediaDevice {
	devices := make([]qtMediaDevice, 0, len(s.opts.driveRoots)+2)
	opts := &s.opts
	if s.hasQtFloppies() {
		for slot := range floppyCount {
			image := opts.images[floppyBase+slot]
			devices = append(devices, qtMediaDevice{
				Kind: "floppy", Index: slot, Path: image.path,
				Label: fmt.Sprintf("%c:", 'A'+slot), ReadOnly: image.path != "" && !image.writable,
			})
		}
	}
	if s.hasQtHardDisks() {
		for slot, image := range opts.images[:floppyBase] {
			devices = append(devices, qtMediaDevice{
				Kind: "hard", Index: slot, Path: image.path, ReadOnly: image.path != "" && !image.writable,
				Label: fmt.Sprintf("IDE %d", slot), HardDisk: true, Restart: true,
			})
		}
	}
	var logical []qtMediaDevice
	for slot, path := range opts.driveRoots {
		label := fmt.Sprintf("%c:", 'A'+slot)
		device := qtMediaDevice{Kind: "gap", Index: slot, Label: label}
		if s.storage.hasRemovableLogicalDisk(slot) {
			device.Kind = "logical"
			switch {
			case path == ".":
				device.Source = qtCurrentDirectory
			case path != "":
				device.Source, device.Path = "folder", s.storage.shellDrives[slot].hostPath
			case opts.vsxImages[slot].path != "":
				image := opts.vsxImages[slot]
				device.Source, device.Path, device.Partition = "image", image.path, image.partition
				device.ReadOnly = !image.writable
			}
		} else if image := opts.vsxImages[slot]; s.storage != nil && s.storage.drives[slot] != nil {
			device.Kind, device.Path, device.Partition = "volume", image.path, image.partition
			device.ReadOnly = image.path != "" && !image.writable
			device.HardDisk = qtFixedVolume(image)
			device.Restart = device.HardDisk
		}
		logical = append(logical, device)
		if device.Kind != "gap" {
			devices = append(devices, logical...)
			logical = logical[:0]
		}
	}
	if opts.tapeDeck {
		devices = append(devices, qtMediaDevice{Kind: "cassette", Path: opts.tape, ReadOnly: opts.tape != ""})
	}
	if opts.removableCartridge {
		devices = append(devices, qtMediaDevice{Kind: "cartridge", Path: opts.cartridge, Restart: true})
	}
	return devices
}

type qtMediaWork struct {
	prepare func() error
	// beginCommit validates and captures the current medium on the machine
	// lane. Its returned function can use storage while the CPU is held.
	beginCommit func() (func() error, error)
	install     func() error
	discard     func() error
	partitions  *[]qtImagePartition
}

func diskMedia(kind string) bool {
	return kind == "floppy" || kind == "hard" || kind == "volume" || kind == "logical"
}

func (s *machineSession) busyDiskMedia(kind string) bool {
	return diskMedia(kind) && s.machine != nil && s.machine.HostIOPending()
}

func (s *machineSession) planQtMedia(action, kind string, slot int, path string, writable bool, partition uint32, save qtMediaPersistence) (qtMediaWork, error) {
	if action != "inspect-image" && s.busyDiskMedia(kind) {
		return qtMediaWork{}, localize.New("The disk is busy. Try again when the operation completes.")
	}
	if kind == "logical" {
		return s.planQtLogicalDisk(action, slot, path, writable, partition, save.logical)
	}
	create := action == "create"
	switch action {
	case "list":
		return qtMediaWork{}, nil
	case "insert":
		if path == "" {
			return qtMediaWork{}, localize.New("Choose a local media file.")
		}
	case "eject":
		path, writable = "", false
	case "create":
		if kind != "floppy" {
			return qtMediaWork{}, localize.New("The machine has no such floppy drive.")
		}
	case "rewind":
		if kind != "cassette" || s.tape == nil {
			return qtMediaWork{}, localize.New("There is no cassette to rewind.")
		}
		return qtMediaWork{install: func() error { s.machine.RewindCassette(); return nil }}, nil
	default:
		return qtMediaWork{}, localize.New("Unknown media action.")
	}

	spec := imageSpec{path: path, writable: writable}
	switch kind {
	case "floppy", "hard":
		return s.planQtDisk(kind, slot, spec, create, save)
	case "volume":
		if s.storage == nil {
			return qtMediaWork{}, localize.New("The machine has no VSX image positions.")
		}
		if s.storage.hasRemovableLogicalDisk(slot) {
			return qtMediaWork{}, localize.New("Invalid disk slot.")
		}
		replacement, err := s.storage.planVolumeReplacement(slot, spec)
		if err != nil {
			return qtMediaWork{}, err
		}
		ctx, restart := s.ctx, qtFixedVolume(s.opts.vsxImages[slot])
		var saveErr error
		return qtMediaWork{
			prepare: func() error { return replacement.prepare(ctx) },
			beginCommit: func() (func() error, error) {
				flush := s.storage.flushVolumeReplacement(context.WithoutCancel(ctx), replacement)
				if save.logical == nil {
					return flush, nil
				}
				media := s.storage.volumeProfileMedia(replacement)
				return func() error {
					if flush != nil {
						if err := flush(); err != nil {
							return err
						}
					}
					saveErr = qtProfileMediaError(save.logical(media))
					return nil
				}, nil
			},
			install: func() error { return errors.Join(s.installVSXVolume(replacement, restart), saveErr) },
			discard: replacement.discard,
		}, nil
	case "cassette":
		if !s.opts.tapeDeck {
			return qtMediaWork{}, localize.New("The machine has no cassette deck.")
		}
		return s.planQtCassette(path, save.removable), nil
	case "cartridge":
		if !s.opts.removableCartridge {
			return qtMediaWork{}, localize.New("The machine has no cartridge slot for ROM images.")
		}
		if s.opts.cartridge == path {
			if save.removable != nil {
				return qtMediaWork{beginCommit: saveQtRemovable(save.removable, kind, path), install: func() error { return nil }}, nil
			}
			return qtMediaWork{}, nil
		}
		return s.planQtCartridge(path, save.removable), nil
	default:
		return qtMediaWork{}, localize.New("This medium cannot be changed while the machine is running.")
	}
}

func (s *machineSession) planQtCartridge(path string, save func(string, string) error) qtMediaWork {
	var cartridge *msx.CartridgeImage
	var battery *cartridgeNVRAM
	current, mapper := s.roms.Cartridge, s.opts.mapper
	var store nvramStore
	if s.store != nil {
		store.rtcPath = s.store.rtcPath
	}
	return qtMediaWork{
		prepare: func() error {
			if path != "" {
				var err error
				cartridge, err = loadCartridge(path, mapper)
				if err != nil {
					return err
				}
			}
			if cartridge.SRAMSize() != current.SRAMSize() || cartridge.SRAMSize() != 0 &&
				(cartridge.Mapper() != current.Mapper() || cartridge.SRAMROMDigest() != current.SRAMROMDigest()) {
				next, err := store.readCartridge(cartridge)
				if err != nil {
					return err
				}
				battery = &next
			}
			return nil
		},
		beginCommit: saveQtRemovable(save, "cartridge", path),
		install: func() error {
			s.opts.cartridge, s.roms.Cartridge = path, cartridge
			s.nextCartridgeNVRAM = battery
			s.coldReset = true
			return nil
		},
	}
}

func (s *machineSession) planQtDisk(kind string, slot int, spec imageSpec, create bool, save qtMediaPersistence) (qtMediaWork, error) {
	floppy := kind == "floppy"
	index, saveImage := slot, save.hardDisk
	if floppy {
		if slot < 0 || slot >= floppyCount || !s.hasQtFloppies() {
			return qtMediaWork{}, localize.New("The machine has no such floppy drive.")
		}
		index, saveImage = floppyBase+slot, save.floppy
	} else if slot < 0 || slot >= floppyBase || !s.hasQtHardDisks() {
		return qtMediaWork{}, localize.New("The machine has no such hard disk position.")
	}
	current := s.opts.images[index]
	if !create && current.path == spec.path {
		if current.writable == spec.writable || !floppy && spec.path == "" {
			if saveImage != nil {
				return qtMediaWork{
					beginCommit: func() (func() error, error) {
						return func() error { return saveImage(slot, spec) }, nil
					},
					install: func() error { return nil },
				}, nil
			}
			return qtMediaWork{}, nil
		}
		return qtMediaWork{}, localize.New("Eject the disk before changing its write mode.")
	}

	ctx := s.ctx
	sunrise := !floppy && s.opts.diskHardware == "sunrise"
	var medium *imageMedium
	var created string
	var retiredErr error
	attachError := func(err error) error {
		if err == nil {
			return nil
		}
		if floppy {
			err = localize.Errorf("Floppy %c: %w", 'A'+slot, err)
		}
		if created != "" {
			err = localize.Errorf("Created %s but could not insert it: %w", created, err)
		}
		return err
	}
	return qtMediaWork{
		prepare: func() error {
			var err error
			if create {
				created, err = newQtDiskImage(spec.path)
				if err != nil {
					return err
				}
				spec.path, spec.writable = created, true
			}
			spec.configured = floppy || spec.path != ""
			medium, err = prepareImageReplacement(ctx, index, spec, sunrise)
			return attachError(err)
		},
		beginCommit: func() (func() error, error) {
			if err := s.disks.validateImageReplacement(index, medium); err != nil {
				return nil, attachError(err)
			}
			old := s.disks.bays[index]
			if old.file == nil && saveImage == nil {
				return nil, nil
			}
			return func() error {
				if old.file != nil && !old.readOnly {
					if err := old.file.Sync(); err != nil {
						return attachError(err)
					}
				}
				if saveImage != nil {
					if err := saveImage(slot, spec); err != nil {
						return attachError(err)
					}
				}
				retiredErr = old.discard()
				return nil
			}, nil
		},
		install: func() error {
			s.disks.installImage(index, medium)
			s.opts.images[index] = spec
			if floppy {
				s.machine.CancelBlockTransferFor(byte(index))
			} else {
				s.coldReset = true
			}
			return attachError(retiredErr)
		},
		discard: func() error { return medium.discard() },
	}, nil
}

func (p qtProfile) saveFloppy(slot int, image imageSpec) error {
	return p.saveDiskImage(fmt.Sprintf("floppy-%d", slot+1), image, false)
}

func (p qtProfile) saveHardDisk(slot int, image imageSpec) error {
	return p.saveDiskImage(fmt.Sprintf("ide-%d", slot+1), image, true)
}

func (p qtProfile) saveDiskImage(key string, image imageSpec, hard bool) error {
	// Read the current profile so media changes preserve unrelated settings.
	current, err := readQtProfile(p.directory)
	if err != nil {
		return err
	}
	if current.ID != p.ID || !current.rawDrive(key) || hard && current.value("disk") != p.value("disk") {
		return localize.New("The machine's disk configuration changed.")
	}
	if !hard && current.value("disk") == "sunrise" {
		// Persist the hardware even when ejecting the last floppy.
		current.Values["sunrise-floppy"] = "on"
	}
	if image.path == "" {
		delete(current.Values, key)
		delete(current.Values, key+"-write")
	} else {
		current.Values[key] = current.storePath(image.path)
		current.setDiskWriteMode(key, image.writable)
	}
	return current.save()
}

func (s *machineSession) planQtCassette(path string, save func(string, string) error) qtMediaWork {
	var tape *cassette.CAS
	return qtMediaWork{
		prepare: func() error {
			if path != "" {
				info, err := os.Stat(path)
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() {
					return localize.New("Expected a regular cassette image file.")
				}
			}
			var err error
			tape, err = readCassette(path)
			return err
		},
		beginCommit: saveQtRemovable(save, "cassette", path),
		install: func() error {
			if tape == nil {
				s.machine.SetCassetteInput(nil)
			} else {
				s.machine.SetCassetteInput(tape)
			}
			s.tape, s.opts.tape = tape, path
			return nil
		},
	}
}

func saveQtRemovable(save func(string, string) error, kind, path string) func() (func() error, error) {
	if save == nil {
		return nil
	}
	return func() (func() error, error) {
		return func() error { return save(kind, path) }, nil
	}
}

func (p qtProfile) saveRemovable(kind, path string) error {
	current, err := readQtProfile(p.directory)
	if err != nil {
		return err
	}
	key, enabled := "tape", "cassette-deck"
	if kind == "cartridge" {
		key, enabled = "cartridge", "removable-cartridge"
	}
	if current.ID != p.ID || current.value(enabled) != "on" ||
		kind == "cartridge" && (current.value("disk") == "sunrise" || current.value("mapper") != p.value("mapper")) {
		return localize.New("The machine's media configuration changed.")
	}
	current.Values[key] = current.storePath(path)
	return current.save()
}

func (s *vsxStorage) volumeProfileMedia(r *vsxVolumeReplacement) map[int]qtLogicalMedium {
	media := make(map[int]qtLogicalMedium)
	mapped := s.drives[r.slot]
	for slot, drive := range s.drives {
		if drive != mapped {
			continue
		}
		spec := s.opts.vsxImages[slot]
		spec.path, spec.writable = r.spec.path, r.spec.writable
		media[slot] = qtLogicalMedium{image: spec}
	}
	if len(media) > 1 {
		// An empty image has no file identity to associate its partitions
		// with the same controller port on the next boot.
		for slot, medium := range media {
			base, _ := controllerPorts(medium.image.bus)
			medium.image.port, medium.image.hasPort = mapped.unit-base, true
			media[slot] = medium
		}
	}
	return media
}

func qtProfileMediaError(err error) error {
	if err == nil {
		return nil
	}
	return localize.Errorf("The medium changed but could not be saved to the profile: %w", err)
}

func (p qtProfile) saveLogicalMedia(media map[int]qtLogicalMedium) error {
	current, err := readQtProfile(p.directory)
	if err != nil {
		return err
	}
	changed := localize.New("The machine's disk configuration changed.")
	if current.ID != p.ID || current.value("disks") != "vsx" || current.value("disk-basic") != p.value("disk-basic") {
		return changed
	}
	for slot, medium := range media {
		key := "drive-" + string(qtDriveLetters[slot])
		spec := medium.image
		if !current.driveConfigured(key) || current.value(key+"-controller") != spec.controller {
			return changed
		}
		if spec.controller != "" {
			partition, _ := strconv.ParseUint(current.value(key+"-partition"), 10, 32)
			bus := current.value(key + "-bus")
			if bus == "" {
				bus = "ide"
			}
			if uint32(partition) != spec.partition || bus != spec.bus {
				return changed
			}
			expectedPort := p.value(key + "-port")
			actualPort := current.value(key + "-port")
			if actualPort != expectedPort && (!spec.hasPort || actualPort != strconv.Itoa(spec.port)) {
				return changed
			}
		}
		current.setLogicalMedium(key, medium.root, spec)
	}
	return current.save()
}
