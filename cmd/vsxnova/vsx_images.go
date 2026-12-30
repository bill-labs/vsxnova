// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/hostfs"
	"go.one-one.info/emulation/diskfs/imagefs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

type mappedImage struct {
	image *imagefs.Image
	info  os.FileInfo
	unit  int
}

type vsxStorage struct {
	opts        options
	codepage    uint32
	images      []*mappedImage
	drives      [8]*mappedImage
	folders     [8]*hostfs.Directory
	directories [8]diskfs.Directory
	shellDrives [8]*shellDrive
	shellFiles  *dosfs.Files
}

func openVSXStorage(ctx context.Context, opts options, codepage uint32, disks *imageDisks) (_ *vsxStorage, err error) {
	s := &vsxStorage{opts: opts, codepage: codepage}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
		}
	}()
	for slot, spec := range opts.vsxImages {
		if spec.path == "" {
			continue
		}
		if err := s.openDrive(ctx, slot, spec); err != nil {
			return nil, localize.Errorf("drive %c: %s: %w", 'A'+slot, spec.path, err)
		}
	}
	if err := s.attachControllers(&disks.shared); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *vsxStorage) attachControllers(ports *[imageSlots]*mappedImage) error {
	// Reserve explicit ports before allocating automatic ports.
	shared := *ports
	for _, explicit := range []bool{true, false} {
		for slot, spec := range s.opts.vsxImages {
			if spec.controller == "" || spec.hasPort != explicit {
				continue
			}
			if s.drives[slot] == nil {
				base, _ := controllerPorts(spec.bus)
				if occupant := shared[base+spec.port]; spec.hasPort && occupant != nil && occupant.image != nil && occupant.info == nil {
					s.drives[slot] = occupant
				} else {
					mapped := &mappedImage{image: &imagefs.Image{}, unit: -1}
					s.images = append(s.images, mapped)
					s.drives[slot] = mapped
				}
				s.directories[slot] = emptyLogicalDisk{}
			}
			if err := s.drives[slot].attach(spec, &shared); err != nil {
				return localize.Errorf("drive %c: %s: %w", 'A'+slot, spec.path, err)
			}
		}
	}
	*ports = shared
	return nil
}

func (s *vsxStorage) openDrive(ctx context.Context, slot int, spec vsxImageSpec) error {
	medium, err := s.openImage(spec.path, spec.writable)
	if err != nil {
		return err
	}
	directory, err := medium.image.OpenVolume(ctx, spec.partition, s.codepage)
	if err != nil {
		return err
	}
	s.drives[slot], s.directories[slot] = medium, directory
	return nil
}

func controllerPorts(bus string) (base, count int) {
	if bus == "floppy" {
		return floppyBase, floppyCount
	}
	return 0, msx.SunriseDevices
}

func (medium *mappedImage) attach(spec vsxImageSpec, shared *[imageSlots]*mappedImage) error {
	base, ports := controllerPorts(spec.bus)
	if medium.unit >= 0 {
		if medium.unit < base || medium.unit >= base+ports || spec.hasPort && medium.unit != base+spec.port {
			return localize.New("the image is already attached to a different controller port")
		}
		return nil
	}
	if spec.controller == "sunrise" && medium.image.Sectors() > msx.SunriseMaxSectors {
		return localize.New("image is too large for Sunrise IDE")
	}
	if spec.hasPort {
		unit := base + spec.port
		if shared[unit] != nil {
			return localize.Errorf("%s port %d is already occupied by another image", spec.bus, spec.port)
		}
		shared[unit], medium.unit = medium, unit
		return nil
	}
	for unit := base; unit < base+ports; unit++ {
		if shared[unit] == nil {
			shared[unit], medium.unit = medium, unit
			return nil
		}
	}
	return localize.Errorf("no free %s controller ports", spec.bus)
}

func (s *vsxStorage) findImage(info os.FileInfo, writable bool) (*mappedImage, error) {
	for _, mapped := range s.images {
		if mapped.info != nil && os.SameFile(info, mapped.info) {
			if mapped.image.ReadOnly() == writable {
				return nil, localize.New("conflicting readonly properties for the same image")
			}
			return mapped, nil
		}
	}
	return nil, nil
}

