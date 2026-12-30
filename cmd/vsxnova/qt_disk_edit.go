// SPDX-License-Identifier: GPL-3.0-or-later
//go:build msxqt

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"slices"

	"go.one-one.info/emulation/diskfs/diskpart"
	"go.one-one.info/emulation/diskfs/fatfs"
	"go.one-one.info/vsxnova/internal/localize"
)

type diskPartitionEdit struct {
	format diskFormatWrites
	table  diskTableEdits
}

func (e *diskPartitionEdit) apply(ctx context.Context, target fatfs.FormatTarget) error {
	if err := e.format.apply(ctx, target); err != nil {
		return localize.Errorf("formatting failed. The selected volumes may have changed: %w", err)
	}
	// Publish newly formatted partitions only after their volumes are ready.
	return e.table.apply(target)
}

type diskFormatWrite struct {
	offset int64
	data   []byte
	count  int64
}

// The formatter emits long runs of identical sectors. Record them as ranges,
// retaining its write order and sync barriers without buffering whole volumes.
type diskFormatWrites []diskFormatWrite

func (w *diskFormatWrites) WriteAt(data []byte, offset int64) (int, error) {
	if len(*w) != 0 {
		last := &(*w)[len(*w)-1]
		if last.offset+last.count*int64(len(last.data)) == offset && bytes.Equal(last.data, data) {
			last.count++
			return len(data), nil
		}
	}
	*w = append(*w, diskFormatWrite{offset: offset, data: bytes.Clone(data), count: 1})
	return len(data), nil
}

func (w *diskFormatWrites) Sync() error {
	if len(*w) != 0 && (*w)[len(*w)-1].data != nil {
		*w = append(*w, diskFormatWrite{})
	}
	return nil
}

func (w diskFormatWrites) apply(ctx context.Context, target fatfs.FormatTarget) error {
	const batchSize = 128 * 1024
	for _, write := range w {
		if err := ctx.Err(); err != nil {
			return err
		}
		if write.data == nil {
			if err := target.Sync(); err != nil {
				return err
			}
			continue
		}
		copies := max(1, min(int64(batchSize/len(write.data)), write.count))
		block := write.data
		if copies > 1 {
			block = bytes.Repeat(block, int(copies))
		}
		for done := int64(0); done < write.count; done += copies {
			if err := ctx.Err(); err != nil {
				return err
			}
			n := int(min(copies, write.count-done)) * len(write.data)
			if err := writeDiskBytes(target, block[:n], write.offset+done*int64(len(write.data))); err != nil {
				return err
			}
		}
	}
	return nil
}

type diskTableSector struct {
	before, after [sectorSize]byte
}

type diskTableEdits struct {
	source  io.ReaderAt
	sectors map[int64]*diskTableSector
}

func (e *diskTableEdits) sector(offset int64) (*diskTableSector, error) {
	if sector := e.sectors[offset]; sector != nil {
		return sector, nil
	}
	sector := new(diskTableSector)
	if _, err := e.source.ReadAt(sector.before[:], offset); err != nil {
		return nil, err
	}
	sector.after = sector.before
	e.sectors[offset] = sector
	return sector, nil
}

// WriteAt accepts complete partition-table sectors from diskpart.WriteMBR.
func (e *diskTableEdits) WriteAt(data []byte, offset int64) (int, error) {
	if offset < 0 || offset%sectorSize != 0 || len(data) != sectorSize {
		return 0, localize.New("Invalid partition table sector.")
	}
	sector, err := e.sector(offset)
	if err != nil {
		return 0, err
	}
	return copy(sector.after[:], data), nil
}

func (e *diskTableEdits) setPartition(offset uint64, entry diskpart.MBREntry) error {
	sector, err := e.sector(int64(offset / sectorSize * sectorSize))
	if err != nil {
		return err
	}
	setPartitionAttributes(sector.after[offset%sectorSize:], entry)
	return nil
}

func setPartitionAttributes(record []byte, entry diskpart.MBREntry) {
	record[0] &^= 0x80
	if entry.Bootable {
		record[0] |= 0x80
	}
	record[4] = entry.Type
}

func (e *diskTableEdits) changed() bool {
	for _, sector := range e.sectors {
		if sector.before != sector.after {
			return true
		}
	}
	return false
}

func (e *diskTableEdits) apply(target fatfs.FormatTarget) error {
	var attempted []int64
	var err error
	for _, offset := range slices.Sorted(maps.Keys(e.sectors)) {
		sector := e.sectors[offset]
		if sector.before == sector.after {
			continue
		}
		attempted = append(attempted, offset)
		if err = writeDiskBytes(target, sector.after[:], offset); err != nil {
			break
		}
	}
	if len(attempted) == 0 {
		return nil
	}
	if err == nil {
		err = target.Sync()
	}
	if err == nil {
		return nil
	}
	var restoreErr error
	for _, offset := range attempted {
		restoreErr = errors.Join(restoreErr, writeDiskBytes(target, e.sectors[offset].before[:], offset))
	}
	restoreErr = errors.Join(restoreErr, target.Sync())
	if restoreErr != nil {
		err = errors.Join(err, localize.Errorf("could not restore the original partition table: %w", restoreErr))
	}
	return localize.Errorf("writing the partition table failed: %w", err)
}

func writeDiskBytes(target io.WriterAt, data []byte, offset int64) error {
	n, err := target.WriteAt(data, offset)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
