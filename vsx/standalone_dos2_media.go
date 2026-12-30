package vsx

import (
	"encoding/binary"
	"errors"
	"io"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	sn "go.one-one.info/sn-go"
)

func (d *dosSession) dos2Media(fn byte) msx.TrapDisposition {
	c := &d.service.machine.CPU
	var status dos2.Status
	switch fn {
	case 0x75: // RALLOC
		if c.A != 0 {
			d.diskAllocationMask = c.L
		}
		c.H, c.L = 0, d.diskAllocationMask
	case 0x76:
		return d.dos2Space()
	case 0x1b:
		return d.dos2Allocation()
	case 0x2f, 0x30, 0x73, 0x74:
		return d.transferVolumeSectors(fn)
	case 0x31:
		return d.dos2DiskParameters()
	case 0x67: // FORMAT
		drive := d.drive
		if c.B != 0 {
			drive = c.B - 1
		}
		switch {
		case !d.DriveFiles().Available(int(drive)):
			status = dos2.InvalidDrive
		case c.A >= 10 && c.A < 254:
			status = dos2.InvalidSubfunction
		default:
			status = dos2.CannotFormat
		}
	case 0x68: // RAMD: no DOS RAM disk is configured.
		if c.B != 0 && c.B != 255 {
			status = dos2.InvalidDevice
		}
		c.B = 0
	case 0x69: // BUFFERS: no sector buffers exist in VSX.
		if c.B != 0 {
			status = dos2.InvalidDevice
		}
		c.B = 0
	case 0x6a:
		return d.dos2Assign()
	case 0x6e: // DSKCHK
		if c.A != 0 {
			d.diskCheck = 0
			if c.B != 0 {
				d.diskCheck = 255
			}
		}
		c.B = d.diskCheck
	}
	return d.dos2Result(status)
}

func (d *dosSession) dos2Assign() msx.TrapDisposition {
	c, drives := &d.service.machine.CPU, d.dos2Drives
	var changed bool
	switch {
	case c.B > 8 || c.B != 0 && c.D > 8 && c.D != 255:
		return d.dos2Result(dos2.InvalidDrive)
	case c.B == 0:
		changed = drives.ResetAssignments()
		c.D = 0
	case c.D == 255:
		c.D = byte(drives.PhysicalDrive(int(c.B)-1) + 1)
		return d.dos2Result(0)
	default:
		if c.D == 0 {
			c.D = c.B
		}
		changed = drives.AssignDrive(int(c.B)-1, int(c.D)-1)
	}
	if changed {
		d.dos2.files.PruneDriveBindings()
		d.dos2.fcb.ClearDOS2Search()
	}
	return d.dos2Result(0)
}

func (d *dosSession) dos2Space() msx.TrapDisposition {
	c := &d.service.machine.CPU
	if c.A > 1 {
		return d.dos2Result(dos2.InvalidSubfunction)
	}
	drive := int(d.drive)
	if c.E != 0 {
		drive = int(c.E) - 1
	}
	files, ctx := d.DriveFiles(), d.service.ctx
	if !files.Available(drive) {
		return d.dos2Result(dos2.InvalidDrive)
	}
	physical := files.PhysicalDrive(drive)
	files = files.Physical()
	measure := files.FreeBytes
	var policy dos2AllocationPolicy
	if c.A == 1 {
		measure = files.TotalBytes
	} else {
		policy = d.dos2AllocationPolicy(drive)
	}
	var size uint64
	var err error
	return d.AwaitHostIO(func() {
		if policy.restricted {
			g, geometryErr := files.FATGeometry(ctx, physical)
			if geometryErr != nil && !errors.Is(geometryErr, diskfs.ErrNotSupported) {
				err = geometryErr
				return
			}
			if geometryErr == nil && g.FATBits == 16 && (policy.zeroFree || policy.err != nil) {
				err = policy.err
				return
			}
		}
		size, err = measure(ctx, physical)
	}, func() msx.TrapDisposition {
		if errors.Is(err, diskfs.ErrNotSupported) {
			return d.dos2Result(dos2.InvalidSubfunction)
		}
		if err != nil {
			return d.dos2Result(dos2.FileStatus(err))
		}
		kib := size / 1024
		if kib > sn.MaxUint32 {
			return d.dos2Result(dos2.InvalidSubfunction)
		}
		setBasicFilePair(&c.H, &c.L, uint16(kib>>16))
		setBasicFilePair(&c.D, &c.E, uint16(kib))
		setBasicFilePair(&c.B, &c.C, uint16(size%1024))
		return d.dos2Result(0)
	})
}

