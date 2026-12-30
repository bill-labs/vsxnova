package vsx

import (
	"context"
	"errors"
	"path"
	"strings"

	"go.one-one.info/dos83"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/vbdos"
	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx/bload"
	sn "go.one-one.info/sn-go"
)

const (
	standaloneFetch     = 0x184
	standaloneDiskIO    = 0x4010 // Disk BIOS DSKIO
	standaloneStatement = 0x4011
	standaloneInit      = 0x4012
	standaloneBDOS      = 0x4040 // private inter-slot destination for BDOSCALL
	dosTPA              = 0xe000
	comStart            = 0x0100
	dosCOMStackReserve  = 0x100
	dosBDOS             = dosTPA
	bdosEntryOffset     = 6 // CP/M and DOS2 publish a BDOS address ending in 06h
	dos2Call5Entry      = dosTPA + bdosEntryOffset
	dos2BDOS            = dosTPA + 0x10
	dosWarmBoot         = 0xe100
	dosCommand          = 0xe102
	dosBIOSReturn       = 0xe104
	dos2AbortReturn     = 0xe106
	dos2AbortResume     = 0xe108
	dos2DiskReturn      = 0xe10a
	cpmReturn           = 0xe10c
	dosSlotGates        = 0xe250
	dosBIOSStackBase    = 0xe380 // above the DOS2 mapper tables
	dosBIOSStackTop     = 0xe500 // also bounded by the native disk workspace
	dosBIOSStackReserve = 0x100
	maxDOSBIOSCalls     = 6
	dosResidentTop      = 0xf000 // below the disk and BIOS variables
	dosBIOSWorkspace    = 0xf380
	dosRAMSlot          = 0x8b
	standaloneSlot      = 0x87   // expanded slot 3-1
	dos2CurrentDrive    = 0xf23c // one-based DOS2 logical drive
	dos2KernelBDOS      = 0xf37a // alternate BDOS entry for the DOS2 kernel
	dosRAMSlotTable     = 0xf341 // RAMAD0 through RAMAD3
	diskWorkspaceStart  = 0xf349 // HIMSAV
	diskBufferPointer   = 0xf34d // BUFFER
	diskSetROM          = 0xf368 // SETROM
	diskSetRAM          = 0xf36b // SETRAM
	diskBasicEntry      = 0x4022 // BASENT
	basicLineBuffers    = 0xf41f // KBUF, BUFMIN, BUF and ENDBUF
	basicLineBuffersEnd = 0xf661
	basicFileState      = 0xf85f // MAXFIL, FILTAB, NULBUF and PTRFIL
	dosDriveTable       = 0xfb21 // DRVTBL, four count/slot pairs
	basicMemoryTop      = 0xfc4a // HIMEM
	biosHooksStart      = 0xfd9a // H.KEYI through EXTBIO
)

var dosSlotEntries = [...]uint16{0x0c, 0x14, 0x1c, 0x24, 0x30, 0x38, 0x3b, 0x46, 0x4b}
var dos2BDOSVectors = [...]uint16{dos2KernelBDOS, basicBDOS}

// StandaloneROM is an ordinary MSX cartridge header with a STATEMENT entry.
// Its INIT returns without reserving any BASIC RAM. SYSTEM lends DOS its
// transient workspace only when the user enters the command processor.
func StandaloneROM() []byte {
	rom := make([]byte, msx.PageSize)
	for i := range rom {
		rom[i] = 0xff
	}
	clear(rom[:16])
	copy(rom, []byte{'A', 'B', byte(standaloneInit & 0xff), standaloneInit >> 8, byte(standaloneStatement & 0xff), standaloneStatement >> 8})
	for _, entry := range standaloneEntries {
		rom[entry&0x3fff] = 0xc9
	}
	rom[standaloneBasicHook&0x3fff] = 0xc9
	return rom
}

var standaloneEntries = [...]uint16{standaloneInit, standaloneStatement, standaloneDiskIO, standaloneBDOS, diskBasicEntry}

// DOSRestore prepares a scope's restoration on the machine lane.
type DOSRestore func() (DOSRestoreWork, error)

// DOSRestoreWork performs the file operations and returns an optional
// machine-lane update after they complete.
type DOSRestoreWork func() (func(), error)

// DOSConsole is the command processor's interface to the transient program
// area, native console and mounted DOS drives.
type DOSConsole interface {
	dosfs.Directories
	NavigateDirectory(name string, rebind bool, done func(error) msx.TrapDisposition) msx.TrapDisposition
	SetResolvedDirectory(drive int, path string) error
	Compatibility() string
	SetCompatibility(name string, done func(error) msx.TrapDisposition) msx.TrapDisposition
	DriveFiles() *dosfs.Files
	DOS2() bool
	DiskVerify() bool
	SetDiskVerify(bool)
	DefaultDrive() byte
	SetDrive(byte)
	SaveLocation() (DOSRestore, error)
	ResetDrive(int)
	Environment() (*dos2.Environment, error)
	SetEnvironment(name, value string) error
	CommandConsole
	ReadConsoleFileLine(func(data []byte, endKey byte) msx.TrapDisposition) msx.TrapDisposition
	ReadFreshKey(func(byte) msx.TrapDisposition) msx.TrapDisposition
	ReadPendingKey(func(byte) msx.TrapDisposition) msx.TrapDisposition
	DiscardKeys()
	PollBreak(escape bool, done func(byte) msx.TrapDisposition) msx.TrapDisposition
	AwaitHostIO(work func(), complete func() msx.TrapDisposition) msx.TrapDisposition
	MasterTicks() uint64
	WaitForShellTick(uint64) msx.TrapDisposition
	ResumeShell() msx.TrapDisposition
	RunEscape(EscapeRunner, func(error) msx.TrapDisposition) msx.TrapDisposition
	RedirectCommand(DOSRedirection, func(DOSRestore, error) msx.TrapDisposition) msx.TrapDisposition
	OpenCommandOutputs(paths []string, appendOutput bool, done func(func([]byte) error, DOSRestore, error) msx.TrapDisposition) msx.TrapDisposition
	CommandOutputRedirected() bool
	ReadRedirectedInput(limit int, line bool, done func(data []byte, redirected bool, err error) msx.TrapDisposition) msx.TrapDisposition
	WriteRedirectedOutput([]byte, func(redirected bool, err error) msx.TrapDisposition) msx.TrapDisposition
	WriteRedirectedError([]byte, func(redirected bool, err error) msx.TrapDisposition) msx.TrapDisposition
	COMCapacity() int
	SetCPMUser(user byte)
	SaveCPM(drive int, name string, pages int, done func(error) msx.TrapDisposition) msx.TrapDisposition
	LaunchCOM(name string, code, tail []byte, fcbs [2][12]byte, exited func(ProgramExit) msx.TrapDisposition) msx.TrapDisposition
	LoadBinary(name string, image bload.Image, run bool, done func(ProgramExit, error) msx.TrapDisposition) msx.TrapDisposition
	ViewBinary(image bload.Image, screen, page int, palette bool, done func(error) msx.TrapDisposition) msx.TrapDisposition
	ReturnToBASIC(program string) msx.TrapDisposition
}

