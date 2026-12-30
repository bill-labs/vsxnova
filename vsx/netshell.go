package vsx

import (
	"errors"

	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/vbdos"
	msx "go.one-one.info/vsxnova/core"
	sn "go.one-one.info/sn-go"
)

// RAM layout of the Yamaha CP/M 2.2 NET-SHELL dated 1987-10-29.
const (
	netshellImageStart = 0x0200
	netshellImageEnd   = 0x2990
	netshellBase       = 0xc400
	netshellUser       = 0xcf41
	netshellDrive      = 0xcf42
	netshellResult     = 0xcf45
	netshellDispatch   = 0xcc47
	netshellBDOSDMA    = 0xd9b0
	netshellProtect    = 0xd9ac
	netshellLogin      = 0xd9ae
	netshellDriveTable = 0xddaf
	netshellDriveA     = 0xe0ce
	netshellBIOSBase   = 0xda00
	netshellCold       = 0xe4f2
	netshellDMA        = 0xeab6
	netshellReload     = 0xdcb4
	netshellReloadDisk = 0xdcb7
	netshellCCP        = 0xdd19
	netshellBDOSTrap   = 0xe92c // unused padding in the validated ROM
	netshellSectorTrap = 0xe92e
	netshellReloadTrap = 0xe932
	netshellDPB        = 0xe940
	netshellALV        = 0xe950
)

var netshellFileCalls = [...]byte{
	0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18,
	0x1b, 0x1c, 0x1d, 0x1e, 0x1f, 0x21, 0x22, 0x23, 0x24, 0x25, 0x28,
}

type netshell struct {
	service *Service
	disk    *vbdos.CPM22
	view    *dosfs.Files
	image   []byte
	release []func()
}

func (s *Service) enterNetshell() bool {
	m := s.machine
	bank, ram := m.Memory.MappedRAM(netshellBase)
	drive := s.basicDrive()
	if s.cpm != nil || !ram || !s.files.Available(int(drive)) {
		return false
	}
	disk, view, _, err := s.openCPMDisk(s.files, s.engine, netshellMemory{guestMemory{m}}, -1)
	if err != nil {
		return false
	}
	n := &netshell{service: s, disk: disk, view: view, image: s.cpmImage[netshellImageStart:netshellImageEnd]}
	matches := func(m *msx.Machine, address uint16) bool {
		page, ram := m.Memory.MappedRAM(address)
		return ram && page == bank
	}
	for _, address := range [...]uint16{netshellBDOSTrap, netshellSectorTrap, netshellReloadTrap} {
		release, err := m.Traps.BindROM(address, matches, n.trap)
		if err != nil {
			_ = n.close()
			return false
		}
		n.release = append(n.release, release)
	}
	s.engine.ResetAll()
	s.cpm = n
	for page := range msx.WindowCount {
		m.SelectBIOSSlotInRAM(bank.Slot, uint16(page*msx.PageSize), bank)
	}
	m.Memory.WriteBlock(netshellBase, n.image)
	n.patchBDOS(m)
	for _, address := range [...]uint16{netshellBDOSTrap, netshellSectorTrap, netshellReloadTrap} {
		m.Memory.WriteBlock(address, []byte{0xfd, 0x76})
	}
	// Retain the Yamaha network hooks, including shutdown before warm reload.
	// Bypass firmware disk probing and substitute the selected folder drive.
	reload := uint16(netshellReloadDisk)
	if m.Network == nil {
		netshellJump(m, 0xe5eb, 0xe63d)
		netshellJump(m, 0xdd49, 0xdd4c)
		reload = netshellReload
	}
	netshellJump(m, 0xe673, 0xe678) // LD A,drive; LD (0004h),A
	m.Write(0xe679, drive)
	netshellJump(m, 0xe67d, 0xe7fd)
	netshellJump(m, reload, netshellReloadTrap)
	for drive := range 8 {
		var dph uint16
		if n.disk.Online&(1<<drive) != 0 {
			dph = netshellDriveA
		}
		writeWord(m, netshellDriveTable+2*uint16(drive), dph)
	}
	writeWord(m, netshellDriveA+10, netshellDPB)
	writeWord(m, netshellDriveA+12, 0)
	writeWord(m, netshellDriveA+14, netshellALV)
	dpb := vbdos.CPM22DPB()
	m.Memory.WriteBlock(netshellDPB, dpb[:])
	writeWord(m, netshellBIOSBase+3*13+1, netshellSectorTrap)
	writeWord(m, netshellBIOSBase+3*14+1, netshellSectorTrap)
	n.disk.Logged = 1 << drive
	m.CPU.PC, m.CPU.SP = netshellCold, 0xbf00
	m.CPU.IFF1, m.CPU.IFF2, m.CPU.PendingEI, m.CPU.Halted = false, false, false, false
	return true
}

