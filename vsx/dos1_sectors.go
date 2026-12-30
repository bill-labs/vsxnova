package vsx

import (
	"encoding/binary"
	"errors"
	"io"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	sn "go.one-one.info/sn-go"
)

func (s *Service) yamahaDrives() *dosfs.Files {
	if s.dos != nil && s.dos.active {
		return s.dos.DriveFiles().Physical()
	}
	return s.files.Physical()
}

func (s *Service) yamahaGeometry(files *dosfs.Files, drive byte) (diskfs.FATGeometry, error) {
	g, err := files.FATGeometry(s.ctx, int(drive))
	if err == nil && dos1FATBytes(g) == 0 {
		err = diskfs.ErrNotSupported
	}
	return g, err
}

// Yamaha returns the number of sectors still to transfer in B.
func (s *Service) transferYamahaSectors(drive, count byte, sector, address uint16, write bool) msx.TrapDisposition {
	m := s.machine
	files := s.yamahaDrives()
	const size = 512
	limit := min(int(count), (0x10000-int(address))/size)
	data := make([]byte, limit*size)
	if write {
		s.copyYamahaBuffer(address, data, false)
	}
	var done int
	var err error
	return m.AwaitHostIO(func() {
		var geometry diskfs.FATGeometry
		geometry, err = s.yamahaGeometry(files, drive)
		for err == nil && done < limit {
			lba := uint32(sector) + uint32(done)
			if lba >= geometry.Sectors {
				break
			}
			buffer := data[done*size : (done+1)*size]
			if write {
				err = files.WriteVolumeSectors(s.ctx, int(drive), lba, buffer)
			} else {
				err = files.ReadVolumeSectors(s.ctx, int(drive), lba, buffer)
			}
			if err == nil {
				done++
			}
		}
		if err == nil && done != int(count) {
			err = io.EOF
		}
	}, func() msx.TrapDisposition {
		if !write {
			s.copyYamahaBuffer(address, data[:done*size], true)
		}
		m.CPU.B = count - byte(done)
		s.yamahaDiskStatus(err)
		return msx.TrapReturn
	})
}

// The BIOS transfer area can include the RAM beneath BIOS or Disk ROM.
func (s *Service) copyYamahaBuffer(address uint16, data []byte, toGuest bool) {
	m := s.machine
	for len(data) != 0 {
		window := address / msx.PageSize
		size := min(len(data), msx.PageSize-int(address)%msx.PageSize)
		slot := m.Memory.SelectedSlot(address)
		bank, ok := m.Memory.MapperSegmentForSlot(slot, address)
		if !ok && window < 2 {
			ram := m.DOSRAMBank(address)
			slot, bank, ok = ram.Slot, ram.Segment, true
		}
		switch {
		case !ok && toGuest:
			m.Memory.WriteBlock(address, data[:size])
		case !ok:
			m.Memory.ReadBlock(address, data[:size])
		case toGuest:
			for i, value := range data[:size] {
				m.Memory.WriteMapperSlotRAM(slot, bank, address+uint16(i), value)
			}
		default:
			for i := range size {
				data[i] = m.Memory.ReadMapperSlotRAM(slot, bank, address+uint16(i))
			}
		}
		address += uint16(size)
		data = data[size:]
	}
}

func (s *Service) yamahaDiskStatus(err error) {
	c := &s.machine.CPU
	c.F &^= z80.FlagC
	c.A = 0
	if err == nil {
		return
	}
	c.F |= z80.FlagC
	switch {
	case errors.Is(err, diskfs.ErrReadOnly), errors.Is(err, diskfs.ErrWriteProtected):
	case errors.Is(err, diskfs.ErrNotSupported), errors.Is(err, diskfs.ErrNotExist), errors.Is(err, diskfs.ErrNoMedium):
		c.A = 2
	case errors.Is(err, io.EOF):
		c.A = 8
	default:
		c.A = 12
	}
}

func (s *Service) yamahaDiskParameters(checkChange bool) msx.TrapDisposition {
	m := s.machine
	drive, address := m.CPU.A, m.CPU.HL()
	files := s.yamahaDrives()
	var geometry diskfs.FATGeometry
	var err error
	return m.AwaitHostIO(func() {
		geometry, err = s.yamahaGeometry(files, drive)
	}, func() msx.TrapDisposition {
		s.finishYamahaDiskParameters(drive, address, checkChange, geometry, err)
		return msx.TrapReturn
	})
}

func (s *Service) finishYamahaDiskParameters(drive byte, address uint16, checkChange bool, g diskfs.FATGeometry, err error) {
	c := &s.machine.CPU
	s.yamahaDiskStatus(err)
	if err != nil {
		return
	}
	if checkChange && !s.diskChanged[drive] {
		c.B = 1
		return
	}
	var dpb [18]byte
	if int(address)+1+len(dpb) > 0x10000 {
		s.yamahaDiskStatus(diskfs.ErrInvalidArgument)
		return
	}
	dpb[0] = g.Media
	put := func(offset int, value uint32) { binary.LittleEndian.PutUint16(dpb[offset:], uint16(value)) }
	put(1, g.SectorSize)
	dpb[3], dpb[4] = 15, 4
	dpb[5], dpb[6] = byte(g.ClusterSectors-1), byte(sn.TrailingZeros32(g.ClusterSectors)+1)
	put(7, g.Reserved)
	dpb[9], dpb[10] = byte(g.FATCopies), byte(g.RootEntries)
	put(11, g.DataStart)
	put(13, g.DataClusters+1)
	dpb[15] = byte(g.FATSectors)
	put(16, g.RootStart)
	s.copyYamahaBuffer(address+1, dpb[:], true)
	if checkChange {
		c.B = 0xff
		s.diskChanged[drive] = false
	}
}
