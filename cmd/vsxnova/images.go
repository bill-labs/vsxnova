package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/fatfs"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/xsa"
	sn "go.one-one.info/sn-go"
)

const (
	sectorSize  = 512
	floppyBase  = msx.SunriseDevices
	floppyCount = 2
	imageSlots  = floppyBase + floppyCount
)

type imageSpec struct {
	path                 string
	writable, configured bool
}

type imageMedium struct {
	file              *os.File
	reader            io.ReaderAt
	info              os.FileInfo
	sectors           uint32
	readOnly, changed bool
}

type diskFormatRange struct {
	fatfs.FormatTarget
	offset, size int64
}

func (r diskFormatRange) WriteAt(data []byte, offset int64) (int, error) {
	if offset < 0 || offset > r.size || int64(len(data)) > r.size-offset {
		return 0, io.ErrShortWrite
	}
	return r.FormatTarget.WriteAt(data, r.offset+offset)
}

type imageDisks struct {
	shared [imageSlots]*mappedImage
	bays   [imageSlots]imageMedium
}

func openImageDisks(ctx context.Context, images [imageSlots]imageSpec, sunrise bool) (_ *imageDisks, err error) {
	disks := &imageDisks{}
	defer func() {
		if err != nil {
			err = errors.Join(err, disks.close())
		}
	}()
	for i, image := range images {
		if image.path == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := os.Stat(image.path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, localize.Errorf("%s: expected a regular disk image file", image.path)
		}
		flags := os.O_RDONLY
		if image.writable {
			flags = os.O_RDWR
		}
		file, err := os.OpenFile(image.path, flags, 0)
		if err != nil {
			return nil, err
		}
		bay := &disks.bays[i]
		bay.file, bay.readOnly = file, !image.writable
		info, err = file.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, localize.Errorf("%s: expected a regular disk image file", image.path)
		}
		for _, other := range disks.bays[:i] {
			if other.info != nil && os.SameFile(info, other.info) && (image.writable || !other.readOnly) {
				return nil, localize.Errorf("%s: a writable image can only be attached once", image.path)
			}
		}
		if err := lockImage(file, image.writable); err != nil {
			return nil, localize.Errorf("%s: lock disk image: %w", image.path, err)
		}
		maxSectors := int64(sn.MaxUint32)
		if i >= floppyBase {
			maxSectors = sn.MaxUint16
		} else if sunrise {
			maxSectors = msx.SunriseMaxSectors
		}
		size := info.Size()
		bay.reader = file
		var signature [4]byte
		if i >= floppyBase && size >= 4 {
			if _, err := file.ReadAt(signature[:], 0); err != nil {
				return nil, err
			}
			if string(signature[:]) == "PCK\x08" {
				if image.writable {
					return nil, localize.Errorf("%s: XSA floppies require readonly=on", image.path)
				}
				decoded, err := xsa.Decode(ctx, file, size)
				if err != nil {
					return nil, localize.Errorf("%s: %w", image.path, err)
				}
				bay.reader, size = bytes.NewReader(decoded), int64(len(decoded))
			}
		}
		if size < sectorSize || size%sectorSize != 0 || size/sectorSize > maxSectors {
			return nil, localize.Errorf("%s: expected a supported-size raw image of whole 512-byte sectors", image.path)
		}
		bay.info, bay.sectors, bay.changed = info, uint32(size/sectorSize), true
	}
	return disks, nil
}

func (d *imageDisks) close() error {
	var err error
	for i := range d.bays {
		bay := &d.bays[i]
		if bay.file == nil {
			continue
		}
		if !bay.readOnly {
			err = errors.Join(err, bay.file.Sync())
		}
		err = errors.Join(err, bay.file.Close())
		bay.file = nil
	}
	return err
}

