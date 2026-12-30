package vsx

import (
	"bytes"
	"errors"
	"io/fs"
	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/vbdos"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
)

const (
	nativeFilesHook  = 0xfe7b // H.FILE
	nativeDeviceHook = 0xfeb2 // H.PARD
	basicFileName    = 0xf866 // FILNAM, the padded 8.3 name from NAMSCN
	basicBDOS        = 0xf37d // Disk BASIC gateway, also called by the sub-ROM
)

var emptyBASICHook = [5]byte{0xc9, 0xc9, 0xc9, 0xc9, 0xc9}

const standaloneBasicHook = 0x4041

type basicDiskHooks struct {
	bank          msx.RAMBank
	hooks         []basicDiskHook
	gateways      map[uint16]basicCallGateway
	releaseBDOS   func()
	binaryEntries []uint16
}

type basicDiskHook struct {
	address uint16
	release func()
}

// The synthetic cartridge's INIT installs the BASIC hooks after the BIOS has
// initialized their RAM. A nonempty hook belongs to the guest or another ROM.
func (s *Service) installNativeDisk() {
	m := s.machine
	bank, ram := m.Memory.MappedRAM(nativeFilesHook)
	if !ram || len(s.nativeDisk.hooks) != 0 {
		return
	}
	s.nativeDisk.bank = bank
	for _, hook := range []struct {
		address uint16
		handler func(*Service) msx.TrapDisposition
	}{
		{nativeFilesHook, (*Service).nativeFiles},
		{nativeDeviceHook, (*Service).nativeDiskParseDevice},
		{0xfdf9, (*Service).nativeDiskRename},      // H.NAME
		{0xfdfe, (*Service).nativeDiskDelete},      // H.KILL
		{0xfe08, (*Service).nativeDiskCopy},        // H.COPY
		{0xfe12, (*Service).nativeDiskFree},        // H.DSKF
		{0xfe21, (*Service).nativeDiskLeftSet},     // H.LSET
		{0xfe26, (*Service).nativeDiskRightSet},    // H.RSET
		{0xfe2b, (*Service).nativeDiskField},       // H.FIEL
		{0xfe4e, (*Service).nativeDiskGetPointer},  // H.GETP
		{0xfe58, (*Service).nativeDiskOpenLength},  // H.NOFO
		{0xfe5d, (*Service).nativeDiskOpen},        // H.NULO
		{0xfe62, (*Service).nativeDiskClose},       // H.NTFL
		{0xfe71, (*Service).nativeDiskSaveProgram}, // H.BINS
		{0xfe76, (*Service).nativeDiskLoadProgram}, // H.BINL
		{0xfe80, (*Service).nativeDiskRecord},      // H.DGET
		{0xfe85, (*Service).nativeDiskWrite},       // H.FILO
		{0xfe8a, (*Service).nativeDiskRead},        // H.INDS
		{0xfe99, (*Service).nativeDiskLocation},    // H.LOC
		{0xfe9e, (*Service).nativeDiskLength},      // H.LOF
		{0xfea3, (*Service).nativeDiskEOF},         // H.EOF
		{0xfead, (*Service).nativeDiskBackup},      // H.BAKU
	} {
		s.bindBasicDiskHook(hook.address, func() msx.TrapDisposition { return hook.handler(s) })
	}
	s.installNativeDiskConversions()
	if s.installStandaloneBDOS(bank) {
		s.bindBasicDiskHook(0xffa7, s.nativeDiskNoMedia) // H.PHYD, checked by the sub-ROM
	}
	s.bindNativeBinaryTransfers()
}

func (s *Service) nativeDiskNoMedia() msx.TrapDisposition {
	c := &s.machine.CPU
	c.A, c.B = 2, 0
	c.F |= z80.FlagC
	return msx.TrapReturn
}

