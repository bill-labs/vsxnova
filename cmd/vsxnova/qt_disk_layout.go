// SPDX-License-Identifier: GPL-3.0-or-later
//go:build msxqt

package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"

	"go.one-one.info/emulation/diskfs/diskpart"
	"go.one-one.info/emulation/diskfs/fatfs"
	"go.one-one.info/emulation/diskfs/imagefs"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

const sectorsPerMiB = 1024 * 1024 / sectorSize

type qtPartitionPlan struct {
	Number   uint32
	SizeMiB  uint32
	FAT      fatfs.FormatType
	Label    string
	Format   bool
	Bootable bool
	Remove   bool
}

type qtDiskPlan struct {
	Kind          string
	SizeMiB       uint32
	Revision      string
	ConfirmDevice bool
	WholeDisk     *qtPartitionPlan
	Partitions    []qtPartitionPlan
}

func (plan qtDiskPlan) volumes() []qtPartitionPlan {
	if whole := plan.WholeDisk; whole != nil {
		return []qtPartitionPlan{{FAT: whole.FAT, Label: whole.Label, Format: whole.Format}}
	}
	return plan.Partitions
}

type qtDiskLayout struct {
	Revision       string
	Size           int64
	Device         bool
	CanRepartition bool
	Partitions     []qtDiskPartition
}

type qtDiskPartition struct {
	diskpart.Partition
	FAT         fatfs.FormatType
	ReadableFAT bool
}

func diskPartitionType(fat fatfs.FormatType) (byte, error) {
	switch fat {
	case fatfs.FormatFAT12:
		return 0x01, nil
	case fatfs.FormatFAT16:
		return 0x0e, nil
	case fatfs.FormatFAT32:
		return 0x0c, nil
	default:
		return 0, localize.New("Choose FAT12, FAT16 or FAT32.")
	}
}

func diskPartitionFAT(partType byte) fatfs.FormatType {
	switch partType {
	case 0x01:
		return fatfs.FormatFAT12
	case 0x04, 0x06, 0x0e:
		return fatfs.FormatFAT16
	case 0x0b, 0x0c:
		return fatfs.FormatFAT32
	}
	return 0
}

func formatDiskPartition(ctx context.Context, target fatfs.FormatTarget, part diskpart.MBREntry, plan qtPartitionPlan, codepage uint32, dos1 bool) error {
	if !plan.Format {
		return nil
	}
	start, size := int64(part.Start)*sectorSize, int64(part.Sectors)*sectorSize
	options := fatfs.FormatOptions{Type: plan.FAT, Label: plan.Label, OEMCodepage: codepage, HiddenSectors: part.Start}
	if dos1 {
		if plan.FAT != fatfs.FormatFAT12 || part.Sectors > 16*sectorsPerMiB {
			return localize.New("Original Disk BASIC requires FAT12 partitions of at most 16 MiB.")
		}
		// DOS1 can buffer only three sectors of FAT12 entries.
		options.ClusterSize = 512
		for part.Sectors/(options.ClusterSize/512) > 1022 {
			options.ClusterSize *= 2
		}
	}
	if part.Number == 0 && part.Sectors == 1440 && plan.FAT == fatfs.FormatFAT12 {
		options.ClusterSize, options.Heads, options.SectorsPerTrack = 1024, 2, 9
		options.RootEntries, options.Media, options.MSXFloppyBoot = 112, 0xf9, true
	}
	if err := fatfs.Format(ctx, diskFormatRange{target, start, size}, uint64(size), options); err != nil {
		if part.Number == 0 {
			return localize.Errorf("whole disk: format FAT%d: %w", plan.FAT, err)
		}
		return localize.Errorf("partition %d: format FAT%d: %w", part.Number, plan.FAT, err)
	}
	return nil
}

func alignedPartitionStart(sector uint32) uint32 {
	if sector > sn.MaxUint32-sectorsPerMiB+1 {
		return sn.MaxUint32
	}
	return (sector + sectorsPerMiB - 1) &^ (sectorsPerMiB - 1)
}