// dos2DiskParameters projects FAT12/16 geometry into the DOS2 parameter block.
func (d *dosSession) dos2DiskParameters() msx.TrapDisposition {
	c := &d.service.machine.CPU
	drive := d.drive + 1
	if c.L != 0 {
		drive = c.L
	}
	files, ctx := d.DriveFiles(), d.service.ctx
	if !files.Available(int(drive) - 1) {
		return d.dos2Result(dos2.InvalidDrive)
	}
	physical := files.PhysicalDrive(int(drive) - 1)
	files = files.Physical()
	address := c.DE()
	var block [32]byte
	valid := d.dos2OutputCapacity(address, len(block)) == len(block)
	var g diskfs.FATGeometry
	var err error
	return d.AwaitHostIO(func() {
		g, err = files.FATGeometry(ctx, physical)
	}, func() msx.TrapDisposition {
		if err != nil {
			return d.dos2Result(dos2.FileStatus(err))
		}
		if !dos2VolumeGeometrySupported(g) {
			return d.dos2Result(dos2.InvalidDevice)
		}
		if !valid {
			return d.dos2Result(dos2.TransferAbove64K)
		}
		put16 := func(offset int, value uint32) {
			binary.LittleEndian.PutUint16(block[offset:], uint16(value))
		}
		block[0] = drive
		put16(1, g.SectorSize)
		block[3] = byte(g.ClusterSectors)
		put16(4, g.Reserved)
		block[6] = byte(g.FATCopies)
		put16(7, g.RootEntries)
		sectors := g.DataStart + g.DataClusters*g.ClusterSectors
		if sectors <= 65535 {
			put16(9, sectors)
		}
		block[11], block[12] = g.Media, byte(g.FATSectors)
		put16(13, g.RootStart)
		put16(15, g.DataStart)
		put16(17, g.DataClusters+2)
		block[19] = g.Dirty
		binary.LittleEndian.PutUint32(block[20:], g.VolumeID)
		binary.LittleEndian.PutUint32(block[24:], sectors)
		if g.FATBits == 16 {
			block[28] = 1
		}
		d.WriteBlock(address, block[:])
		return d.dos2Result(0)
	})
}

const (
	dos2DiskBuffer = dosResidentTop
	dos2SectorSize = 512
)

func diskBIOSReturn() msx.TrapDisposition { return msx.TrapReturn }

func (d *dosSession) diskBIOSIO(next func() msx.TrapDisposition) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	drive, count := int(c.A), int(c.B)
	sector, address := uint32(c.DE()), c.HL()
	write := c.F&z80.FlagC != 0
	files, ctx := d.DriveFiles().Physical(), d.service.ctx
	var limit int
	for limit < count {
		at := int(address) + limit*dos2SectorSize
		if at+dos2SectorSize > d.memoryLimit() {
			break
		}
		if write && !d.valid(uint16(at), dos2SectorSize) || !write && d.dos2OutputCapacity(uint16(at), dos2SectorSize) != dos2SectorSize {
			break
		}
		limit++
	}
	data := make([]byte, limit*dos2SectorSize)
	if write {
		m.Memory.ReadBlock(address, data)
	}
	var done int
	var err error
	return m.AwaitHostIO(func() {
		if count != 0 && !files.Available(drive) {
			err = diskfs.ErrNotSupported
			return
		}
		transfer := files.ReadVolumeSectors
		if write {
			transfer = files.WriteVolumeSectors
		}
		for done < limit {
			err = transfer(ctx, drive, sector+uint32(done), data[done*dos2SectorSize:(done+1)*dos2SectorSize])
			if err != nil {
				return
			}
			done++
		}
		if done != count {
			err = diskfs.ErrInvalidArgument
		}
	}, func() msx.TrapDisposition {
		c.F &^= z80.FlagC
		c.B = byte(done)
		if !write {
			m.Memory.WriteBlock(address, data[:done*dos2SectorSize])
		}
		if err != nil {
			c.F |= z80.FlagC
			switch {
			case errors.Is(err, diskfs.ErrWriteProtected), errors.Is(err, diskfs.ErrReadOnly):
				c.A = 0 // Write protected
			case errors.Is(err, diskfs.ErrNotSupported), errors.Is(err, diskfs.ErrNotExist):
				c.A = 2 // Not ready
			case errors.Is(err, io.EOF):
				c.A = 8 // Record not found
			default:
				c.A = 12 // Other error
			}
		}
		return next()
	})
}