func (s *Service) bindBasicDiskHook(address uint16, handler func() msx.TrapDisposition) {
	m := s.machine
	var before [5]byte
	m.Memory.ReadBlock(address, before[:])
	if before != emptyBASICHook {
		return
	}
	entry := basicSlotCall(standaloneBasicHook)
	release := s.bindBasicCallGateway(address, entry, func() msx.TrapDisposition {
		if s.dos.basic != nil {
			return msx.TrapReturn
		}
		return handler()
	})
	if release == nil {
		return
	}
	m.Memory.WriteBlock(address, entry[:])
	s.nativeDisk.hooks = append(s.nativeDisk.hooks, basicDiskHook{address, func() {
		var current [len(before)]byte
		bank := s.nativeDisk.bank
		for i := range current {
			current[i] = bank.Read(m.Memory, address+uint16(i))
		}
		if current == entry {
			for i, value := range before {
				bank.Write(m.Memory, address+uint16(i), value)
			}
		}
		release()
	}})
}

func (s *Service) removeNativeDisk() {
	if s.nativeDisk.releaseBDOS != nil {
		s.nativeDisk.releaseBDOS()
	}
	for _, hook := range s.nativeDisk.hooks {
		hook.release()
	}
	for _, entry := range s.nativeDisk.binaryEntries {
		offset := entry & (msx.PageSize - 1)
		if code, _ := s.machine.Memory.ROMTrap(msx.ROMBASIC, offset); code == nativeBasicDiskFetch {
			s.machine.Memory.ClearROMTrap(msx.ROMBASIC, offset)
		}
	}
	s.machine.Traps.RegisterFetch(nativeBasicDiskFetch, nil)
	s.nativeDisk = basicDiskHooks{}
}

func (s *Service) basicDrive() byte {
	if s.standaloneROM {
		return s.dos.drive
	}
	return s.machine.Read(diskDefault)
}

func (s *Service) nativeFiles() msx.TrapDisposition {
	r := s.beginBASICStatement()
	if r == nil {
		return msx.TrapContinue
	}
	start := r.skipSpaces(s.machine.CPU.HL())
	if start == r.end {
		r.listFiles("")
	} else {
		r.evaluateText(start, func(pattern string, end uint16) {
			if r.skipSpaces(end) != r.end {
				r.fail(2)
				return
			}
			r.listFiles(pattern)
		})
	}
	return msx.TrapContinue
}

func (s *Service) beginBASICStatement() *statement {
	if s.statement != nil {
		s.nativeDiskError(7)
		return nil
	}
	m := s.machine
	start := m.CPU.HL()
	// Skip the hook's return into the unsupported statement stub.
	m.CPU.SP += 2
	r := &statement{service: s, cpu: m.CPU, slots: m.Memory.Mapping(), ppi: *m.PPI, end: statementEnd(m, start)}
	s.statement = r
	if !r.borrowReturn() {
		r.fail(7)
		return nil
	}
	return r
}

func (r *statement) listFiles(pattern string) {
	s := r.service
	if pattern == "" || len(pattern) == 2 && pattern[1] == ':' {
		pattern += "*.*"
	}
	fcb := InitialFCB(s.codec, pattern)
	if bytes.Equal(fcb[1:], []byte("           ")) {
		r.fail(5)
		return
	}
	drive := s.basicDrive()
	if fcb[0] != 0 {
		drive = fcb[0] - 1
	}
	if !s.files.Available(int(drive)) {
		r.fail(61)
		return
	}
	search, err := s.engine.SearchFCB(fcb, drive)
	if err != nil {
		r.fail(57)
		return
	}
	r.printFile(search, false)
}