func qtPlanNewDisk(plan qtDiskPlan, maxSectors uint32) ([]diskpart.MBREntry, uint32, error) {
	if plan.SizeMiB < 2 || plan.SizeMiB > maxSectors/sectorsPerMiB {
		return nil, 0, localize.Errorf("Specify an image size between 2 and %d MiB.", maxSectors/sectorsPerMiB)
	}
	total := plan.SizeMiB * sectorsPerMiB
	if plan.WholeDisk != nil {
		if len(plan.Partitions) != 0 {
			return nil, 0, localize.New("Choose the whole disk or a partition table.")
		}
		return []diskpart.MBREntry{{Sectors: total}}, total, nil
	}
	if len(plan.Partitions) == 0 || len(plan.Partitions) > 256 {
		return nil, 0, localize.New("Specify the whole disk or between 1 and 256 partitions.")
	}
	var entries []diskpart.MBREntry
	start := uint32(sectorsPerMiB)
	for index, part := range plan.Partitions {
		if part.Remove {
			return nil, 0, localize.New("A new image cannot contain partition removal requests.")
		}
		partType, err := diskPartitionType(part.FAT)
		if err != nil {
			return nil, 0, err
		}
		number := uint32(index + 1)
		if len(plan.Partitions) > 4 && index != 0 {
			number = uint32(index + 4)
			// Leave a free sector before each aligned logical partition.
			start = alignedPartitionStart(start + 1)
		}
		if part.SizeMiB == 0 || start >= total || part.SizeMiB > (total-start)/sectorsPerMiB {
			return nil, 0, localize.Errorf("partition %d does not fit in the image", index+1)
		}
		sectors := part.SizeMiB * sectorsPerMiB
		entries = append(entries, diskpart.MBREntry{Number: number, Start: start, Sectors: sectors, Type: partType, Bootable: part.Bootable})
		start += sectors
	}
	return entries, total, nil
}

type qtCreatedDisk struct {
	Path       string
	Partition  uint32
	Attachable bool
}