func (d *imageDisks) attach(m *msx.Machine, sunrise bool) error {
	m.Traps.SetDiskHandler(d.handle)
	m.SetBlockBackend(d)
	for i := range d.bays {
		d.bays[i].changed = d.bays[i].file != nil
	}
	if sunrise {
		for unit := range msx.SunriseDevices {
			if err := m.RefreshSunriseMedium(byte(unit)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *imageDisks) sharedImage(unit byte) *mappedImage {
	if int(unit) >= len(d.shared) {
		return nil
	}
	return d.shared[unit]
}

func (d *imageDisks) BlockInfo(unit byte) (uint32, bool, msx.BlockStatus) {
	if image := d.sharedImage(unit); image != nil {
		sectors := image.image.Sectors()
		if sectors == 0 {
			return 0, false, msx.BlockAbsent
		}
		return sectors, image.image.ReadOnly(), msx.BlockOK
	}
	if int(unit) >= len(d.bays) || d.bays[unit].file == nil {
		return 0, false, msx.BlockAbsent
	}
	bay := &d.bays[unit]
	return bay.sectors, bay.readOnly, msx.BlockOK
}

func (d *imageDisks) BlockSector(unit byte, sector uint32, data *[sectorSize]byte, write bool) msx.BlockStatus {
	if image := d.sharedImage(unit); image != nil {
		var err error
		if write {
			err = image.image.WriteMountedSector(context.Background(), sector, data)
		} else {
			err = image.image.Sector(sector, data, false)
		}
		switch {
		case err == nil:
			return msx.BlockOK
		case errors.Is(err, diskfs.ErrNoMedium):
			return msx.BlockAbsent
		case errors.Is(err, io.EOF):
			return msx.BlockBounds
		case errors.Is(err, diskfs.ErrReadOnly), errors.Is(err, diskfs.ErrWriteProtected):
			return msx.BlockProtected
		default:
			return msx.BlockIOError
		}
	}
	if int(unit) >= len(d.bays) || d.bays[unit].file == nil {
		return msx.BlockAbsent
	}
	return d.bays[unit].sector(sector, data, write)
}

func (d *imageDisks) BlockSync(unit byte) error {
	if image := d.sharedImage(unit); image != nil {
		return image.image.Sync()
	}
	if int(unit) >= len(d.bays) || d.bays[unit].file == nil {
		return localize.New("msx: image device is offline")
	}
	return d.bays[unit].file.Sync()
}

func (b *imageMedium) sector(sector uint32, data *[sectorSize]byte, write bool) msx.BlockStatus {
	if write && b.readOnly {
		return msx.BlockProtected
	}
	if sector >= b.sectors {
		return msx.BlockBounds
	}
	offset := int64(sector) * sectorSize
	if write {
		if n, err := b.file.WriteAt(data[:], offset); n != len(data) || err != nil {
			return msx.BlockIOError
		}
	} else if n, err := b.reader.ReadAt(data[:], offset); n != len(data) || err != nil && !errors.Is(err, io.EOF) {
		return msx.BlockIOError
	}
	return msx.BlockOK
}

func copyImageBuffer(m *msx.Machine, address uint16, data []byte, dos1, toGuest bool) {
	// DSKIO can cross a page boundary. Resolve each lower window separately
	// without changing the slots that the firmware is executing in.
	for dos1 && address < 0x8000 && len(data) != 0 {
		size := min(len(data), msx.PageSize-int(address)%msx.PageSize)
		bank := m.DOSRAMBank(address)
		for i := range size {
			at := address + uint16(i)
			if toGuest {
				bank.Write(m.Memory, at, data[i])
			} else {
				data[i] = bank.Read(m.Memory, at)
			}
		}
		address += uint16(size)
		data = data[size:]
	}
	if toGuest {
		m.Memory.WriteBlock(address, data)
	} else {
		m.Memory.ReadBlock(address, data)
	}
}

func (d *imageDisks) transfer(m *msx.Machine, index int, first uint32, count byte, address uint16, write, dos1 bool, finish func(byte, byte) msx.TrapDisposition) msx.TrapDisposition {
	if index < 0 || index >= len(d.bays) {
		return finish(0xb5, 0)
	}
	bay := d.bays[index]
	if bay.file == nil {
		return finish(0xfc, 0)
	}
	if write && bay.readOnly {
		return finish(0xf8, 0)
	}
	limit := min(int(count), (0x10000-int(address))/sectorSize)
	data := make([]byte, limit*sectorSize)
	if write {
		copyImageBuffer(m, address, data, dos1, false)
	}
	var done int
	var code byte
	return m.AwaitHostIO(func() {
		for done < limit {
			sector := uint64(first) + uint64(done)
			if sector >= uint64(bay.sectors) {
				break
			}
			buffer := (*[sectorSize]byte)(data[done*sectorSize:])
			if bay.sector(uint32(sector), buffer, write) != msx.BlockOK {
				code = 0xfd
				if write {
					code = 0xfe
				}
				return
			}
			done++
		}
		if done != int(count) {
			code = 0xf9
		}
	}, func() msx.TrapDisposition {
		if !write {
			copyImageBuffer(m, address, data[:done*sectorSize], dos1, true)
		}
		return finish(code, byte(done))
	})
}

func diskCarry(m *msx.Machine, errorCode byte) {
	m.CPU.F &^= z80.FlagC
	if errorCode != 0 {
		m.CPU.F |= z80.FlagC
	}
}

func (d *imageDisks) handle(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	switch call.Function {
	case msx.BlockInit, msx.BlockMotorOff:
	case msx.BlockDrives:
		m.CPU.L = floppyCount
	case msx.BlockReadWrite:
		if m.CPU.A >= floppyCount {
			m.CPU.A = 2
			diskCarry(m, 2)
			break
		}
		count := m.CPU.B
		return d.transfer(m, floppyBase+int(m.CPU.A), uint32(m.CPU.DE()), count, m.CPU.HL(), m.CPU.F&z80.FlagC != 0, true,
			func(code, done byte) msx.TrapDisposition {
				m.CPU.A, m.CPU.B = 0, count-done // DOS1 reports sectors remaining.
				diskCarry(m, code)
				if code != 0 {
					m.CPU.A = dos1DiskError(code)
				}
				return msx.TrapReturn
			})
	case msx.BlockChange:
		if m.CPU.A >= floppyCount || d.bays[floppyBase+int(m.CPU.A)].file == nil {
			m.CPU.A = 2
			diskCarry(m, 2)
			break
		}
		bay := &d.bays[floppyBase+int(m.CPU.A)]
		m.CPU.B = 1
		if bay.changed {
			m.CPU.B = 255
			bay.changed = false
		}
		diskCarry(m, 0)
	case msx.BlockFormat:
		m.CPU.A = 12 // Unsupported physical formatting; ordinary sector writes work.
		diskCarry(m, 12)
	case msx.BlockNextorQuery:
		d.driverQuery(m)
	case msx.BlockNextorDevice:
		d.deviceQuery(m, int(m.CPU.C)-1)
	case msx.BlockNextorReadWrite:
		return d.nextorTransfer(m, int(m.CPU.A)-1)
	case msx.BlockSunriseQuery:
		m.CPU.A, m.CPU.B = 0, imageSlots
	case msx.BlockSunriseDevice:
		if m.CPU.C >= 1 && m.CPU.C <= msx.SunriseDevices {
			if d.bays[m.CPU.C-1].file != nil {
				m.CPU.PC = msx.SunriseDeviceQuery
				return msx.TrapContinue
			}
			m.CPU.A = 2 // no ATA device in this position
			break
		}
		d.deviceQuery(m, int(m.CPU.C)-1)
	case msx.BlockSunriseReadWrite:
		if m.CPU.A >= 1 && m.CPU.A <= msx.SunriseDevices {
			m.CPU.PC = msx.SunriseReadWrite
			return msx.TrapContinue
		}
		return d.nextorTransfer(m, int(m.CPU.A)-1)
	default:
		return msx.TrapUnhandled
	}
	return msx.TrapReturn
}

func (d *imageDisks) nextorTransfer(m *msx.Machine, device int) msx.TrapDisposition {
	address := m.CPU.DE()
	first := uint32(m.Read(address)) | uint32(m.Read(address+1))<<8 |
		uint32(m.Read(address+2))<<16 | uint32(m.Read(address+3))<<24
	return d.transfer(m, device, first, m.CPU.B, m.CPU.HL(), m.CPU.F&z80.FlagC != 0, false, func(code, done byte) msx.TrapDisposition {
		m.CPU.A, m.CPU.B = code, done
		return msx.TrapReturn
	})
}

func dos1DiskError(code byte) byte {
	switch code {
	case 0xf8:
		return 0
	case 0xfc, 0xb5:
		return 2
	case 0xf9:
		return 8
	case 0xfe:
		return 10
	default:
		return 12
	}
}

// Nextor 3 query ABI, from the author's Driver Development Guide, sections 4–6.
func queryString(m *msx.Machine, value string) {
	capacity := int(m.CPU.D)
	data := append([]byte(value), 0)
	m.CPU.A = 0
	if len(data) > capacity {
		m.CPU.A = 1
		if capacity > 0 {
			data = append(data[:capacity-1], 0)
		} else {
			data = nil
		}
	}
	m.Memory.WriteBlock(m.CPU.HL(), data)
}

func (d *imageDisks) driverQuery(m *msx.Machine) {
	query := m.CPU.A
	m.CPU.A = 0
	switch query {
	case 1:
		m.CPU.B, m.CPU.C, m.CPU.D = 1, 0, 0
	case 2:
		if m.CPU.B != 1 {
			m.CPU.A = 255
		} else {
			queryString(m, "VSXNova Virtual Controller")
		}
	case 3:
		m.CPU.B, m.CPU.H, m.CPU.L = 0, 0, 0
	case 4:
	case 5:
		m.CPU.B = byte(len(d.bays))
	default:
		m.CPU.A = 255
	}
}

func (d *imageDisks) deviceQuery(m *msx.Machine, device int) {
	query := m.CPU.A
	if device < 0 || device >= len(d.bays) {
		m.CPU.A = 2
		return
	}
	bay := &d.bays[device]
	if device < floppyBase && bay.file == nil {
		m.CPU.A = 2 // the IDE position has no device, unlike an empty floppy drive
		return
	}
	m.CPU.A = 0
	switch query {
	case 1:
		if m.CPU.B == 2 && bay.file == nil {
			m.CPU.A = 255 // no medium name for an empty drive
			return
		}
		names := map[byte]string{1: "VSXNova", 2: "VSXNova Virtual Drive", 4: "VSXNova Virtual Drive"}
		name, ok := names[m.CPU.B]
		if !ok {
			m.CPU.A = 255
			return
		}
		queryString(m, name)
	case 2:
		if m.CPU.HL() == 0 {
			return
		}
		var data [12]byte
		binary.LittleEndian.PutUint16(data[1:], 512)
		binary.LittleEndian.PutUint32(data[3:], bay.sectors)
		data[7] = 1 // removable
		if device >= floppyBase {
			data[7] |= 4 // floppy; Nextor maps sector zero without partition discovery
		}
		if bay.readOnly {
			data[7] |= 2
		}
		m.Memory.WriteBlock(m.CPU.HL(), data[:])
	case 3, 4:
		m.CPU.B = 0
		if bay.file != nil {
			m.CPU.B = 1
			if query == 3 && bay.changed {
				m.CPU.B = 2
				bay.changed = false
			}
		}
	default:
		m.CPU.A = 255
	}
}

func prepareImageReplacement(ctx context.Context, index int, image imageSpec, sunrise bool) (*imageMedium, error) {
	var specs [imageSlots]imageSpec
	specs[index] = image
	next, err := openImageDisks(ctx, specs, sunrise)
	if err != nil {
		return nil, err
	}
	return &next.bays[index], nil
}

func (m *imageMedium) discard() error {
	if m == nil || m.file == nil {
		return nil
	}
	err := m.file.Close()
	*m = imageMedium{}
	return err
}

func (d *imageDisks) validateImageReplacement(index int, medium *imageMedium) error {
	for i, other := range d.bays {
		if i != index && medium.info != nil && other.info != nil &&
			os.SameFile(medium.info, other.info) && (!medium.readOnly || !other.readOnly) {
			return localize.New("a writable image can only be attached once")
		}
	}
	return nil
}

// The old image has already been flushed and closed by the handoff.
func (d *imageDisks) installImage(index int, medium *imageMedium) {
	medium.changed = true
	d.bays[index], *medium = *medium, imageMedium{}
}