// As in the previous VSX, the search uses an operation-local FCB. BIOS CHPUT
// still owns the screen and cursor. Only one filename is formatted at a time.
func (r *statement) printFile(search *vbdos.FCBSearch, found bool) {
	name, ok := search.Next()
	if !ok {
		if found {
			r.finish()
		} else {
			r.fail(53)
		}
		return
	}
	base := bytes.TrimRight(name[:8], " ")
	extension := bytes.TrimRight(name[8:], " ")
	data := append([]byte(nil), base...)
	if len(extension) != 0 {
		data = append(data, '.')
		data = append(data, extension...)
	}
	r.printBASIC(append(data, '\r', '\n'), func() { r.printFile(search, true) })
}

func (r *statement) printBASIC(data []byte, next func()) {
	if len(data) == 0 {
		next()
		return
	}
	r.service.machine.CPU.A = data[0]
	r.enter(0x00a2, r.end, func() { r.printBASIC(data[1:], next) })
}

func (s *Service) nativeDiskParseDevice() msx.TrapDisposition {
	m, c := s.machine, &s.machine.CPU
	pointer := c.HL()
	drive := byte(0)
	for index := range int(c.E) {
		if m.Read(pointer+uint16(index)) != ':' {
			continue
		}
		if index != 1 {
			return msx.TrapReturn // native and cartridge devices such as CAS: or COM:
		}
		drive = (m.Read(pointer) &^ 0x20) - 'A' + 1
		if drive == 0 || !s.files.Available(int(drive)-1) {
			return s.nativeDiskError(61)
		}
		pointer += 2
		c.E -= 2
		break
	}
	c.A, c.H, c.L = drive, byte(pointer>>8), byte(pointer)
	return s.nativeDiskReturn(1)
}

func (s *Service) nativeDiskStack(words uint16) uint16 {
	m := s.machine
	address := m.CPU.SP + 2*words
	return word(m.Read(address), m.Read(address+1))
}

func (s *Service) nativeDiskReturn(words uint16) msx.TrapDisposition {
	cpu := &s.machine.CPU
	cpu.PC = s.nativeDiskStack(words)
	cpu.SP += 2 * (words + 1)
	return msx.TrapContinue
}

func (s *Service) nativeDiskError(code byte) msx.TrapDisposition {
	m := s.machine
	m.Write(0xf87c, 0) // RUNFLG
	m.Write(0xfcae, 0) // BASIC file-loading state
	m.SelectSlot(0, 0)
	m.SelectSlot(0, 0x4000)
	m.CPU.E, m.CPU.PC = code, basicError
	return msx.TrapContinue
}

func (s *Service) nativeDiskPath(drive int) (string, error) {
	var raw [11]byte
	s.machine.Memory.ReadBlock(basicFileName, raw[:])
	return s.diskNamePath(drive, raw[:])
}

func (s *Service) diskNamePath(drive int, raw []byte) (string, error) {
	base, err := s.codec.DecodeBIOS(raw[:8])
	if err != nil {
		return "", err
	}
	extension, err := s.codec.DecodeBIOS(raw[8:])
	if err != nil {
		return "", err
	}
	base, extension = strings.TrimRight(base, " "), strings.TrimRight(extension, " ")
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base+extension, "/\\:*?\x00") {
		return "", diskfs.ErrInvalidPath
	}
	if extension != "" {
		base += "." + extension
	}
	directory, ok := s.engine.Directory(drive)
	if !ok {
		return "", diskfs.ErrNotExist
	}
	return path.Join(directory, base), nil
}

func basicDiskError(err error) byte {
	switch {
	case errors.Is(err, diskfs.ErrNoSpace):
		return 66 // Disk full
	case errors.Is(err, diskfs.ErrNoMedium):
		return 61
	case errors.Is(err, fs.ErrNotExist):
		return 53
	case errors.Is(err, fs.ErrExist), errors.Is(err, dosfs.ErrCopyToSelf):
		return 58
	case errors.Is(err, dosfs.ErrFileOpen):
		return 54
	case errors.Is(err, diskfs.ErrReadOnly), errors.Is(err, fs.ErrPermission):
		return 70
	default:
		return 57
	}
}
