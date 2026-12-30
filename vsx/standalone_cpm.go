package vsx

import (
	"context"
	"errors"
	"path"

	"go.one-one.info/dos83"
	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/vbdos"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

// CP/M uses this area while the DOS2 mapper is inactive.
const (
	cpmDPB = dos2MapperGates
	cpmALV = cpmDPB + 16
)

type cpmProcess struct {
	disk        *vbdos.CPM22
	view        *dosfs.Files
	drive, user byte
	submitUser  *byte
}

type cpmResident struct {
	bdos, warmBoot uint16
}

type cpmKernelGuest struct{ *dosSession }

func (d *dosSession) SetCPMUser(user byte) {
	d.cpmUser = user
	d.SetDrive(d.drive)
}

func (d *dosSession) SaveCPM(drive int, name string, pages int, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	if !d.cpmMode || d.cpm != nil || pages < 0 || pages > (int(d.shellStackTop())-comStart)/256 {
		return done(localize.New("Syntax error"))
	}
	gen, err := dos83.New(d.files.Codepage())
	if err != nil {
		return done(err)
	}
	if _, err := gen.Parse(name); err != nil {
		return done(localize.New("Invalid filename"))
	}
	root, ok := d.engine.Directory(drive)
	if !ok || !d.files.Available(drive) {
		return done(localize.New("Invalid drive"))
	}
	// Copy the transient area on the machine lane before starting host I/O.
	data, ok := d.ReadBlock(comStart, pages*256)
	if !ok {
		return done(localize.New("Syntax error"))
	}
	user := d.cpmUser
	target := path.Join(root, vbdos.CPM22UserDirectory(user), name)
	ctx, files := d.service.ctx, d.files
	return d.AwaitHostIO(func() {
		if err = vbdos.EnsureCPM22UserDirectory(ctx, files, drive, root, user); err != nil {
			return
		}
		var output *dosfs.StagedWrite
		output, err = files.BeginSave(ctx, drive, target)
		if err == nil {
			err = output.WriteFile(ctx, data, diskfs.AttrUpdate{})
		}
	}, func() msx.TrapDisposition { return done(err) })
}

// CP/M 2.2 places the BDOS jump six bytes into its first page. Resident
// extensions use this offset when relocating their own CALL 5 entry.
func (d *dosSession) cpmCall5() uint16 {
	if d.cpmResident.bdos != 0 {
		return d.cpmResident.bdos
	}
	return d.bdosMemoryLimit()
}

func (d *dosSession) retainCPMResident() {
	// A transient can return with a different slot visible in page zero.
	m := d.service.machine.Memory
	base := d.ram(0)
	entry := word(base.Read(m, 6), base.Read(m, 7))
	d.cpmResident = cpmResident{}
	if base.Read(m, 5) != 0xc3 || entry < 0x0200 || entry >= d.cpmCall5() {
		return
	}
	if d.ram(int(entry)/msx.PageSize).Read(m, entry) != 0xc3 {
		return
	}
	d.cpmResident.bdos = entry
	// A resident may intercept JP 0 and return to the CCP without reaching
	// the BIOS warm boot. Keep that jump only while its code is reserved.
	warmBoot := word(base.Read(m, 1), base.Read(m, 2))
	if base.Read(m, 0) == 0xc3 && warmBoot >= entry&0xff00 && warmBoot < d.bdosMemoryLimit() {
		d.cpmResident.warmBoot = warmBoot
	}
}

func (g cpmKernelGuest) WriteBlock(address uint16, data []byte) bool {
	if address == g.residentAddress(cpmALV) && len(data) == 128 {
		g.service.machine.Memory.WriteBlock(address, data)
		return true
	}
	return g.dosSession.WriteBlock(address, data)
}

func (d *dosSession) prepareCPM(drive int) (*cpmProcess, []int, error) {
	disk, view, restored, err := d.service.openCPMDisk(d.files, d.engine, cpmKernelGuest{d}, drive)
	if err != nil {
		return nil, nil, err
	}
	disk.Logged = 1 << drive
	return &cpmProcess{disk: disk, view: view, drive: byte(drive), user: d.cpmUser}, restored, nil
}

func (d *dosSession) restoreCPMDirectories(drives []int) {
	for _, drive := range drives {
		d.engine.ResetDirectory(drive)
	}
}

func (s *Service) openCPMDisk(files *dosfs.Files, engine *vbdos.Engine, guest vbdos.Guest, active int) (*vbdos.CPM22, *dosfs.Files, []int, error) {
	directories := make([]string, files.Drives())
	for drive := range directories {
		directories[drive], _ = engine.Directory(drive)
		if s.roots == nil && files.Available(drive) && directories[drive] != "/" {
			return nil, nil, nil, diskfs.ErrNotSupported
		}
	}
	var view *dosfs.Files
	var restored []int
	if s.roots != nil {
		var err error
		view, restored, err = s.roots.FlatView(s.ctx, directories, active)
		if err != nil {
			return nil, nil, nil, err
		}
		files = view
	}
	disk, err := vbdos.NewCPM22(s.ctx, files, guest)
	if err != nil {
		err = errors.Join(err, s.closeCPMView(view))
	}
	return disk, view, restored, err
}

func (s *Service) closeCPMView(view *dosfs.Files) error {
	if view == nil {
		return nil
	}
	return view.Close(context.WithoutCancel(s.ctx))
}

func (d *dosSession) closeCPM() error {
	p := d.cpm
	if p == nil {
		return nil
	}
	d.cpm = nil
	return d.releaseCPM(p)
}

func (d *dosSession) releaseCPM(p *cpmProcess) error {
	return errors.Join(p.disk.Close(), d.service.closeCPMView(p.view))
}

func (d *dosSession) cpmPageZero() {
	m := d.service.machine
	d.ram(0).Write(m.Memory, 4, d.cpm.user<<4|d.cpm.drive)
}

func (d *dosSession) cpmBDOS(fn byte) (msx.TrapDisposition, bool) {
	m, p := d.service.machine, d.cpm
	c := &m.CPU
	switch fn {
	case 5:
		value := c.E
		switch m.Read(3) >> 6 {
		case 0, 1:
			return d.Output([]byte{value}, func() msx.TrapDisposition { return d.result(0) }), true
		case 2:
			c.C = value
			return d.dosBIOSCall(dosBIOSList), true
		}
	case 7:
		return d.result(uint16(m.Read(3))), true
	case 8:
		m.Write(3, c.E)
	case 0x0d:
		p.disk.Reset(p.disk.Online)
		d.dma = 0x80
		p.drive = byte(sn.TrailingZeros16(p.disk.Online))
		d.cpmPageZero()
		return d.result(uint16(p.disk.Select(p.drive, p.user))), true
	case 0x0e:
		if p.disk.Online&(1<<c.E) == 0 {
			return d.result(0xff), true
		}
		p.drive = c.E
		d.cpmPageZero()
		return d.result(uint16(p.disk.Select(p.drive, p.user))), true
	case 0x18:
		return d.result(p.disk.Logged), true
	case 0x19:
		return d.result(uint16(p.drive)), true
	case 0x1b:
		address := d.residentAddress(cpmALV)
		if p.disk.Allocation(p.drive, address) {
			return d.result(address), true
		}
	case 0x1c:
		p.disk.ReadOnly |= 1 << p.drive
	case 0x1d:
		return d.result(p.disk.ReadOnly), true
	case 0x1f:
		dpb := vbdos.CPM22DPB()
		address := d.residentAddress(cpmDPB)
		m.Memory.WriteBlock(address, dpb[:])
		return d.result(address), true
	case 0x20:
		if c.E == 0xff {
			return d.result(uint16(p.user)), true
		}
		p.user = c.E & 31
		d.cpmPageZero()
	case 0x25:
		p.disk.Reset(c.DE() & p.disk.Online)
	case 0x0f, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x1e, 0x21, 0x22, 0x23, 0x24, 0x28:
		if fn != 0x12 && !d.valid(c.DE(), 36) {
			return d.result(0xff), true
		}
		switch fn {
		case 0x11, 0x12, 0x14, 0x15, 0x21, 0x22, 0x28:
			if !d.valid(d.dma, 128) {
				return d.result(0xff), true
			}
		}
		status := p.disk.Call(fn, p.user, c.DE())
		// Only a queue created by this transient can start a submission.
		// MAKE returns the resolved drive in the first byte of the FCB.
		if fn == 0x16 && status == 0 {
			var name [12]byte
			m.Memory.ReadBlock(c.DE(), name[:])
			if string(name[:]) == "\x01$$$     SUB" {
				user := p.user
				p.submitUser = &user
			}
		}
		return d.result(uint16(status)), true
	default:
		if fn <= 0x0c || fn == 0x1a {
			return msx.TrapUnhandled, false
		}
	}
	return d.result(0), true
}