// ProgramExit distinguishes a keyboard interrupt from an exit code chosen
// by the transient program.
type ProgramExit struct {
	Status      byte
	Interrupted bool
	CPMSubmit   bool
}

type DOSShell interface {
	RunCommand(line []byte, finished func(byte) msx.TrapDisposition) msx.TrapDisposition
	Run() msx.TrapDisposition
	Close() error
}

const DOSCommandTailLimit = 126

func AttachStandalone(ctx context.Context, m *msx.Machine, opts Options, newShell func(DOSConsole) DOSShell) (*Service, error) {
	if m == nil || m.MasterTicks() != 0 || opts.Files == nil || opts.Codec == nil || opts.Files.Drives() > 8 || newShell == nil {
		return nil, localize.Errorf("standalone VSX requires a fresh machine and 1–8 directory drives")
	}
	for _, entry := range standaloneEntries {
		if code, present := m.Memory.ROMTrap(msx.ROMVSX, entry&(msx.PageSize-1)); !present || code != 0 {
			return nil, localize.Errorf("standalone VSX ROM entry %04X is unavailable", entry)
		}
	}
	if entry := opts.BootROMEntry; entry != 0 {
		if code, present := m.Memory.ROMTrap(msx.ROMBIOS, entry); !present || code != 0 {
			return nil, localize.Errorf("standalone DOS boot entry %04X is unavailable", entry)
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s := &Service{ctx: ctx, machine: m, files: opts.Files, codec: opts.Codec, show: opts.ShowTestCard,
		basicCommand: opts.BasicCommand, standaloneROM: true, roots: opts.Roots}
	dos, err := newDOSSession(s, opts, newShell)
	if err != nil {
		return nil, err
	}
	s.dos, s.engine = dos, dos.engine
	if opts.BootROMEntry == 0 {
		// BASIC and the transient shell borrow one filesystem. Each owns its
		// own FCB opens and directory search continuation.
		s.engine, err = vbdos.NewFCB(s.files, dos, vbdos.FCBOptions{
			Context: ctx, MSXDOS1: true, DirectoryFormat: vbdos.DirectoryMSXDOS1,
		})
		if err != nil {
			return nil, errors.Join(err, dos.engine.Close())
		}
		if err := s.registerBasicFileOpens(); err != nil {
			return nil, errors.Join(err, s.engine.Close(), dos.engine.Close())
		}
	} else {
		m.Memory.ArmROMTrap(msx.ROMBIOS, opts.BootROMEntry, standaloneFetch)
	}
	if opts.Position != nil {
		p, _ := s.restorePosition(opts.Position)
		dos.drive = byte(p.Drive)
		dos.preferred = opts.Position.preferred
		if dos.engine != s.engine {
			if err := dos.engine.SetDirectory(p.Drive, p.Directory); err != nil && s.files.Available(p.Drive) {
				return nil, errors.Join(err, s.Close())
			}
		}
	}
	m.Traps.RegisterFetch(standaloneFetch, func(_ *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
		switch call.Address {
		case opts.BootROMEntry:
			dos.resetOnBoot()
			if dos.start(nil, dos.defaultCompatibility()) {
				return msx.TrapContinue
			}
			return msx.TrapUnhandled
		case standaloneInit:
			dos.resetOnBoot()
			if opts.BootROMEntry == 0 {
				dos.closeErr = errors.Join(dos.closeErr, s.closeNativeDiskFiles())
				s.removeNativeDisk()
				s.installNativeDisk()
			}
			return msx.TrapReturn
		case standaloneDiskIO:
			if dos.active {
				return dos.diskBIOSIO(diskBIOSReturn)
			} else {
				m.CPU.A = 2 // Not ready
				m.CPU.F |= z80.FlagC
			}
			return msx.TrapReturn
		case standaloneStatement:
			if opts.BootROMEntry == 0 {
				return s.handleStatement()
			}
			m.CPU.F |= z80.FlagC
			return msx.TrapReturn
		case standaloneBDOS:
			return s.standaloneBasicBDOS(m.CPU.C)
		case diskBasicEntry:
			if dos.active && dos.dos2Mode {
				return dos.diskEnterBASIC(nil)
			}
			return msx.TrapReturn
		default:
			return msx.TrapUnhandled
		}
	})
	for _, entry := range standaloneEntries {
		m.Memory.ArmROMTrap(msx.ROMVSX, entry&0x3fff, standaloneFetch)
	}
	return s, nil
}

// newDOSSession prepares the transient shell. Disk ROM services keep their
// own FCBs while this session borrows BASIC's RAM.
func newDOSSession(s *Service, opts Options, newShell func(DOSConsole) DOSShell) (*dosSession, error) {
	files := s.files
	d := &dosSession{service: s, newShell: newShell, dma: 0x80, defaultDOS2: opts.DOS2, defaultCPM22: opts.CPM22,
		bootROMEntry: opts.BootROMEntry, attachDevices: opts.AttachFallbackDevices, requestReset: opts.RequestReset, files: files,
		defaultTimeZone: opts.DefaultTimeZone, saveVariable: opts.SaveEnvironmentVariable}
	d.consoleIO = consoleIO{machine: s.machine, bios: d.bios, codec: s.codec, cbios: opts.CBIOS,
		startSession: opts.StartConsole}
	for i := range files.Drives() {
		if files.Available(i) {
			d.drive = byte(i)
			break
		}
	}
	if err := d.initGuestEnvironment(opts.GuestEnvironment); err != nil {
		return nil, err
	}
	engine, err := vbdos.NewFCB(files, d, vbdos.FCBOptions{
		Context: s.ctx, MSXDOS1: true, DirectoryFormat: vbdos.DirectoryMSXDOS1,
	})
	if err != nil {
		return nil, err
	}
	d.engine = engine
	return d, nil
}

type dosSession struct {
	consoleIO
	service     *Service
	files       *dosfs.Files
	dos2Drives  *dosfs.Files
	dos1FATSize uint16
	engine      *vbdos.Engine
	basic       *statement
	program     *programWait
	active      bool
	banks       [4]byte
	ramSlot     byte
	saved       [4][]byte
	drives      [8]byte
	release     []func()

	bootROMEntry        uint16
	defaultDOS2         bool
	defaultCPM22        bool
	dos2Mode            bool
	cpmMode             bool
	cpmUser             byte
	cpm                 *cpmProcess
	cpmResident         cpmResident
	preferred           *compatibilityMode
	borrowedDOS2        bool
	bdosVectors         [len(dos2BDOSVectors)][3]byte
	basicLine           [basicLineBuffersEnd - basicLineBuffers]byte
	basicFiles          [7]byte
	basicHIMEM          [2]byte
	basicHooks          [extbioHook + 5 - biosHooksStart]byte
	residentTop         uint16
	diskBuffer          uint16
	dos2                *dos2Program
	dos2Shell           *dos2.Files
	dos2RAM             *dos2.KernelMemory
	residentShift       uint16
	environment         *dos2.Environment
	defaultTimeZone     string
	saveVariable        func(name, value string) error
	diskCheck           byte
	diskAllocationMask  byte
	mapper              dos2Mapper
	drive               byte
	dma                 uint16
	basicDMA            uint16
	basicCPU            byte
	newShell            func(DOSConsole) DOSShell
	shell               DOSShell
	releaseShellProgram func()
	commandFrame        *dos2CommandFrame
	comExit             func(ProgramExit) msx.TrapDisposition
	closeErr            error
	attachDevices       func() (func() error, error)
	requestReset        func()
	closeDevices        func() error
}

func (d *dosSession) start(basic *statement, mode compatibilityMode) bool {
	m := d.service.machine
	fallback := mode == compatDOS2 && !hasDOS2Mapper(m.Memory)
	if fallback {
		mode = compatDOS1
	}
	dos2 := mode == compatDOS2
	workspace, ok := m.Memory.MappedRAM(0xc000)
	if !ok || d.active {
		return false
	}
	if !d.files.Available(int(d.drive)) {
		return false
	}
	diskStart := word(workspace.Read(m.Memory, diskWorkspaceStart), workspace.Read(m.Memory, diskWorkspaceStart+1))
	if !d.reserveResidentArea(diskStart, dos2 || d.service.standaloneROM) {
		return false
	}
	gates := []uint16{dosBDOS, dosWarmBoot, dosCommand, dosBIOSReturn, cpmReturn}
	for address := uint16(dosBIOSConsoleStatus); address <= dosBIOSNoDisk; address += 2 {
		gates = append(gates, address)
	}
	if dos2 || d.service.standaloneROM || mode == compatCPM22 {
		gates = append(gates, dos2BDOS)
	}
	if dos2 || d.service.standaloneROM {
		gates = append(gates, dos2AbortReturn, dos2AbortResume, dos2DiskReturn, dos2BIOSSetROM, dos2BIOSSetRAM)
	}
	for _, address := range gates {
		if !d.bind(address) {
			d.leave()
			return false
		}
	}
	for i := range dosSlotEntries {
		if !d.bind(dosSlotGates + uint16(i*2)) {
			d.leave()
			return false
		}
	}
	if (dos2 || d.service.standaloneROM && hasDOS2Mapper(m.Memory)) && !d.bindDOS2Mapper() {
		d.leave()
		return false
	}
	if d.attachDevices != nil {
		release, err := d.attachDevices()
		if err != nil {
			d.closeErr = errors.Join(d.closeErr, err, d.leave())
			return false
		}
		d.closeDevices = release
	}
	d.dos2Mode, d.cpmMode, d.diskAllocationMask = dos2, mode == compatCPM22, 0
	d.cpmResident = cpmResident{}
	d.cpmUser = 0
	if dos2 {
		d.dos2Drives = d.files.WithDriveAssignments(8)
		if err := d.publishShellProgram(); err != nil {
			d.closeErr = errors.Join(d.closeErr, err, d.leave())
			return false
		}
	} else {
		d.dos1FATSize = d.dos1AllocationCapacity()
	}
	d.openShell()
	if basic != nil && d.engine != d.service.engine {
		if err := d.transferDirectories(d.service.engine, d.engine); err != nil {
			d.closeErr = errors.Join(d.closeErr, err, d.leave())
			return false
		}
	}
	d.active = true
	d.basic, d.basicDMA, d.dma = basic, d.dma, 0x80
	d.ramSlot, d.banks[3], d.basicCPU = workspace.Slot, workspace.Segment, m.CPUExecutionMode()
	// DOS selects distinct segments for its low pages. BASIC's physical
	// bytes are returned to the same banks, even with a 64 KiB mapper.
	next := byte(0)
	for page := 2; page >= 0; page-- {
		if next == workspace.Segment {
			next++
		}
		d.banks[page] = next
		next++
	}
	if basic != nil {
		for page := range d.banks {
			start := page * msx.PageSize
			d.saved[page] = make([]byte, min(msx.PageSize, dosBIOSWorkspace-start))
			for i := range d.saved[page] {
				d.saved[page][i] = d.ram(page).Read(m.Memory, uint16(start+i))
			}
		}
		// Publish the cartridge's drive ownership for programs inspecting the
		// DOS workspace, then return the table to BASIC with the other state.
		for i := range d.drives {
			d.drives[i] = workspace.Read(m.Memory, dosDriveTable+uint16(i))
		}
	}
	initialMapping := [4]byte{}
	for page := range initialMapping {
		initialMapping[page], _ = m.Memory.MapperSegmentForSlot(d.workspaceSlot(), uint16(page*msx.PageSize))
	}
	d.mapDOS()
	if basic != nil {
		m.Memory.ReadBlock(basicLineBuffers, d.basicLine[:])
		m.Memory.ReadBlock(basicFileState, d.basicFiles[:])
		m.Memory.ReadBlock(basicMemoryTop, d.basicHIMEM[:])
		m.Memory.ReadBlock(biosHooksStart, d.basicHooks[:])
	}
	if dos2 {
		d.initDOS2Workspace(initialMapping)
	}
	m.Memory.WriteBlock(dosRAMSlotTable, []byte{workspace.Slot, workspace.Slot, workspace.Slot, workspace.Slot})
	m.Memory.WriteBlock(dosDriveTable, []byte{byte(d.files.Drives()), standaloneSlot, 0, 0, 0, 0, 0, 0})
	for _, address := range gates {
		m.Memory.WriteBlock(d.residentAddress(address), []byte{0xfd, 0x76})
	}
	for i := range dosSlotEntries {
		m.Memory.WriteBlock(d.residentAddress(dosSlotGates+uint16(i*2)), []byte{0xfd, 0x76})
	}
	d.prefix(false)
	m.CPU.SP, m.CPU.IM, m.CPU.Halted = d.shellStackTop(), 1, false
	m.CPU.IFF1, m.CPU.IFF2, m.CPU.PendingEI = true, true, false
	enterShell := func() msx.TrapDisposition {
		return d.bios(0, 0x00d2, func() msx.TrapDisposition { // TOTEXT
			return d.bios(0, 0x00cc, func() msx.TrapDisposition { // ERAFNK
				if fallback {
					return d.Output(d.encodeMessage(d.text("DOS2 requires a memory mapper of at least 128 KiB. Starting DOS1.\r\n")), d.ResumeShell)
				}
				return d.ResumeShell()
			})
		})
	}
	if d.dos2Mode && m.PCM != nil && d.basicCPU == 0 {
		mode := byte(2)
		if m.Memory.MapperSegments() <= 4 {
			mode = 1
		}
		d.changeCPU(mode, enterShell)
	} else {
		enterShell()
	}
	return true
}

func (d *dosSession) initDOS2Workspace(initialMapping [4]byte) {
	m := d.service.machine
	d.borrowedDOS2 = d.basic != nil
	d.installBDOSVectors()
	netshellJump(m, diskSetROM, d.residentAddress(dos2BIOSSetROM))
	netshellJump(m, diskSetRAM, d.residentAddress(dos2BIOSSetRAM))
	// Without a native Disk ROM, resident installers still need an upper
	// bound for their allocations between the DOS stacks and BIOS workspace.
	d.residentTop = min(d.diskWorkspace(), dosBIOSWorkspace)
	if d.residentTop == 0 {
		d.residentTop = dosResidentTop
		if himem := word(m.Read(basicMemoryTop), m.Read(basicMemoryTop+1)); himem >= d.residentAddress(dos2DiskStack) {
			d.residentTop = min(d.residentTop, himem)
		}
		writeWord(m, diskWorkspaceStart, d.residentTop)
	}
	if d.service.standaloneROM {
		d.residentTop = min(d.residentTop, dos2DiskBuffer)
		writeWord(m, diskWorkspaceStart, d.residentTop)
		writeWord(m, diskBufferPointer, dos2DiskBuffer)
		m.Memory.WriteBlock(dos2DiskBuffer, make([]byte, dos2SectorSize))
	}
	d.diskBuffer = 0
	buffer := word(m.Read(diskBufferPointer), m.Read(diskBufferPointer+1))
	if buffer >= d.residentTop && int(buffer)+dos2SectorSize <= dosBIOSWorkspace {
		d.diskBuffer = buffer
	}
	d.installDOS2Mapper(initialMapping)
}

func (d *dosSession) transferDirectories(source, target *vbdos.Engine) error {
	if source == target {
		return nil
	}
	for drive := range d.service.files.Drives() {
		directory, ok := source.Directory(drive)
		if !ok || !d.service.files.Available(drive) {
			continue
		}
		if directory == "/" {
			target.ResetDirectory(drive)
			continue
		}
		if err := target.SetDirectory(drive, directory); err != nil {
			return localize.Errorf("drive %c: %w", 'A'+drive, err)
		}
	}
	return nil
}

func (d *dosSession) bind(address uint16) bool {
	release, err := d.service.machine.Traps.BindROM(d.residentAddress(address), d.matchesTrap, d.trap)
	if err == nil {
		d.release = append(d.release, release)
	}
	return err == nil
}

func (d *dosSession) leave() error {
	return d.closeSession(true)
}

func (d *dosSession) resetOnBoot() {
	d.service.diskVerify = 0
	if d.active {
		d.closeErr = errors.Join(d.closeErr, d.closeSession(false), d.engine.Close())
	}
}

func (d *dosSession) openShell() {
	d.shell = d.newShell(d)
	d.openHostSession()
}

func (d *dosSession) closeShell() error {
	defer d.closeHostSession()
	if d.shell == nil {
		return nil
	}
	err := d.shell.Close()
	d.shell = nil
	return err
}

func (d *dosSession) closeSession(restoreGuest bool) error {
	d.closeProgram()
	if restoreGuest {
		d.cancelCall()
	} else {
		// Firmware already owns the CPU and has initialized its workspace.
		d.releaseCall()
		d.mapper = dos2Mapper{}
	}
	err := errors.Join(d.closeDOS2(), d.closeCPM())
	for d.commandFrame != nil {
		err = errors.Join(err, d.unwindDOS2Program(restoreGuest), d.closeDOS2())
	}
	d.removeDOS2Mapper()
	d.comExit = nil
	err = errors.Join(err, d.closeShell())
	if d.dos2Shell != nil {
		err = errors.Join(err, d.endDOS2Process(dos2Process{files: d.dos2Shell}))
		d.dos2Shell = nil
	}
	d.withdrawShellProgram()
	for _, release := range d.release {
		release()
	}
	d.release = nil
	d.biosCalls.discardFrom(0)
	if d.closeDevices != nil {
		err = errors.Join(err, d.closeDevices())
		d.closeDevices = nil
	}
	m := d.service.machine
	if restoreGuest && d.active && d.dos2Mode {
		d.restoreBDOSVectors()
	}
	physical := d.DriveFiles().PhysicalDrive(int(d.drive))
	d.active = false
	d.dos2Drives = nil
	if d.files != nil && !d.files.Available(int(d.drive)) {
		for drive := range d.files.Drives() {
			if d.files.Available(drive) {
				d.drive = byte(drive)
				break
			}
		}
	}
	if !restoreGuest {
		d.saved = [4][]byte{}
		d.basic, d.dma, d.borrowedDOS2 = nil, d.basicDMA, false
		return err
	}
	if d.basic == nil {
		return err
	}
	for page := range d.banks {
		for i, b := range d.saved[page] {
			d.ram(page).Write(m.Memory, uint16(page*msx.PageSize+i), b)
		}
		d.saved[page] = nil
	}
	for i, value := range d.drives {
		d.ram(3).Write(m.Memory, dosDriveTable+uint16(i), value)
	}
	if d.borrowedDOS2 {
		// A DOS resident can modify BIOS hooks and use the BASIC parser to
		// restart DOS. Restore the suspended statement and its workspace.
		for i, value := range d.basicLine {
			d.ram(3).Write(m.Memory, basicLineBuffers+uint16(i), value)
		}
		for i, value := range d.basicFiles {
			d.ram(3).Write(m.Memory, basicFileState+uint16(i), value)
		}
		for i, value := range d.basicHooks {
			d.ram(3).Write(m.Memory, biosHooksStart+uint16(i), value)
		}
		for i, value := range d.basicHIMEM {
			d.ram(3).Write(m.Memory, basicMemoryTop+uint16(i), value)
		}
	}
	d.basic.cpu.R800 = m.CPU.R800
	m.RestoreBIOSMappingInRAM(d.basic.slots, d.basic.ppi, d.ram(3))
	d.basic.finish()
	if d.service.files.Available(physical) {
		d.drive = byte(physical)
		if !d.service.standaloneROM {
			m.Write(diskDefault, byte(physical))
		}
	}
	d.basic, d.dma, d.borrowedDOS2 = nil, d.basicDMA, false
	return err
}

func (d *dosSession) workspaceSlot() byte {
	if d.ramSlot == 0 {
		return dosRAMSlot
	}
	return d.ramSlot
}

func (d *dosSession) ram(page int) msx.RAMBank {
	return msx.RAMBank{Slot: d.workspaceSlot(), Segment: d.banks[page]}
}

func (d *dosSession) mapDOS() {
	m := d.service.machine
	for page, bank := range d.banks {
		address := uint16(page * msx.PageSize)
		m.Memory.SetMapperSegmentForSlot(d.workspaceSlot(), address, bank)
		m.SelectBIOSSlotInRAM(d.workspaceSlot(), address, d.ram(3))
		if len(d.mapper.slots) != 0 {
			d.ram(3).Write(m.Memory, d.residentAddress(dos2MapperBanks)+uint16(page), bank)
		}
	}
}

func (d *dosSession) prefix(keepConsole bool) {
	m := d.service.machine
	var prefix [0x100]byte
	m.Memory.WriteBlock(0, prefix[:])
	d.publishDOSBIOS(keepConsole)
	warmBoot := d.residentAddress(dosWarmBootEntry)
	if d.cpmResident.warmBoot != 0 {
		warmBoot = d.cpmResident.warmBoot
	}
	netshellJump(m, 0, warmBoot)
	// The operand at 0006h also advertises the end of the TPA.
	entry := d.shellStackTop()
	if d.cpmMode {
		entry = d.cpmCall5()
	}
	netshellJump(m, 5, entry)
	if d.dos2Mode || d.cpmMode {
		// Programs can use the bytes just below CALL 5 as their stack.
		if d.cpmResident.bdos == 0 {
			netshellJump(m, entry, d.residentAddress(dos2BDOS))
		}
	} else {
		// DOS2 can use this address as part of its shell stack.
		gate := d.residentAddress(dosBDOS)
		m.Memory.WriteBlock(gate, []byte{0xfd, 0x76})
		if entry != gate {
			netshellJump(m, entry, gate)
		}
	}
	d.SetDrive(d.drive)
	for i, address := range dosSlotEntries {
		netshellJump(m, address, d.residentAddress(dosSlotGates+uint16(i*2)))
	}
}

func (d *dosSession) matchesTrap(m *msx.Machine, address uint16) bool {
	if !d.active {
		return false
	}
	bank, ram := m.Memory.MappedRAM(address)
	if !ram {
		return false
	}
	if bank == d.ram(3) {
		return true
	}
	address += d.residentShift
	if address == dosBIOSReturn {
		calls := d.biosCalls
		return len(calls) != 0 && calls[len(calls)-1].bank == bank
	}
	return (address == dos2BDOS || isDOSSlotGate(address) || address >= dos2MapperPageGates && address < dos2MapperExtbio) &&
		d.isCopiedDOS2Bank(bank)
}

func isDOSSlotGate(address uint16) bool {
	return address >= dosSlotGates && address < dosSlotGates+uint16(len(dosSlotEntries)*2)
}

func (d *dosSession) trap(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	address := call.Address + d.residentShift
	if address == dosBIOSReturn {
		return d.biosCalls.resume(m, call)
	}
	bank, _ := m.Memory.MappedRAM(call.Address)
	if isDOSSlotGate(address) {
		return d.slot(dosSlotEntries[(address-dosSlotGates)/2], bank)
	}
	if bank != d.ram(3) {
		return d.copiedDOS2Trap(address)
	}
	switch address {
	case dosBDOS:
		return d.bdos(m.CPU.C)
	case dos2BDOS:
		if d.dos2 != nil {
			d.ram(0).Write(m.Memory, 0x37, 0)
		}
		return d.bdos(m.CPU.C)
	case dosWarmBoot:
		return d.warmBoot(0)
	case cpmReturn:
		if d.cpm == nil {
			return msx.TrapUnhandled
		}
		// A direct return keeps the active BDOS user. A BIOS warm boot
		// starts again in the area from which the program was launched.
		d.cpmUser = d.cpm.user
		d.retainCPMResident()
		return d.finishTransient(ProgramExit{})
	case dos2AbortReturn:
		if d.dos2 == nil {
			return msx.TrapUnhandled
		}
		return d.dos2Exit(ProgramExit{Status: m.CPU.A}, m.CPU.B)
	case dos2AbortResume:
		if d.dos2 == nil {
			return msx.TrapUnhandled
		}
		return d.dos2ResumeAbort()
	case dos2DiskReturn:
		return d.dos2FinishDiskError()
	case dos2BIOSSetROM, dos2BIOSSetRAM:
		slot := byte(standaloneSlot)
		if address == dos2BIOSSetRAM {
			slot = d.workspaceSlot()
		}
		m.SelectBIOSSlotInRAM(slot, 0x4000, d.ram(3))
		return msx.TrapReturn
	case dosCommand:
		if d.program != nil {
			result, _ := d.program.resume(m, call.Address)
			return result
		}
		return d.shell.Run()
	default:
		if address >= dosBIOSConsoleStatus && address <= dosBIOSNoDisk {
			return d.dosBIOSCall(address)
		}
		if len(d.mapper.slots) != 0 && address >= dos2MapperGates && address <= dos2RAMHelperReturn {
			return d.dos2MapperCall(address)
		}
		return msx.TrapUnhandled
	}
}

func (d *dosSession) diskWorkspace() uint16 {
	m := d.service.machine.Memory
	bank := d.ram(3)
	return word(bank.Read(m, diskWorkspaceStart), bank.Read(m, diskWorkspaceStart+1))
}

func (d *dosSession) biosStackLimit() uint16 {
	diskStart := d.diskWorkspace()
	if diskStart >= 0xc000 {
		return min(dosBIOSStackTop, diskStart)
	}
	return dosBIOSStackTop
}

// Place the resident gates, tables and stacks below the native disk
// workspace. Page-aligned relocation preserves the DOS2 CALL 5 low byte.
func (d *dosSession) reserveResidentArea(diskStart uint16, dos2 bool) bool {
	d.residentShift = 0
	end := uint16(dosBIOSStackBase + dosBIOSStackReserve)
	if dos2 {
		end = dos2DiskStack
	}
	if diskStart >= 0xc000 && diskStart < end {
		d.residentShift = (end - diskStart + 0xff) &^ 0xff
	}
	return d.residentShift <= dosTPA-0xc000
}

func (d *dosSession) residentAddress(address uint16) uint16 { return address - d.residentShift }

func (d *dosSession) biosStackBounds() (base, top uint16) {
	return d.residentAddress(dosBIOSStackBase), min(d.residentAddress(dosBIOSStackTop), d.biosStackLimit())
}

// Keep the caller's stack when it remains mapped as RAM. If the slot switch
// would hide it, use the DOS stack below the native disk workspace.
func (d *dosSession) bios(slot byte, address uint16, next func() msx.TrapDisposition) msx.TrapDisposition {
	m := d.service.machine
	if !d.active {
		return d.service.callBASIC(address, func() {
			if next() == msx.TrapReturn {
				d.service.nativeDiskReturn(0)
			}
		})
	}
	// Handle interslot transfers before replacing the caller's page-1 RAM.
	if (d.dos2Mode || d.service.standaloneROM) && slot&0x8f == standaloneSlot && address == standaloneDiskIO {
		return d.diskBIOSIO(next)
	}
	if len(d.biosCalls) >= maxDOSBIOSCalls || (address >= 0xc000 && slot&0x8f != d.workspaceSlot()) {
		return msx.TrapUnhandled
	}
	top := m.CPU.SP
	resident := d.ram(3)
	workspace := resident
	if bank, ram := m.Memory.MappedRAM(0xc000); ram && d.isCopiedDOS2Bank(bank) {
		workspace = bank
	}
	base, limit := d.biosStackBounds()
	useCallerStack := top >= 0xc000+dosBIOSStackReserve && top <= d.shellStackTop() || top >= base+2 && top <= limit
	if workspace != resident || top >= dosBIOSStackReserve && top < 0xc000+dosBIOSStackReserve {
		replacedPage := int(address) / msx.PageSize
		if m.Memory.SelectedSlot(address) == slot&0x8f {
			replacedPage = -1
		}
		useCallerStack = top >= dosBIOSStackReserve && d.stackInRAM(top-dosBIOSStackReserve, dosBIOSStackReserve, replacedPage)
	}
	// CP/M BDOS switches to its own stack. A transient may leave only
	// enough space for CALL 5 above its code or an overlay.
	if d.cpm != nil && len(d.biosCalls) == 0 {
		useCallerStack = false
	}
	if !useCallerStack {
		// A copied workspace uses its own caller stack. Only the original
		// resident page owns the reserved BIOS stack.
		if workspace != resident || limit < base+dosBIOSStackReserve {
			return msx.TrapUnhandled
		}
		for _, frame := range d.biosCalls {
			if frame.top > base {
				return msx.TrapUnhandled // the fallback stack is suspended
			}
		}
		top = limit
	}
	return d.biosCalls.enter(m, workspace, top, d.residentAddress(dosBIOSReturn), slot, address, next)
}

// stackInRAM excludes pages switched by the call and aliases of the DOS workspace.
func (d *dosSession) stackInRAM(start uint16, size, replaced int) bool {
	end := int(start) + size
	if end > 0xffff {
		return false
	}
	m := d.service.machine.Memory
	for at := int(start); at < end; at++ {
		bank, ram := m.MappedRAM(uint16(at))
		page, offset := at/msx.PageSize, at%msx.PageSize
		if !ram || page == replaced || page != 3 && bank == d.ram(3) && offset >= int(d.shellStackTop())%msx.PageSize {
			return false
		}
	}
	return true
}

func (d *dosSession) slot(address uint16, workspace msx.RAMBank) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	ret := func() msx.TrapDisposition { return msx.TrapReturn }
	switch address {
	case 0x38: // BIOS IRQ, including the native keyboard scanner
		return d.bios(0, address, ret)
	case 0x1c: // CALSLT
		return d.bios(byte(c.IY>>8), c.IX, ret)
	case 0x30: // CALLF carries slot and target inline after RST 30h
		at := word(m.Read(c.SP), m.Read(c.SP+1))
		slot, target := m.Read(at), word(m.Read(at+1), m.Read(at+2))
		writeWord(m, c.SP, at+3)
		return d.bios(slot, target, ret)
	case 0x0c, 0x14, 0x24: // RDSLT, WRSLT, ENASLT
		mapping, ppi := m.Memory.Mapping(), *m.PPI
		if address == 0x24 && c.HL() >= 0xc000 {
			return msx.TrapUnhandled
		}
		c.IFF1, c.IFF2, c.PendingEI = false, false, false
		m.SelectBIOSSlotInRAM(c.A, c.HL(), workspace)
		if address == 0x24 {
			return msx.TrapReturn
		}
		if address == 0x0c {
			c.A = m.Read(c.HL())
		} else {
			m.Write(c.HL(), c.E)
		}
		m.RestoreBIOSSlotSelectionInRAM(mapping, ppi, workspace)
		return msx.TrapReturn
	default: // public DOS1 secondary-slot helper entry points
		m.Out(0xa8, c.A)
		value := c.L
		if address == 0x3b {
			c.L = ^m.Read(0xffff)
			value = c.L&c.H | c.D
			flags := value & (z80.FlagS | z80.Flag5 | z80.Flag3)
			if value == 0 {
				flags |= z80.FlagZ
			}
			if sn.OnesCount8(value)&1 == 0 {
				flags |= z80.FlagPV
			}
			c.F = flags
		} else if address == 0x4b {
			value = c.E
		}
		m.Write(0xffff, value)
		c.A = c.B
		m.Out(0xa8, c.A)
		return msx.TrapReturn
	}
}

func (d *dosSession) memoryLimit() int {
	if d.active && !d.dos2Mode {
		// A resident extension needs BDOS access to its own FCB and DMA
		// above the smaller TPA advertised to the next transient.
		return int(d.bdosMemoryLimit())
	}
	if !d.active && d.dos2 == nil {
		return 65536
	}
	return 0xffff // the expanded slot register is outside guest RAM
}

func (d *dosSession) dos2PageCapacity(address int, bank msx.RAMBank) int {
	offset := address % msx.PageSize
	if workspace, copied := d.copiedDOS2BDOS(); copied {
		if bank == d.ram(3) && offset >= int(d.residentAddress(dosBIOSStackTop))%msx.PageSize {
			// A disk loader can lend its original page 3 to the booted
			// system and map it into page 2 to fill a disk buffer.
			return msx.PageSize - offset
		}
		if bank == workspace {
			return max(0, int(d.dos2TPATop())%msx.PageSize-offset)
		}
	}
	if d.active && bank == d.ram(3) && offset < dosBIOSWorkspace%msx.PageSize {
		buffer := int(d.diskBuffer)
		if d.dos2Mode && buffer != 0 && address >= buffer && address < buffer+dos2SectorSize {
			return buffer + dos2SectorSize - address
		}
		// The BIOS workspace can hold DOS2 buffers. Keep the VSX workspace
		// between the TPA and the BIOS, including any mapper aliases, reserved.
		return max(0, int(d.dos2TPATop())%msx.PageSize-offset)
	}
	return msx.PageSize - offset
}

func (d *dosSession) valid(address uint16, size int) bool {
	if size < 0 || size > d.memoryLimit()-int(address) {
		return false
	}
	m := d.service.machine.Memory
	for at, end := int(address), int(address)+size; at < end; at = (at/msx.PageSize + 1) * msx.PageSize {
		if !d.active && at >= 0x4000 && at < 0x8000 {
			continue // Disk BASIC addresses mapper RAM below page-1 ROM.
		}
		bank, ok := m.MappedRAM(uint16(at))
		if !ok {
			return false
		}
		if d.active && d.dos2Mode && min(end-at, msx.PageSize-at%msx.PageSize) > d.dos2PageCapacity(at, bank) {
			return false
		}
	}
	return true
}

func (d *dosSession) LoadByte(address uint16) byte {
	if d.valid(address, 1) {
		if !d.active {
			return (guestMemory{d.service.machine}).LoadByte(address)
		}
		return d.service.machine.Read(address)
	}
	return 0
}

func (d *dosSession) StoreByte(address uint16, value byte) {
	if d.valid(address, 1) {
		if !d.active {
			(guestMemory{d.service.machine}).StoreByte(address, value)
			return
		}
		d.service.machine.Write(address, value)
	}
}

func (d *dosSession) ReadBlock(address uint16, size int) ([]byte, bool) {
	if !d.valid(address, size) {
		return nil, false
	}
	if !d.active {
		return (guestMemory{d.service.machine}).ReadBlock(address, size)
	}
	data := make([]byte, size)
	d.service.machine.Memory.ReadBlock(address, data)
	return data, true
}

func (d *dosSession) WriteBlock(address uint16, data []byte) bool {
	if !d.valid(address, len(data)) {
		return false
	}
	if !d.active {
		return (guestMemory{d.service.machine}).WriteBlock(address, data)
	}
	d.service.machine.Memory.WriteBlock(address, data)
	return true
}

func (d *dosSession) DMA() uint16 { return d.dma }
func (d *dosSession) DefaultDrive() byte {
	if d.cpm != nil {
		return d.cpm.drive
	}
	return d.drive
}

func (d *dosSession) DriveFiles() *dosfs.Files {
	if d.dos2Drives != nil {
		return d.dos2Drives
	}
	return d.files
}

func (d *dosSession) Directory(drive int) (string, bool) {
	root, ok := d.engine.Directory(d.DriveFiles().PhysicalDrive(drive))
	if ok && d.cpmMode && d.cpmUser != 0 {
		return path.Join(root, vbdos.CPM22UserDirectory(d.cpmUser)), true
	}
	return root, ok
}

func (d *dosSession) SetDirectory(drive int, path string) error {
	return d.engine.SetDirectory(d.DriveFiles().PhysicalDrive(drive), path)
}

func (d *dosSession) SetResolvedDirectory(drive int, path string) error {
	publish, err := d.engine.PrepareResolvedDirectory(d.DriveFiles().PhysicalDrive(drive), path)
	if err == nil {
		publish()
	}
	return err
}

func (d *dosSession) NavigateDirectory(name string, rebind bool, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	return d.service.navigate(d.DriveFiles(), d.engine, d.drive, name, rebind, d.dos2Mode, done)
}

func (d *dosSession) ResetDrive(drive int) {
	d.engine.ResetDrive(d.DriveFiles().PhysicalDrive(drive))
}

func (d *dosSession) ReturnToBASIC(program string) msx.TrapDisposition {
	if d.dos2Mode && !d.service.standaloneROM {
		if program != "" {
			return d.Output(d.encodeMessage(d.text("Named BASIC requires DOS1 or standalone VSX\r\n")), d.ResumeShell)
		}
		return d.confirmReset(d.ResumeShell)
	}
	if program == "" || d.basic == nil {
		return d.diskEnterBASIC(nil)
	}
	name, err := d.basicProgramName(program)
	if err != nil {
		return d.Output(d.encodeMessage(d.text("Invalid BASIC filename\r\n")), d.ResumeShell)
	}
	return d.diskEnterBASIC(name)
}

func (d *dosSession) basicProgramName(program string) ([]byte, error) {
	drive := d.drive
	if len(program) >= 2 && program[1] == ':' {
		drive = (program[0] &^ 0x20) - 'A'
		program = program[2:]
	}
	physical := d.DriveFiles().PhysicalDrive(int(drive))
	if physical < 0 || physical >= 8 {
		return nil, dos83.ErrInvalidName
	}
	gen, err := dos83.New(d.files.Codepage())
	if err != nil {
		return nil, err
	}
	if _, err := gen.Parse(program); err != nil {
		return nil, err
	}
	name, err := d.service.codec.EncodeUTF8(program)
	if err != nil {
		return nil, err
	}
	if len(name) > 12 || strings.ContainsAny(string(name), "\x00\r\n\"") {
		return nil, dos83.ErrInvalidName
	}
	return append([]byte{'A' + byte(physical), ':'}, name...), nil
}

func (d *dosSession) diskEnterBASIC(name []byte) msx.TrapDisposition {
	if d.dos2Mode && !d.service.standaloneROM {
		return d.confirmReset(func() msx.TrapDisposition { return d.warmBoot(0) })
	}
	if d.basic == nil {
		return d.Output(d.encodeMessage(d.text("BASIC requires -firmware native\r\n")), d.ResumeShell)
	}
	finish := func() msx.TrapDisposition {
		d.engine.ResetAll()
		d.closeErr = errors.Join(d.closeErr, d.transferDirectories(d.engine, d.service.engine), d.leave())
		if len(name) != 0 {
			d.service.runBasicProgram(name)
		}
		return msx.TrapContinue
	}
	if m := d.service.machine; m.PCM != nil && m.CPUExecutionMode() != d.basicCPU {
		return d.changeCPU(d.basicCPU, finish)
	}
	return finish()
}

func (d *dosSession) confirmReset(resume func() msx.TrapDisposition) msx.TrapDisposition {
	if d.requestReset == nil {
		return d.Output(d.encodeMessage(d.text("Reset is unavailable\r\n")), resume)
	}
	return d.Output(d.encodeMessage(d.text("Return to BASIC is incompatible with DOS2. Reset (Y/N)? ")), func() msx.TrapDisposition {
		return d.ReadLine(8, func(answer []byte) msx.TrapDisposition {
			if !strings.EqualFold(strings.TrimSpace(string(answer)), "y") {
				return resume()
			}
			d.requestReset()
			// Keep the guest idle until the frontend finishes this field and
			// starts a new machine through the normal reset path.
			cpu := &d.service.machine.CPU
			cpu.Halted, cpu.IFF1, cpu.IFF2, cpu.PendingEI = true, false, false, false
			return msx.TrapContinue
		})
	})
}

func (d *dosSession) changeCPU(mode byte, next func() msx.TrapDisposition) msx.TrapDisposition {
	d.service.machine.CPU.A = mode
	return d.bios(0, 0x0180, next) // CHGCPU
}

func (d *dosSession) shellStackTop() uint16 {
	if d.dos2Mode {
		// Some COM programs set SP just below the advertised BDOS gate by
		// decrementing only the low byte. Keep that byte nonzero.
		return d.dos2TPATop()
	}
	if d.cpmMode {
		return d.cpmCall5() & 0xff00
	}
	return d.bdosMemoryLimit()
}

func (d *dosSession) bdosMemoryLimit() uint16 {
	top := d.residentAddress(dosTPA)
	if d.dos1FATSize != 0 {
		// The CALL 5 trampoline and optional FAT follow the TPA.
		top -= 3 + d.dos1FATSize
	}
	if d.cpmMode {
		// The six bytes preceding the BDOS entry are available for DMA.
		return (top & 0xff00) + bdosEntryOffset
	}
	return top
}

func (d *dosSession) dos2TPATop() uint16 {
	return d.residentAddress(dos2Call5Entry)
}

func (d *dosSession) comStackTop() uint16 {
	if d.dos2Mode {
		// DOS2 programs can use the space immediately above the initial stack
		// frame. Keep that space below the BDOS entry.
		return (d.dos2TPATop() & 0xff00) - dosCOMStackReserve
	}
	return d.shellStackTop()
}

func (d *dosSession) COMCapacity() int {
	return int(d.comStackTop()) - comStart - dosCOMStackReserve
}

func (d *dosSession) DOS2() bool { return d.dos2Mode }

func (d *dosSession) DiskVerify() bool { return d.service.diskVerify != 0 }

func (d *dosSession) SetDiskVerify(enabled bool) {
	var value byte
	if enabled {
		value = 0xff
	}
	d.setVerify(value)
}

// DOS1 also exposes the byte written by BDOS 2Eh in the disk workspace.
func (d *dosSession) setVerify(value byte) {
	if d.dos2 == nil {
		d.service.machine.Write(diskVerifyFlag, value)
	}
	d.service.diskVerify = 0
	if value != 0 {
		d.service.diskVerify = 0xff
	}
}

func (d *dosSession) prepareTransient(stack, entry uint16) {
	d.mapDOS()
	d.prefix(false)
	d.dma = 0x80
	c := &d.service.machine.CPU
	c.SP, c.PC = stack, entry
	c.IM, c.Halted = 1, false
	c.IFF1, c.IFF2, c.PendingEI = true, true, false
	c.C = d.drive
}

func (d *dosSession) openTransient(name string, tail []byte, done func([]byte, error) msx.TrapDisposition) msx.TrapDisposition {
	if d.dos2Mode {
		var err error
		tail, err = d.openDOS2(name, tail)
		if err != nil {
			return done(nil, localize.New("DOS2 program setup failed"))
		}
	}
	if !d.cpmMode {
		return done(tail, nil)
	}
	// A directory can disappear after COMPAT, so build a fresh view for
	// each transient program before writing its memory or page zero.
	drive := int(d.drive)
	var process *cpmProcess
	var restored []int
	var err error
	return d.AwaitHostIO(func() {
		process, restored, err = d.prepareCPM(drive)
	}, func() msx.TrapDisposition {
		if err != nil {
			return done(nil, localize.Errorf("CP/M program setup failed: %w", err))
		}
		d.restoreCPMDirectories(restored)
		d.cpm = process
		return done(tail, nil)
	})
}

func (d *dosSession) startTransient(entry uint16, exited func(ProgramExit) msx.TrapDisposition) {
	d.comExit = exited
	d.setGuestActive(true)
	m := d.service.machine
	d.prepareTransient(d.comStackTop(), entry)
	if d.cpm != nil {
		m.Write(3, 0x94) // Yamaha's standard IOBYTE assignments
		d.cpmPageZero()
		// A return to the CCP bypasses a temporary guest hook at 0000h.
		push(m, d.residentAddress(cpmReturn))
		return
	}
	if d.dos2Mode {
		m.Write(0x37, 1) // LOAD_FLAG is cleared on the first BDOS call.
	}
	push(m, 0) // RET has the same effect as JP 0 and BDOS 0
}

func (d *dosSession) LaunchCOM(name string, code, tail []byte, fcbs [2][12]byte, exited func(ProgramExit) msx.TrapDisposition) msx.TrapDisposition {
	if len(code) == 0 || len(code) > d.COMCapacity() || len(tail) > DOSCommandTailLimit || exited == nil {
		return msx.TrapUnhandled
	}
	return d.openTransient(name, tail, func(tail []byte, err error) msx.TrapDisposition {
		if err != nil {
			return d.Output(d.encodeMessage(d.errorText(err)+"\r\n"), func() msx.TrapDisposition { return exited(ProgramExit{Status: 1}) })
		}
		d.startTransient(comStart, exited)
		m := d.service.machine
		m.Memory.WriteBlock(comStart, code)
		for i, addr := range []uint16{0x5c, 0x6c} {
			m.Memory.WriteBlock(addr, fcbs[i][:])
		}
		m.Write(0x80, byte(len(tail)))
		m.Memory.WriteBlock(0x81, tail)
		terminator := byte(13)
		if d.dos2Mode || d.cpm != nil {
			terminator = 0
		}
		m.Write(0x81+uint16(len(tail)), terminator)
		return msx.TrapContinue
	})
}

func (d *dosSession) ResumeShell() msx.TrapDisposition {
	d.service.machine.CPU.PC = d.residentAddress(dosCommand)
	return msx.TrapContinue
}

func (d *dosSession) MasterTicks() uint64 { return d.service.machine.MasterTicks() }

func (d *dosSession) AwaitHostIO(work func(), complete func() msx.TrapDisposition) msx.TrapDisposition {
	return d.service.machine.AwaitHostIO(work, complete)
}

func (d *dosSession) WaitForShellTick(tick uint64) msx.TrapDisposition {
	m := d.service.machine
	m.CPU.PC = d.residentAddress(dosCommand)
	m.HaltUntil(tick)
	return msx.TrapContinue
}

func (d *dosSession) warmBoot(status byte) msx.TrapDisposition {
	d.cpmResident = cpmResident{}
	return d.finishTransient(ProgramExit{Status: status})
}

func (d *dosSession) finishTransient(result ProgramExit) msx.TrapDisposition {
	m := d.service.machine
	d.closeProgram()
	keepConsole := d.cpm != nil && !result.Interrupted
	if result.Interrupted {
		d.cpmResident = cpmResident{}
	}
	result.CPMSubmit = d.cpm != nil && d.cpm.submitUser != nil && *d.cpm.submitUser == d.cpmUser
	err := errors.Join(d.closeDOS2(), d.closeCPM())
	if d.commandFrame == nil {
		err = errors.Join(err, d.engine.Close())
	}
	exited := d.comExit
	d.comExit = nil
	d.dma = 0x80
	d.biosCalls.discardFrom(0)
	d.mapDOS()
	d.prefix(keepConsole)
	m.CPU.SP, m.CPU.IM, m.CPU.Halted = d.shellStackTop(), 1, false
	m.CPU.IFF1, m.CPU.IFF2, m.CPU.PendingEI = true, true, false
	resume := func() msx.TrapDisposition {
		d.setGuestActive(false)
		if exited != nil {
			return exited(result)
		}
		return d.ResumeShell()
	}
	return d.bios(0, 0x00d2, func() msx.TrapDisposition {
		if err != nil {
			if result.Status == 0 {
				result.Status = 1
			}
			return d.Output(d.encodeMessage(d.text("Disk close error\r\n")), resume)
		}
		return resume()
	})
}