func writeWord(m *msx.Machine, address, value uint16) {
	m.Write(address, byte(value))
	m.Write(address+1, byte(value>>8))
}

func netshellJump(m *msx.Machine, address, target uint16) {
	m.Write(address, 0xc3)
	writeWord(m, address+1, target)
}

func (n *netshell) patchBDOS(m *msx.Machine) {
	for _, fn := range netshellFileCalls {
		writeWord(m, netshellDispatch+2*uint16(fn), netshellBDOSTrap)
	}
}

func (n *netshell) close() error {
	for _, release := range n.release {
		release()
	}
	return errors.Join(n.disk.Close(), n.service.closeCPMView(n.view))
}

func (n *netshell) trap(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	switch call.Address {
	case netshellBDOSTrap:
		writeWord(m, netshellResult, n.bdos(m, m.CPU.A))
		writeWord(m, netshellLogin, n.disk.Logged)
		writeWord(m, netshellProtect, n.disk.ReadOnly)
		return msx.TrapReturn // native BDOS epilogue owns SP and the return registers
	case netshellSectorTrap:
		m.CPU.A = 1 // CP/M BIOS sector error
		return msx.TrapReturn
	case netshellReloadTrap:
		n.disk.Reset(n.disk.Online)
		m.Memory.WriteBlock(netshellBase, n.image[:netshellBIOSBase-netshellBase])
		n.patchBDOS(m)
		m.CPU.PC = netshellCCP
		return msx.TrapContinue
	}
	return msx.TrapUnhandled
}

func (n *netshell) bdos(m *msx.Machine, fn byte) uint16 {
	p := n.disk
	drive := m.Read(netshellDrive)
	switch fn {
	case 0x0d:
		p.Reset(p.Online)
		writeWord(m, netshellDMA, 0x80)
		writeWord(m, netshellBDOSDMA, 0x80)
		drive = byte(sn.TrailingZeros16(p.Online))
		m.Write(netshellDrive, drive)
		return uint16(p.Select(drive, m.Read(netshellUser)&31))
	case 0x0e:
		drive = m.CPU.C // original BDOS supplied the low argument in C
		if p.Online&(uint16(1)<<drive) == 0 {
			return 0xff
		}
		m.Write(netshellDrive, drive)
		return uint16(p.Select(drive, m.Read(netshellUser)&31))
	case 0x18:
		return p.Logged
	case 0x1b:
		if p.Allocation(drive, netshellALV) {
			return netshellALV
		}
	case 0x1c:
		p.ReadOnly |= 1 << drive
	case 0x1d:
		return p.ReadOnly
	case 0x1f:
		return netshellDPB
	case 0x25:
		p.Reset(m.CPU.DE() & p.Online)
	default:
		user := m.Read(netshellUser) & 31
		return uint16(p.Call(fn, user, m.CPU.DE()))
	}
	return 0
}

type netshellMemory struct{ guestMemory }

func (g netshellMemory) DMA() uint16 {
	return word(g.machine.Read(netshellDMA), g.machine.Read(netshellDMA+1))
}

func (g netshellMemory) DefaultDrive() byte { return g.machine.Read(netshellDrive) }