func (s *vsxStorage) openImage(path string, writable bool) (*mappedImage, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if existing, err := s.findImage(info, writable); existing != nil || err != nil {
		return existing, err
	}
	if !info.Mode().IsRegular() {
		return nil, localize.New("expected a regular disk image file")
	}
	file, err := openVSXImageFile(path, writable)
	if err != nil {
		return nil, err
	}
	mapped, err := s.attachImage(file, writable)
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return mapped, nil
}

func openVSXImageFile(path string, writable bool) (*os.File, error) {
	flags := os.O_RDONLY
	if writable {
		flags = os.O_RDWR
	}
	return os.OpenFile(path, flags, 0)
}

func (s *vsxStorage) attachImage(file *os.File, writable bool) (*mappedImage, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, localize.New("expected a regular disk image file")
	}
	if existing, err := s.findImage(info, writable); existing != nil || err != nil {
		if err == nil {
			err = localize.New("image path changed while opening")
		}
		return nil, err
	}
	if err := lockImage(file, writable); err != nil {
		return nil, localize.Errorf("lock disk image: %w", err)
	}
	image, err := imagefs.New(file, info.Size(), !writable)
	if err != nil {
		return nil, err
	}
	mapped := &mappedImage{image: image, info: info, unit: -1}
	s.images = append(s.images, mapped)
	return mapped, nil
}

func (s *vsxStorage) close() error {
	ctx := context.Background()
	err := errors.Join(s.closeShellDrives(ctx), s.closeFolders(ctx))
	for _, mapped := range s.images {
		err = errors.Join(err, mapped.image.Close(ctx))
	}
	return err
}

type mountedVolumeIdentity struct {
	info             os.FileInfo
	readOnly, target bool
}

type vsxVolumeReplacement struct {
	slot, unit int
	spec       imageSpec
	sunrise    bool
	mounted    []mountedVolumeIdentity
	codepage   uint32
	file       *os.File
	same       bool
	candidate  *mappedImage
	backings   map[uint32]*imagefs.Directory
	detached   bool
	detachErr  error
}

// Snapshot the mounted identities and partition requirements on the machine
// lane. The worker never reads the live storage or its mounted volume list.
func (s *vsxStorage) planVolumeReplacement(slot int, spec imageSpec) (*vsxVolumeReplacement, error) {
	if slot < 0 || slot >= len(s.drives) || s.drives[slot] == nil {
		return nil, localize.New("Drive has no VSX image position")
	}
	mapped := s.drives[slot]
	r := &vsxVolumeReplacement{slot: slot, unit: mapped.unit, spec: spec, sunrise: s.opts.diskHardware == "sunrise"}
	if spec.path != "" {
		r.codepage = s.codepage
		r.backings = make(map[uint32]*imagefs.Directory)
		for index, drive := range s.drives {
			if drive == mapped {
				r.backings[s.opts.vsxImages[index].partition] = nil
			}
		}
		for _, image := range s.images {
			if image.info != nil {
				r.mounted = append(r.mounted, mountedVolumeIdentity{image.info, image.image.ReadOnly(), image == mapped})
			}
		}
	}
	return r, nil
}

func (r *vsxVolumeReplacement) prepare(ctx context.Context) error {
	if r.spec.path == "" {
		return nil
	}
	path, err := filepath.Abs(r.spec.path)
	if err != nil {
		return err
	}
	r.spec.path = path
	original, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !original.Mode().IsRegular() {
		return localize.New("expected a regular disk image file")
	}
	r.file, err = openVSXImageFile(path, r.spec.writable)
	if err != nil {
		return err
	}
	info, err := r.file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return localize.New("expected a regular disk image file")
	}
	for _, mounted := range r.mounted {
		if !os.SameFile(info, mounted.info) {
			continue
		}
		if mounted.readOnly == r.spec.writable {
			return localize.New("conflicting readonly properties for the same image")
		}
		if !mounted.target {
			return localize.New("the image is already mounted in another position")
		}
		r.same = true
		return nil
	}
	size := info.Size()
	if r.unit >= 0 && r.unit < floppyBase && r.sunrise && size > int64(msx.SunriseMaxSectors)*sectorSize {
		return localize.New("image is too large for Sunrise IDE")
	}
	if err := lockImage(r.file, r.spec.writable); err != nil {
		return localize.Errorf("lock disk image: %w", err)
	}
	image, err := imagefs.New(r.file, size, !r.spec.writable)
	if err != nil {
		return err
	}
	r.candidate = &mappedImage{image: image, info: info, unit: r.unit}
	for number := range r.backings {
		backing, err := image.OpenVolume(ctx, number, r.codepage)
		if err != nil {
			return err
		}
		r.backings[number] = backing
	}
	return nil
}