func (d *qtDesktop) createDraftDisk(key, path string, plan qtDiskPlan) (qtCreatedDisk, error) {
	p := d.draft
	preset := p.newDiskFormat(key)
	if preset == qtInvalidDisk {
		return qtCreatedDisk{}, localize.New("Invalid disk slot.")
	}
	if plan.Kind == "floppy" && preset != qtHardDisk {
		path, err := newQtDiskImage(path)
		if err != nil {
			return qtCreatedDisk{}, err
		}
		return qtCreatedDisk{Path: path, Attachable: true}, nil
	}
	if plan.Kind != "hard" || preset != qtHardDisk && !isQtDriveKey(key) {
		return qtCreatedDisk{}, localize.New("This disk slot requires a floppy image.")
	}
	if !filepath.IsAbs(path) {
		return qtCreatedDisk{}, localize.New("Select a filename for the new disk image.")
	}
	path = filepath.Clean(path)
	if filepath.Ext(path) == "" {
		path += ".img"
	}
	volumes := plan.volumes()
	if err := d.validateDiskFormats(volumes, preset == qtHardDisk); err != nil {
		return qtCreatedDisk{}, err
	}
	entries, total, err := qtPlanNewDisk(plan, p.newDiskMaxSectors(key))
	if err != nil {
		return qtCreatedDisk{}, err
	}
	codepage, err := d.draftDiskCodepage()
	if err != nil {
		return qtCreatedDisk{}, err
	}
	if err := createDiskFile(path, func(file *os.File) error {
		if err := file.Truncate(int64(total) * sectorSize); err != nil {
			return err
		}
		if plan.WholeDisk == nil {
			if err := diskpart.WriteMBR(file, [sectorSize]byte{}, total, entries); err != nil {
				return err
			}
		}
		for index, entry := range entries {
			if err := formatDiskPartition(context.Background(), file, entry, volumes[index], codepage, p.value("disk-basic") == "on"); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return qtCreatedDisk{}, err
	}
	created := qtCreatedDisk{Path: path, Attachable: preset == qtHardDisk}
	for index, part := range volumes {
		if part.Format {
			created.Partition, created.Attachable = entries[index].Number, true
			break
		}
	}
	return created, nil
}

func (d *qtDesktop) validateDiskFormats(parts []qtPartitionPlan, ideImage bool) error {
	for _, part := range parts {
		if part.Remove || !part.Format && part.Number != 0 {
			continue
		}
		if ideImage && part.FAT == fatfs.FormatFAT32 {
			return localize.New("IDE disk images require FAT12 or FAT16.")
		}
		if d.draft.value("disk-basic") == "on" && part.FAT != fatfs.FormatFAT12 {
			return localize.New("Original Disk BASIC requires FAT12.")
		}
	}
	return nil
}

type editorDisk struct {
	*os.File
	info     os.FileInfo
	size     int64
	device   bool
	identity uint64
}

func openEditorDisk(path string, writable, confirmDevice bool) (_ *editorDisk, err error) {
	flags := os.O_RDONLY
	if writable {
		flags = os.O_RDWR
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filepath.Base(path)
	info, err := root.Stat(name)
	if err != nil {
		return nil, err
	}
	device := info.Mode().Type() == os.ModeDevice
	if !info.Mode().IsRegular() && !device {
		return nil, localize.New("Select a disk image file or a whole block device.")
	}
	if device {
		if writable && !confirmDevice {
			return nil, localize.New("Confirm changes to the physical disk first.")
		}
		flags, err = editorBlockDeviceFlags(flags, writable)
		if err != nil {
			return nil, err
		}
	}
	file, err := root.OpenFile(name, flags, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = file.Close()
		}
	}()
	actual, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if actual.Mode().Type() != info.Mode().Type() || !os.SameFile(info, actual) {
		return nil, localize.New("The disk changed while it was being opened.")
	}
	if err = lockImage(file, writable); err != nil {
		return nil, localize.Errorf("disk is in use: %w", err)
	}
	disk := &editorDisk{File: file, info: actual, size: actual.Size(), device: device}
	if device {
		disk.size, disk.identity, err = editorBlockDeviceGeometry(file, actual)
		if err != nil {
			return nil, err
		}
	}
	if disk.size < sectorSize || disk.size%sectorSize != 0 || disk.size/sectorSize > sn.MaxUint32 {
		return nil, localize.New("The disk editor requires 512-byte sectors and a capacity below 2 TiB.")
	}
	return disk, nil
}

type editorLayoutReader struct {
	source io.ReaderAt
	boot   *[sectorSize]byte
	digest hash.Hash
}

func (r editorLayoutReader) ReadAt(data []byte, offset int64) (int, error) {
	if offset == 0 && len(data) <= len(r.boot) {
		n := copy(data, r.boot[:])
		r.digest.Write(data[:n])
		return n, nil
	}
	n, err := r.source.ReadAt(data, offset)
	r.digest.Write(data[:n])
	return n, err
}

func readEditorLayout(disk *editorDisk, codepage uint32) (qtDiskLayout, [sectorSize]byte, error) {
	var boot [sectorSize]byte
	if _, err := disk.ReadAt(boot[:], 0); err != nil {
		return qtDiskLayout{}, boot, err
	}
	if disk.device && disk.size >= 2*sectorSize {
		// Check both GPT headers, including when the protective MBR is damaged.
		for _, offset := range []int64{sectorSize, disk.size - sectorSize} {
			var signature [8]byte
			if _, err := disk.ReadAt(signature[:], offset); err != nil {
				return qtDiskLayout{}, boot, err
			}
			if string(signature[:]) == "EFI PART" {
				return qtDiskLayout{}, boot, localize.New("Use a system partition editor for GPT disks.")
			}
		}
	}
	digest := sha256.New()
	parts, err := diskpart.Scan(editorLayoutReader{disk, &boot, digest}, uint64(disk.size))
	layout := qtDiskLayout{
		Revision: fmt.Sprintf("%t:%d:%d:%d:%x", disk.device, disk.identity, disk.size, disk.info.ModTime().UnixNano(), digest.Sum(nil)),
		Size:     disk.size, Device: disk.device, CanRepartition: true, Partitions: []qtDiskPartition{},
	}
	if err == nil {
		image, err := imagefs.New(disk.File, disk.size, true)
		if err != nil {
			return qtDiskLayout{}, boot, err
		}
		for _, part := range parts {
			entry := qtDiskPartition{Partition: part, FAT: diskPartitionFAT(part.Type)}
			if volume, err := image.OpenPartition(context.Background(), part.Number, codepage); err == nil {
				if geometry, err := volume.FATGeometry(context.Background()); err == nil {
					entry.FAT, entry.ReadableFAT = fatfs.FormatType(geometry.FATBits), true
				}
			}
			layout.Partitions = append(layout.Partitions, entry)
			layout.CanRepartition = layout.CanRepartition && part.Number <= 4
		}
		return layout, boot, nil
	}
	// An empty image or an empty MBR may receive its first partition table.
	var blank [sectorSize]byte
	if boot == blank || boot[510] == 0x55 && boot[511] == 0xaa && slices.Equal(boot[446:510], blank[446:510]) && boot[0] != 0xeb && boot[0] != 0xe9 {
		return layout, boot, nil
	}
	image, imageErr := imagefs.New(disk.File, disk.size, true)
	if imageErr == nil {
		if volume, imageErr := image.OpenPartition(context.Background(), 0, codepage); imageErr == nil {
			if geometry, imageErr := volume.FATGeometry(context.Background()); imageErr == nil {
				layout.CanRepartition = false
				layout.Partitions = append(layout.Partitions, qtDiskPartition{
					Partition: diskpart.Partition{Size: uint64(disk.size)}, FAT: fatfs.FormatType(geometry.FATBits), ReadableFAT: true,
				})
				return layout, boot, nil
			}
		}
	}
	return qtDiskLayout{}, boot, localize.Errorf("unsupported or damaged disk layout: %w", err)
}

func (d *qtDesktop) draftDiskLayout(path string) (qtDiskLayout, error) {
	cp, err := d.draftDiskCodepage()
	if err != nil {
		return qtDiskLayout{}, err
	}
	path, err = filepath.EvalSymlinks(d.draft.resolvePath(path))
	if err != nil {
		return qtDiskLayout{}, err
	}
	disk, err := openEditorDisk(path, false, false)
	if err != nil {
		return qtDiskLayout{}, err
	}
	defer disk.Close()
	layout, _, err := readEditorLayout(disk, cp)
	return layout, err
}

func findDiskPartitionSpace(total, need uint32, entries []diskpart.MBREntry) (uint32, bool) {
	ordered := slices.Clone(entries)
	slices.SortFunc(ordered, func(a, b diskpart.MBREntry) int { return cmp.Compare(a.Start, b.Start) })
	start := uint32(sectorsPerMiB)
	for _, entry := range ordered {
		if start <= entry.Start && need <= entry.Start-start {
			return start, true
		}
		start = max(start, alignedPartitionStart(entry.Start+entry.Sectors))
	}
	return start, start < total && need <= total-start
}

func prepareDiskPartitionEdits(ctx context.Context, edit *diskPartitionEdit, boot [sectorSize]byte, layout qtDiskLayout, plan qtDiskPlan, cp uint32, dos1 bool) error {
	total := uint32(layout.Size / sectorSize)
	if plan.WholeDisk != nil {
		if len(plan.Partitions) != 0 || len(layout.Partitions) != 0 || !plan.WholeDisk.Format {
			return localize.New("Only a disk without volumes can be formatted as a whole disk here.")
		}
		return formatDiskPartition(ctx, &edit.format, diskpart.MBREntry{Sectors: total}, *plan.WholeDisk, cp, dos1)
	}
	entries := make([]diskpart.MBREntry, 0, len(layout.Partitions))
	edits := make(map[uint32]qtPartitionPlan)
	var additions []qtPartitionPlan
	for _, change := range plan.Partitions {
		if change.Number == 0 && change.SizeMiB > 0 {
			additions = append(additions, change)
			continue
		}
		if _, exists := edits[change.Number]; exists {
			return localize.New("Duplicate partition edit.")
		}
		edits[change.Number] = change
	}
	structureChanged := len(additions) > 0
	for _, current := range layout.Partitions {
		entry := diskpart.MBREntry{Number: current.Number, Start: uint32(current.Offset / sectorSize), Sectors: uint32(current.Size / sectorSize), Type: current.Type, Bootable: current.Bootable}
		if change, ok := edits[current.Number]; ok {
			delete(edits, current.Number)
			if change.Remove {
				structureChanged = true
				continue
			}
			if current.Number != 0 {
				entry.Bootable = change.Bootable
				if change.Format {
					var err error
					entry.Type, err = diskPartitionType(change.FAT)
					if err != nil {
						return err
					}
				}
				if entry.Bootable != current.Bootable || entry.Type != current.Type {
					if err := edit.table.setPartition(current.EntryOffset, entry); err != nil {
						return err
					}
				}
			}
			if err := formatDiskPartition(ctx, &edit.format, entry, change, cp, dos1); err != nil {
				return err
			}
		}
		entries = append(entries, entry)
	}
	if len(edits) > 0 {
		return localize.New("A selected partition no longer exists.")
	}
	if !structureChanged {
		return nil
	}
	if !layout.CanRepartition {
		return localize.New("Adding or removing partitions requires a primary MBR layout.")
	}
	kept := len(entries)
	for _, addition := range additions {
		partType, err := diskPartitionType(addition.FAT)
		if err != nil {
			return err
		}
		if len(entries) >= 4 || addition.SizeMiB > total/sectorsPerMiB {
			return localize.New("There is no room for another primary partition.")
		}
		number := uint32(1)
		for slices.ContainsFunc(entries, func(entry diskpart.MBREntry) bool { return entry.Number == number }) {
			number++
		}
		sectors := addition.SizeMiB * sectorsPerMiB
		start, ok := findDiskPartitionSpace(total, sectors, entries)
		if !ok {
			return localize.New("There is not enough contiguous space for the new partition.")
		}
		entry := diskpart.MBREntry{Number: number, Start: start, Sectors: sectors, Type: partType, Bootable: addition.Bootable}
		entries = append(entries, entry)
		if err := formatDiskPartition(ctx, &edit.format, entry, addition, cp, dos1); err != nil {
			return err
		}
	}
	if err := diskpart.WriteMBR(&edit.table, boot, total, entries); err != nil {
		return err
	}
	// Retain the original CHS fields of surviving entries.
	mbr := edit.table.sectors[0]
	for _, entry := range entries[:kept] {
		offset := 446 + (entry.Number-1)*16
		copy(mbr.after[offset:offset+16], boot[offset:offset+16])
		setPartitionAttributes(mbr.after[offset:], entry)
	}
	return nil
}

func (d *qtDesktop) editDraftDisk(key, path string, plan qtDiskPlan) (err error) {
	preset := d.draft.newDiskFormat(key)
	if preset != qtHardDisk && (preset == qtInvalidDisk || !isQtDriveKey(key)) {
		return localize.New("Invalid disk slot.")
	}
	if err := d.validateDiskFormats(plan.volumes(), preset == qtHardDisk); err != nil {
		return err
	}
	cp, err := d.draftDiskCodepage()
	if err != nil {
		return err
	}
	path, err = filepath.EvalSymlinks(d.draft.resolvePath(path))
	if err != nil {
		return err
	}
	disk, err := openEditorDisk(path, true, plan.ConfirmDevice)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, disk.Close()) }()
	layout, boot, err := readEditorLayout(disk, cp)
	if err != nil {
		return err
	}
	if layout.Revision != plan.Revision {
		return localize.New("The disk changed. Reopen the partition editor.")
	}
	ctx := context.Background()
	edit := diskPartitionEdit{table: diskTableEdits{source: disk, sectors: make(map[int64]*diskTableSector)}}
	if err := prepareDiskPartitionEdits(ctx, &edit, boot, layout, plan, cp, d.draft.value("disk-basic") == "on"); err != nil {
		return err
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(disk.info, current) || !disk.info.ModTime().Equal(current.ModTime()) || disk.info.Size() != current.Size() {
		return localize.New("The disk changed. Reopen the partition editor.")
	}
	formatsWholeDisk := len(edit.format) > 0 && edit.format[0].offset == 0
	reloadTable := disk.device && (edit.table.changed() || formatsWholeDisk)
	if disk.device {
		size, identity, err := editorBlockDeviceGeometry(disk.File, current)
		if err != nil {
			return err
		}
		if size != disk.size || identity != disk.identity {
			return localize.New("The device media changed. Reopen the partition editor.")
		}
	}
	if reloadTable {
		// Check that Linux can reread the table while we hold the device,
		// before committing changes to its layout.
		if err := rereadEditorBlockDevice(disk.File); err != nil {
			return localize.Errorf("cannot reload the current device partition table: %w", err)
		}
	}
	if err := edit.apply(ctx, disk); err != nil {
		return err
	}
	if reloadTable {
		if err := rereadEditorBlockDevice(disk.File); err != nil {
			return localize.Errorf("the disk was updated, but Linux could not reload its partition table: %w", err)
		}
	}
	return nil
}

func (d *qtDesktop) draftDiskAction(action, key, path, payload string) (map[string]any, error) {
	if action == "machine-draft-image-layout" {
		layout, err := d.draftDiskLayout(path)
		return map[string]any{"Layout": layout}, err
	}
	var plan qtDiskPlan
	if err := json.Unmarshal([]byte(payload), &plan); err != nil {
		return nil, localize.New("Invalid disk image plan.")
	}
	if action == "machine-draft-create-image" {
		created, err := d.createDraftDisk(key, path, plan)
		if errors.Is(err, os.ErrExist) {
			return nil, localize.New("A file with this name already exists. Choose a different filename.")
		}
		return map[string]any{"Created": created}, err
	}
	return nil, d.editDraftDisk(key, path, plan)
}
