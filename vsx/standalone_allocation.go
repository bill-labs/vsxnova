package vsx

import (
	"encoding/binary"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	sn "go.one-one.info/sn-go"
)

const (
	dosAllocationDPB  = dosSlotGates + 0x20
	dos2AllocationFAT = dos2DiskStack - 512
)

func dos1FATBytes(g diskfs.FATGeometry) uint16 {
	if g.FATBits != 12 || g.SectorSize != 512 || g.FATSectors > 12 ||
		g.RootEntries > 255 || g.RootStart > 65535 || g.DataStart > 65535 {
		return 0
	}
	return uint16(g.SectorSize * g.FATSectors)
}

func (d *dosSession) dos1AllocationCapacity() uint16 {
	var capacity uint16
	for drive := range d.files.Drives() {
		geometry, err := d.files.FATGeometry(d.service.ctx, drive)
		if err == nil {
			capacity = max(capacity, dos1FATBytes(geometry))
		}
	}
	return capacity
}

func (d *dosSession) dos1Allocation() msx.TrapDisposition {
	c := &d.service.machine.CPU
	drive := d.drive
	if c.E != 0 {
		drive = c.E - 1
	}
	fatAddress := d.shellStackTop() + 3
	return d.readFATAllocation(d.files, drive, func(allocation diskfs.FATAllocation, err error) msx.TrapDisposition {
		if err != nil {
			return d.result(0xff)
		}
		geometry := allocation.Geometry
		size := dos1FATBytes(geometry)
		if size == 0 || size > d.dos1FATSize || len(allocation.FAT12) != int(size) {
			return d.result(0xff)
		}
		d.writeAllocation(drive, geometry, fatAddress, allocation.FAT12)
		c.A = byte(geometry.ClusterSectors)
		c.IX, c.IY = d.residentAddress(dosAllocationDPB), fatAddress
		setBasicFilePair(&c.B, &c.C, uint16(geometry.SectorSize))
		setBasicFilePair(&c.D, &c.E, uint16(geometry.DataClusters))
		setBasicFilePair(&c.H, &c.L, uint16(allocation.FreeClusters))
		return msx.TrapReturn
	})
}

func (d *dosSession) dos2Allocation() msx.TrapDisposition {
	c := &d.service.machine.CPU
	drive := d.drive
	if c.E != 0 {
		drive = c.E - 1
	}
	fail := func(status dos2.Status) msx.TrapDisposition {
		d.dos2Result(status)
		c.A, c.F = 0xff, dos2.Status(0xff).ResultFlags()
		return msx.TrapReturn
	}
	files := d.DriveFiles()
	if !files.Available(int(drive)) {
		return fail(dos2.InvalidDrive)
	}
	policy := d.dos2AllocationPolicy(int(drive))
	return d.readFATAllocation(files, drive, func(allocation diskfs.FATAllocation, err error) msx.TrapDisposition {
		if err != nil {
			return fail(dos2.FileStatus(err))
		}
		g := allocation.Geometry
		if !dos2VolumeGeometrySupported(g) {
			return fail(dos2.InvalidDevice)
		}
		free, total := allocation.FreeClusters, g.DataClusters
		if g.FATBits == 16 && policy.restricted {
			if policy.err != nil {
				return fail(dos2.FileStatus(policy.err))
			}
			total = min(total, 65535/g.ClusterSectors)
			free = min(free, total)
			if policy.zeroFree {
				free = 0
			}
		}
		// The first FAT sector is borrowed until the next BDOS call.
		// Disk error handling can reuse the same space for its stack.
		fatAddress := d.residentAddress(dos2AllocationFAT)
		d.writeAllocation(drive, g, fatAddress, allocation.FirstSector[:])
		setBasicFilePair(&c.B, &c.C, uint16(g.SectorSize))
		setBasicFilePair(&c.D, &c.E, uint16(total))
		setBasicFilePair(&c.H, &c.L, uint16(free))
		c.IX, c.IY = d.residentAddress(dosAllocationDPB), fatAddress
		d.dos2.error = 0
		c.A = byte(g.ClusterSectors)
		c.F = dos2.Status(c.A).ResultFlags()
		return msx.TrapReturn
	})
}

func (d *dosSession) readFATAllocation(files *dosfs.Files, drive byte, finish func(diskfs.FATAllocation, error) msx.TrapDisposition) msx.TrapDisposition {
	physical := files.PhysicalDrive(int(drive))
	files, ctx := files.Physical(), d.service.ctx
	var allocation diskfs.FATAllocation
	var err error
	return d.AwaitHostIO(func() {
		allocation, err = files.FATAllocation(ctx, physical)
	}, func() msx.TrapDisposition {
		return finish(allocation, err)
	})
}

type dos2AllocationPolicy struct {
	restricted bool
	zeroFree   bool
	err        error
}

func (d *dosSession) dos2AllocationPolicy(drive int) dos2AllocationPolicy {
	if d.diskAllocationMask&(1<<drive) == 0 {
		return dos2AllocationPolicy{}
	}
	value, err := d.lookupEnvironment("ZALLOC")
	return dos2AllocationPolicy{restricted: true, zeroFree: strings.EqualFold(value, "ON"), err: err}
}

func dos2VolumeGeometrySupported(g diskfs.FATGeometry) bool {
	return (g.FATBits == 12 && g.FATSectors <= 255 || g.FATBits == 16) &&
		g.SectorSize == 512 && g.RootStart <= 65535 && g.DataStart <= 65535 && g.DataClusters < 65535
}

func (d *dosSession) writeAllocation(drive byte, g diskfs.FATGeometry, fatAddress uint16, fat []byte) {
	var dpb [21]byte
	dpb[0], dpb[1] = drive, g.Media
	binary.LittleEndian.PutUint16(dpb[2:], uint16(g.SectorSize))
	dpb[4], dpb[5] = 15, 4
	dpb[6], dpb[7] = byte(g.ClusterSectors-1), byte(sn.TrailingZeros32(g.ClusterSectors)+1)
	binary.LittleEndian.PutUint16(dpb[8:], uint16(g.Reserved))
	dpb[10], dpb[11] = byte(g.FATCopies), byte(g.RootEntries)
	binary.LittleEndian.PutUint16(dpb[12:], uint16(g.DataStart))
	binary.LittleEndian.PutUint16(dpb[14:], uint16(g.DataClusters+1))
	dpb[16] = byte(g.FATSectors) // The legacy field holds only the low byte on FAT16.
	binary.LittleEndian.PutUint16(dpb[17:], uint16(g.RootStart))
	binary.LittleEndian.PutUint16(dpb[19:], fatAddress)
	m := d.service.machine
	for i, value := range dpb {
		d.ram(3).Write(m.Memory, d.residentAddress(dosAllocationDPB)+uint16(i), value)
	}
	for i, value := range fat {
		d.ram(3).Write(m.Memory, fatAddress+uint16(i), value)
	}
}