func (d *dosSession) transferVolumeSectors(fn byte) msx.TrapDisposition {
	c := &d.service.machine.CPU
	legacy := fn == 0x2f || fn == 0x30
	write := fn == 0x30 || fn == 0x74
	drive, count, sector := c.A, c.B, uint32(c.HL())<<16|uint32(c.DE())
	if legacy {
		drive, count, sector = c.L, c.H, uint32(c.DE())
	}
	if drive == 0xff {
		drive = d.drive
	}
	finish := func(status dos2.Status) msx.TrapDisposition {
		if d.dos2 != nil {
			return d.dos2Result(status)
		}
		if status != 0 {
			return d.result(0xff)
		}
		return d.result(0)
	}
	files := d.DriveFiles()
	if !files.Available(int(drive)) {
		return finish(dos2.InvalidDrive)
	}
	physical := files.PhysicalDrive(int(drive))
	files = files.Physical()
	ctx := d.service.ctx
	dma, size := d.dma, int(count)*dos2SectorSize
	var data []byte
	var valid bool
	if write {
		data, valid = d.ReadBlock(dma, size)
	} else {
		valid = d.dos2OutputCapacity(dma, size) == size
		data = make([]byte, size)
	}
	transfer := files.ReadVolumeSectors
	if write {
		transfer = files.WriteVolumeSectors
	}
	var revision uint64
	first := true
	var retry func() msx.TrapDisposition
	retry = func() msx.TrapDisposition {
		var invalid dos2.Status
		var err error
		return d.service.machine.AwaitHostIO(func() {
			current := files.VolumeRevision(physical)
			if first && legacy {
				g, geometryErr := files.FATGeometry(ctx, physical)
				switch {
				case geometryErr != nil:
					invalid = dos2.FileStatus(geometryErr)
				case g.FATBits != 12 || g.SectorSize != dos2SectorSize:
					invalid = dos2.NotDOSDisk
				case uint64(sector)+uint64(count) > uint64(g.Sectors):
					invalid = dos2.SectorNotFound
				}
				if invalid != 0 {
					return
				}
			}
			if !valid {
				invalid = dos2.TransferAbove64K
				return
			}
			if !first && current != revision {
				invalid = dos2.WrongDisk
				return
			}
			first = false
			err = transfer(ctx, physical, sector, data)
			revision = files.VolumeRevision(physical)
		}, func() msx.TrapDisposition {
			switch {
			case invalid != 0:
				return finish(invalid)
			case err == nil:
				if !write {
					d.WriteBlock(dma, data)
				}
				return finish(0)
			case errors.Is(err, io.EOF):
				return finish(dos2.SectorNotFound)
			case errors.Is(err, diskfs.ErrReadOnly) && !errors.Is(err, diskfs.ErrWriteProtected):
				return finish(dos2.WriteProtected)
			case errors.Is(err, diskfs.ErrBusy):
				return finish(dos2.FileOpen)
			case d.dos2 == nil:
				return finish(dos2.FileStatus(err))
			}
			location := uint32(0)
			flags := byte(0)
			if count == 1 {
				location, flags = sector, 0x10
				if location <= 0xffff {
					flags |= 8
				}
			}
			return d.dos2DiskIOAt(err, byte(physical), write, flags, location, func(action byte) msx.TrapDisposition {
				switch action {
				case 2:
					return retry()
				case 3:
					return finish(0)
				default:
					return finish(dos2.FileStatus(err))
				}
			}, nil)
		})
	}
	return retry()
}