func (r *vsxVolumeReplacement) discard() error {
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

func (s *vsxStorage) flushVolumeReplacement(ctx context.Context, r *vsxVolumeReplacement) func() error {
	mapped := s.drives[r.slot]
	if r.same || mapped.info == nil {
		return nil
	}
	old := mapped.image
	return func() error {
		r.detached, r.detachErr = old.ReplaceMedium(ctx, nil, 0, true)
		if !r.detached {
			return r.detachErr
		}
		return nil
	}
}

// All letters referring to this image are updated together on the machine lane.
func (s *vsxStorage) installVolume(r *vsxVolumeReplacement) (bool, error) {
	if r.same {
		return false, nil
	}
	mapped := s.drives[r.slot]
	if !r.detached && r.candidate == nil {
		return false, r.detachErr
	}
	if r.candidate != nil {
		*mapped = *r.candidate
		r.file = nil
	} else {
		mapped.info = nil
	}
	for index, drive := range s.drives {
		if drive != mapped {
			continue
		}
		s.opts.vsxImages[index].path, s.opts.vsxImages[index].writable = r.spec.path, r.spec.writable
		s.opts.emptyFileDrives[index] = r.spec.path == ""
		if r.candidate != nil {
			s.directories[index] = r.backings[s.opts.vsxImages[index].partition]
		}
		if shell := s.shellDrives[index]; shell != nil {
			shell.replaceMedium(s.directories[index], r.spec.path)
		}
	}
	return true, r.detachErr
}

func (s *machineSession) installVSXVolume(r *vsxVolumeReplacement, restart bool) error {
	changed, err := s.storage.installVolume(r)
	if !changed {
		return err
	}
	s.opts.vsxImages = s.storage.opts.vsxImages
	s.opts.emptyFileDrives = s.storage.opts.emptyFileDrives
	if restart {
		s.coldReset = true
	}
	medium := s.storage.drives[r.slot]
	if !restart && medium.unit >= 0 {
		s.machine.CancelBlockTransferFor(byte(medium.unit))
		if medium.unit < floppyBase && s.opts.diskHardware == "sunrise" {
			err = errors.Join(err, s.machine.RefreshSunriseMedium(byte(medium.unit)))
		}
	}
	if service, ok := s.extension.(*vsx.Service); ok {
		for index, drive := range s.storage.drives {
			if drive == medium {
				service.VolumeReplaced(index)
			}
		}
	}
	return err
}

func (s *vsxStorage) drvmap(language string, args []string) (string, error) {
	if len(args) == 0 {
		var listing strings.Builder
		for slot, path := range s.opts.driveRoots {
			if path != "" {
				listing.WriteString(localize.Format(language, "%c: FOLDER\r\n", 'A'+slot))
				continue
			}
			if mapped := s.drives[slot]; mapped != nil {
				mode := "RW"
				switch {
				case mapped.info == nil:
					mode = localize.Text(language, "EMPTY")
				case mapped.image.ReadOnly():
					mode = "RO"
				}
				number := s.opts.vsxImages[slot].partition
				listing.WriteString(localize.Format(language, "%c: IMAGE PARTITION %d %s", 'A'+slot, number, mode))
				if volume, ok := s.directories[slot].(*imagefs.Directory); ok && volume.SectorOnly() {
					listing.WriteByte(' ')
					listing.WriteString(localize.Text(language, "SECTORS ONLY"))
				}
				listing.WriteString("\r\n")
			} else if s.shellDrives[slot] != nil {
				fmt.Fprintf(&listing, "%c: %s\r\n", 'A'+slot, localize.Text(language, "EMPTY"))
			}
		}
		return listing.String(), nil
	}
	return "", localize.New("Use DRVMAP to list drive mappings")
}
