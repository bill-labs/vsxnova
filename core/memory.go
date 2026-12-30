package msx

import (
	"encoding/binary"

	"go.one-one.info/emulation/ay"
	msxaudio "go.one-one.info/vsxnova/audio"
)

const (
	PageSize       = 0x4000
	WindowCount    = 4
	SlotCount      = 4
	SubslotCount   = 4
	RAMPages       = 32 // default mapper capacity
	MaxMapperPages = 256
)

// SlotLayout changes cartridge placement without changing the slot bus,
// mapper size or the MSX2+ CPU/video architecture.
type SlotLayout uint8

const (
	YIS503IIIR SlotLayout = iota
	YIS805
)

type ROMSet struct {
	KeyboardLayout      KeyboardLayout
	PSGModel            ay.Model // built-in sound chip; zero selects YM2149
	IntegratedPSG       bool     // MSX-Engine with fixed PSG port directions
	CBIOS               *CBIOS
	NativeBlockDisk     bool            // native ROM/DOS with only device-driver interception
	Cartridge           *CartridgeImage // primary slot 1 or subslot 1-0
	ExpandCartridgeSlot bool
	EmptyCartridgeSlot  bool // suppress the default MegaRAM when no ROM is inserted
	CartridgeAddons     [SubslotCount - 1]CartridgeAddon
	SoundCartridges     []SoundCartridgeProfile
	SlotPlan            *SlotPlan
	DenYoNet            *DenYoNetROM // Ethernet board
	GR8Net              *GR8NetROM   // mode 0 Ethernet board
	Ethernet            EthernetFramePort
	EthernetSockets     W5100SocketPort
	// R800Compatibility enables the dual-CPU Turbo R hardware profile.
	R800Compatibility   bool
	GFX9000             bool // optional I/O-mapped V9990 expansion
	Darky               bool // optional six-channel stereo PSG expansion
	DarkyJunior         bool // use the AY-3-8910 version of the Darky expansion
	DarkyFactoryROM     *msxaudio.DarkyFactoryROM
	MusicalMemoryMapper bool // optional 1 MiB mapper and SN76489AN in slot 2-0
	MoonSound           bool // optional YMF278B wavetable expansion
	MoonSoundROM        *msxaudio.MoonSoundROM
	MoonSoundRAMKiB     int  // sample SRAM capacity, zero selects the default
	OPNA                bool // Makoto-compatible YM2608 at ports 14h–17h
	OPNARhythmROM       *msxaudio.OPNARhythmROM
	MSXAudio            bool   // optional Y8950 sound expansion
	MSXAudioROM         []byte // optional Philips Music-BOX in slot 2-2
	FSCA1ROM            []byte // Panasonic FS-CA1 in slot 2-2
	FSCA1BootSynth      bool   // firmware switch selects the built-in music program
	SFGROM              []byte // Yamaha MBIOS in the side slot 3-3
	MSXAudioStereo      bool   // route Y8950 left and YM2413 right
	MSXAudioExpandedRAM bool   // optional 256 KiB of sample RAM in place of 32 KiB
	Language            *LanguageROM
	// MapperPages selects a power of two from 4 to 256 16 KiB segments.
	// Zero selects the default of 32 segments.
	MapperPages              int
	FlatRAM                  bool // fixed 64 KiB in the RAM slot, without mapper ports
	Painter                  []byte
	Layout                   SlotLayout
	CPM                      []byte
	BIOS                     []byte
	BASIC                    []byte
	XBIOS                    []byte
	KNJDRV                   []byte
	Kanji                    []byte
	Nextor                   []byte
	SunriseCartridge         []byte // original Sunrise firmware in primary slot 1
	SunriseIDE               bool   // standalone IDE registers in the VSX slot
	VSX                      []byte // optional standalone extension in slot 3-1
	Console                  []byte // service console extension for native BASIC
	NetworkService           []byte // optional network service ROM
	Disk                     []byte
	Network                  []byte // optional validated Yamaha card
	Serial                   []byte // mutually exclusive first-generation 8K Yamaha RS232 ROM
	StandardSerial           []byte // optional 8K SVI-757 ROM in slot 3-3
	SerialReceive            SerialReceiveConfig
	FMMIDI                   []byte // internal Turbo R MSX-MUSIC firmware in slot 2-3
	TurboROpening            []byte // Turbo R startup firmware in slot 3-0, page 1
	InvertSystemFlags        bool   // inverted F4h register on Panasonic MSX2+
	HangulDriver, HangulFont []byte
}

type pageKind uint8

const (
	pageEmpty pageKind = iota
	pageROM
	pageRAM

	pageNextor
	pageSunrise
	pageMegaRAM
	pageNetwork
	pageCartridge
	pageDenYoNet
	pageGR8Net
	pageFSCA1
	pageSFG
	pageMusicalMemoryMapper
)

type pageDesc struct {
	kind  pageKind
	data  []byte
	rom   ROMPage
	board *cartridgeBoard
}

type slot [WindowCount]pageDesc

type mappedWindow struct {
	page         []byte
	traps        *[PageSize]uint16
	directRead   bool
	readOnly     bool
	expandedLast bool
	megaRAM      bool
	network      bool
	nextor       bool
	sunrise      bool
	cartridge    pageKind
	board        *cartridgeBoard
}

var emptyPage = func() [PageSize]byte {
	var page [PageSize]byte
	for i := range page {
		page[i] = 0xff
	}
	return page
}()

const (
	internalMapperSlot      = 0x8b // 3-2
	musicalMemoryMapperSlot = 0x82 // 2-0
)

// mapperRAM holds the physical banks independently of the slot and bank latches.
type mapperRAM struct {
	ram     [][]byte
	ramLive int
}

// Memory owns the MSX slot bus, its 16 KiB windows and the sparse mapper in slot 3-2.
type Memory struct {
	*mapperRAM

	windows    [WindowCount]mappedWindow
	romPresent [ROMPages]bool
	romTraps   [ROMPages]*[PageSize]uint16
	dram       *dramMemory
	memcfg     byte
	xmemcfg    [SlotCount]byte
	rammap     [WindowCount]byte
	expanded   [SlotCount]bool
	basic      [SlotCount]slot
	expansion  [SlotCount][SubslotCount]slot
	nextor     []byte
	nextorBank byte
	sunrise    *sunriseIDE
	sunriseROM ROMPage
	hasDOS1    bool
	hasNextor  bool
	flatRAM    bool

	megaRAM     MegaRAM
	hasMegaRAM  bool
	network     *NetworkCartridge
	serial      *SerialCartridge
	cartridge   *cartridgeBoard
	addonBoards []*cartridgeBoard
	denyo       *denyoNet
	gr8         *gr8Net
	fsCA1       *fsCA1
	sfg         *yamahaSFG
	mmm         *musicalMemoryMapper
}

func NewMemory(roms ROMSet) *Memory {
	return newMemory(roms, nil)
}

func newMemory(roms ROMSet, mapper *mapperRAM) *Memory {
	pages := roms.MapperPages
	if pages == 0 {
		pages = RAMPages
	}
	if pages < 4 || pages > MaxMapperPages || pages&(pages-1) != 0 {
		panic("MSX mapper requires a power of two from 4 to 256 RAM pages")
	}
	if mapper == nil {
		mapper = &mapperRAM{ram: make([][]byte, pages)}
	}
	m := &Memory{
		mapperRAM: mapper,
		flatRAM:   roms.FlatRAM,

		nextor:    roms.Nextor,
		hasDOS1:   len(roms.Disk) >= PageSize,
		hasNextor: len(roms.Nextor) >= PageSize,
	}
	if len(roms.StandardSerial) != 0 && (len(roms.Serial) != 0 || len(roms.Network) != 0) ||
		len(roms.Serial) != 0 && len(roms.Network) != 0 {
		panic("msx: select one serial or classroom module")
	}
	if roms.DenYoNet != nil && roms.GR8Net != nil {
		panic("msx: select one Ethernet module")
	}
	if len(roms.Serial) != 0 {
		m.serial = newSerialCartridge(roms.Serial)
	} else if len(roms.StandardSerial) != 0 {
		m.serial = newSerialCartridge(roms.StandardSerial)
		m.serial.base = 0x80
	}
	if len(roms.Network) != 0 {
		m.network = newNetworkCartridge(roms.Network)
	}
	for window := range m.rammap {
		m.rammap[window] = byte(3 - window)
		m.mapEmpty(window, false)
	}
	if len(roms.SunriseCartridge) == SunriseROMSize {
		m.sunrise = newSunriseIDE()
		m.sunrise.firmware = roms.SunriseCartridge
	} else if roms.SunriseIDE || SunriseNextor(roms.Nextor) {
		m.sunrise = newSunriseIDE()
		m.sunriseROM = ROMVSX
	}
	plan := roms.SlotPlan
	if plan == nil {
		layout, err := roms.PlanSlots()
		if err != nil {
			panic(err)
		}
		plan = &layout
	}
	m.setupSlots(roms, *plan)
	if roms.R800Compatibility {
		m.installDRAM(roms)
	}
	m.memcfg = 0xff
	m.SlotWrite(0)
	return m
}

func romPage(data []byte, page int) pageDesc {
	start := page * PageSize
	end := start + PageSize
	if page < 0 || start < 0 || end > len(data) {
		return pageDesc{}
	}
	return pageDesc{kind: pageROM, data: data[start:end]}
}

func (m *Memory) setupSlots(roms ROMSet, plan SlotPlan) {
	m.basic[0][0] = m.physicalROM(roms.BIOS, 0, ROMBIOS)
	m.basic[0][1] = m.physicalROM(roms.BASIC, 0, ROMBASIC)
	m.setupCartridgeSlot(roms, plan)

	m.expanded[2], m.expanded[3] = true, true
	if len(roms.FSCA1ROM) == FSCA1ROMSize {
		m.fsCA1 = &fsCA1{rom: roms.FSCA1ROM}
		for page := range WindowCount {
			m.expansion[2][2][page] = pageDesc{kind: pageFSCA1}
		}
	} else {
		for page := range 2 {
			m.expansion[2][2][page+1] = romPage(roms.MSXAudioROM, page)
		}
	}
	// Primary slot 1 belongs to the external cartridge socket. Keep the
	// internal GT extension with the other services in expanded slot 2.
	fmMIDI := m.physicalROM(roms.FMMIDI, 0, ROMFMMIDI)
	if fmMIDI.kind == pageROM {
		m.expansion[2][3][1] = fmMIDI
	}
	// The YIS805 Painter is a linear 64K ROM in 3-0. Missing pages stay
	// erased; slot 2 holds our additional cartridges on both profiles.
	if roms.Layout == YIS805 {
		for page := 0; page < WindowCount; page++ {
			m.expansion[3][0][page] = m.physicalROM(roms.Painter, page, ROMPainter0+ROMPage(page))
		}
	}
	if roms.R800Compatibility && m.expansion[3][0][1].kind == pageEmpty {
		m.expansion[3][0][1] = romPage(roms.TurboROpening, 0)
	}

	m.expansion[3][1][0] = m.physicalROM(roms.XBIOS, 0, ROMSub)
	m.expansion[2][1][1] = m.physicalROM(roms.KNJDRV, 0, ROMKNJDRV0)
	m.expansion[2][1][2] = m.physicalROM(roms.KNJDRV, 1, ROMKNJDRV1)
	if roms.MusicalMemoryMapper {
		m.mmm = newMusicalMemoryMapper()
		for page := range WindowCount {
			m.expansion[2][0][page] = pageDesc{kind: pageMusicalMemoryMapper}
		}
	}
	m.setupDiskSlots(roms)
	if plan.Slot3[1] == consoleSlotDevice {
		m.installSlotDevice(roms, &m.expansion[3][1], consoleSlotDevice)
	}
	for sub, device := range plan.Slot2 {
		m.installSlotDevice(roms, &m.expansion[2][sub], device)
	}
	if len(roms.SFGROM) != 0 {
		if m.serial != nil || m.network != nil {
			panic("msx: Yamaha SFG cannot be combined with a serial or classroom module")
		}
		pages := WindowCount
		switch len(roms.SFGROM) {
		case SFG01ROMSize:
		case SFG05ROMSize:
			pages = 2
		default:
			panic("msx: Yamaha SFG requires a 16 or 32 KiB ROM")
		}
		m.sfg = &yamahaSFG{rom: roms.SFGROM, midiVector: 0xff, outsideVector: 0xff}
		for page := range pages {
			m.expansion[3][3][page] = pageDesc{kind: pageSFG}
		}
	} else if m.serial != nil && m.serial.standard() {
		m.expansion[3][3][1] = m.physicalROM(m.serial.rom, 0, ROMNetwork0)
	} else if m.network != nil {
		for page := 0; page < 2; page++ {
			m.expansion[3][3][page+1] = m.physicalROM(m.network.rom, page, ROMNetwork0+ROMPage(page))
			m.expansion[3][3][page+1].kind = pageNetwork
		}
	}
	for window := 0; window < WindowCount; window++ {
		m.expansion[3][2][window] = pageDesc{kind: pageRAM}
	}
}

func (m *Memory) setupDiskSlots(roms ROMSet) {
	miniCartridge := &m.expansion[3][1][1]
	if m.serial != nil && !m.serial.standard() {
		// The classroom Serial I/O Unit uses a separate ROM in the mini-cartridge slot.
		*miniCartridge = m.physicalROM(m.serial.rom, 0, ROMNetwork0)
		return
	}
	switch {
	case len(roms.Disk) >= PageSize:
		*miniCartridge = m.physicalROM(roms.Disk, 0, ROMDisk)
	case len(roms.VSX) >= PageSize:
		*miniCartridge = m.physicalROM(roms.VSX, 0, ROMVSX)
	case len(roms.Nextor) >= PageSize:
		*miniCartridge = pageDesc{kind: pageNextor}
		for bank := 0; bank < len(roms.Nextor)/PageSize && bank < 8; bank++ {
			m.romPresent[ROMNextor0+ROMPage(bank)] = true
		}
	case roms.Layout == YIS503IIIR && len(roms.CPM) >= PageSize:
		*miniCartridge = m.physicalROM(roms.CPM, 0, ROMCPM)
	}
}

func (m *Memory) mapEmpty(window int, expanded bool) {
	m.windows[window] = mappedWindow{
		page:         emptyPage[:],
		directRead:   true,
		readOnly:     true,
		expandedLast: expanded && window == WindowCount-1,
	}
}

func (m *mapperRAM) ramPage(page byte) []byte {
	index := page & byte(len(m.ram)-1)
	if m.ram[index] == nil {
		m.ram[index] = make([]byte, PageSize)
		m.ramLive++
	}
	return m.ram[index]
}

func (m *Memory) mapPage(window int, desc pageDesc, expanded bool) {
	mapped := mappedWindow{readOnly: true, expandedLast: expanded && window == WindowCount-1}
	if desc.rom != 0 {
		mapped.traps = m.romTraps[desc.rom]
	}
	switch desc.kind {
	case pageROM:
		if len(desc.data) == PageSize {
			mapped.page = desc.data
			mapped.sunrise = m.sunrise != nil && m.sunriseROM != 0 && desc.rom == m.sunriseROM
			if m.dram != nil && m.dram.active {
				if shadow := m.dram.pages[desc.rom]; shadow != nil {
					mapped.page = m.ramPage(shadow.segment)
					if !m.dram.pending {
						mapped.traps = shadow.traps
					}
				}
			}
		}
	case pageSunrise:
		mapped.sunrise = true
		mapped.page = m.sunrise.romPage()
	case pageNextor:
		mapped.nextor = true
		mapped.sunrise = m.sunrise != nil
		pages := len(m.nextor) / PageSize
		if pages != 0 {
			bank := int(m.nextorBank)
			if bank >= pages {
				bank = 0
			}
			mapped.page = m.nextor[bank*PageSize : (bank+1)*PageSize]
			if bank < 8 {
				mapped.traps = m.romTraps[ROMNextor0+ROMPage(bank)]
			}
		}
	case pageRAM:
		if !m.hiddenDRAMSegment(m.rammap[window]) {
			mapped.page = m.ramPage(m.rammap[window])
			mapped.readOnly = false
		}
	case pageMegaRAM:
		mapped.megaRAM = true
	case pageNetwork:
		mapped.network = true
	case pageCartridge, pageDenYoNet, pageGR8Net, pageFSCA1, pageSFG, pageMusicalMemoryMapper:
		mapped.cartridge, mapped.board = desc.kind, desc.board
	}
	if mapped.page == nil && !mapped.megaRAM && !mapped.network && mapped.cartridge == pageEmpty {
		m.mapEmpty(window, expanded)
		return
	}
	mapped.directRead = mapped.page != nil && !mapped.sunrise
	m.windows[window] = mapped
}

func (m *Memory) slotPage(window int, primary byte) (pageDesc, bool) {
	if m.expanded[primary] {
		subslot := m.xmemcfg[primary] >> (window * 2) & 3
		return m.expansion[primary][subslot][window], true
	}
	return m.basic[primary][window], false
}

func (m *Memory) updateMap() {
	for window := 0; window < WindowCount; window++ {
		primary := m.memcfg >> (window * 2) & 3
		desc, expanded := m.slotPage(window, primary)
		m.mapPage(window, desc, expanded)
	}
}

func (m *Memory) SlotRead() byte { return m.memcfg }

// SelectedSlot returns the BIOS slot ID selected at the address.
func (m *Memory) SelectedSlot(address uint16) byte {
	shift := (address >> 14) * 2
	primary := m.memcfg >> shift & 3
	if !m.expanded[primary] {
		return primary
	}
	return 0x80 | (m.SecondarySlots(primary)>>shift&3)<<2 | primary
}

// SelectSlot enables a public MSX slot ID (FxxxSSPP) in one 16K window.
// Unlike writing FFFF, this does not require the expanded slot in page 3.
func (m *Memory) SelectSlot(id byte, address uint16) {
	window := int(address >> 14)
	primary := id & 3
	shift := window * 2
	if m.expanded[primary] && id&0x80 != 0 {
		m.xmemcfg[primary] = m.xmemcfg[primary]&^(3<<shift) | (id>>2&3)<<shift
	}
	m.memcfg = m.memcfg&^(3<<shift) | primary<<shift
	m.updateMap()
}

// MemoryMapping is an opaque snapshot of the slot/mapper registers, not RAM
// contents or emulated time. It lets a host-owned caller resume its address
// space after a normally returning guest changes banks or ROM visibility.
type MemoryMapping struct {
	slots, nextorBank byte
	subslots          [SlotCount]byte
	mapper            [WindowCount]byte
	mmmBanks          [WindowCount]byte
	mmmControl        byte
	megaRAMBanks      [4]byte
	megaRAMWrite      bool
	sunriseEnabled    bool
	sunriseBank       byte
}

func (m *Memory) Mapping() MemoryMapping {
	mapping := MemoryMapping{slots: m.memcfg, nextorBank: m.nextorBank, subslots: m.xmemcfg, mapper: m.rammap,
		megaRAMBanks: m.megaRAM.banks, megaRAMWrite: m.megaRAM.writeEnabled,
		sunriseEnabled: m.sunrise != nil && m.sunrise.enabled}
	if m.mmm != nil {
		mapping.mmmBanks, mapping.mmmControl = m.mmm.banks, m.mmm.control
	}
	if m.sunrise != nil {
		mapping.sunriseBank = m.sunrise.bank
	}
	return mapping
}

func (m *Memory) RestoreMapping(mapping MemoryMapping) {
	m.memcfg, m.nextorBank, m.xmemcfg, m.rammap = mapping.slots, mapping.nextorBank, mapping.subslots, mapping.mapper
	m.megaRAM.banks, m.megaRAM.writeEnabled = mapping.megaRAMBanks, mapping.megaRAMWrite
	if m.mmm != nil {
		m.mmm.banks, m.mmm.control = mapping.mmmBanks, mapping.mmmControl
	}
	if m.sunrise != nil {
		m.sunrise.enabled, m.sunrise.bank = mapping.sunriseEnabled, mapping.sunriseBank
	}
	m.updateMap()
}

// RestoreSlotSelection releases a temporary inter-slot view. Cartridge bank
// writes and RAM-mapper writes performed by the called code are device effects
// and remain observable after the slot service returns.
func (m *Memory) RestoreSlotSelection(mapping MemoryMapping) {
	m.memcfg, m.xmemcfg = mapping.slots, mapping.subslots
	m.updateMap()
}

// IsMainROM checks the actual primary-0 ROM window, never a PC-only alias.
func (m *Memory) IsMainROM(address uint16) bool {
	if address >= 0x8000 {
		return false
	}
	window := int(address >> 14)
	primary := m.memcfg >> (window * 2) & 3
	desc, _ := m.slotPage(window, primary)
	return primary == 0 && desc.kind == pageROM
}

// RAMPage reports the physical mapper page selected at an address. A host
// continuation must not claim a trap from another mapped bank or a ROM alias.
func (m *Memory) RAMPage(address uint16) (byte, bool) {
	window := int(address >> 14)
	desc, _ := m.slotPage(window, m.memcfg>>(window*2)&3)
	return m.rammap[window], desc.kind == pageRAM && !m.hiddenDRAMSegment(m.rammap[window])
}

// RAMBank identifies RAM independently of the address window that maps it.
type RAMBank struct{ Slot, Segment byte }

func (b RAMBank) Read(m *Memory, address uint16) byte {
	return m.ReadMapperSlotRAM(b.Slot, b.Segment, address)
}

func (b RAMBank) Write(m *Memory, address uint16, value byte) {
	m.WriteMapperSlotRAM(b.Slot, b.Segment, address, value)
}

// MappedRAM reports where writable system or cartridge RAM is mapped.
func (m *Memory) MappedRAM(address uint16) (RAMBank, bool) {
	if segment, ok := m.RAMPage(address); ok {
		return RAMBank{Slot: internalMapperSlot, Segment: segment}, true
	}
	page := address >> 14
	if m.windows[page].cartridge == pageMusicalMemoryMapper && m.mmm.control&(1<<page) == 0 {
		if low := byte(address); m.mmm.hasRegisters(address) && (low == 0x3c || low >= 0xfc) {
			return RAMBank{}, false
		}
		return RAMBank{Slot: musicalMemoryMapperSlot, Segment: m.mmm.banks[page]}, true
	}
	return RAMBank{}, false
}

func (m *Memory) SlotWrite(value byte) {
	if value == m.memcfg {
		return
	}
	for window := 0; window < WindowCount; window++ {
		shift := window * 2
		primary := value >> shift & 3
		if primary == m.memcfg>>shift&3 {
			continue
		}
		desc, expanded := m.slotPage(window, primary)
		m.mapPage(window, desc, expanded)
	}
	m.memcfg = value
}

func (m *Memory) ExpansionRead() byte {
	primary := m.memcfg >> 6 & 3
	if !m.expanded[primary] {
		return 0xff
	}
	return ^m.xmemcfg[primary]
}

func (m *Memory) ExpansionWrite(value byte) {
	primary := m.memcfg >> 6 & 3
	if !m.expanded[primary] {
		return
	}
	old := m.xmemcfg[primary]
	if value == old {
		return
	}
	for window := 0; window < WindowCount; window++ {
		shift := window * 2
		subslot := value >> shift & 3
		if subslot == old>>shift&3 || m.memcfg>>shift&3 != primary {
			continue
		}
		m.mapPage(window, m.expansion[primary][subslot][window], true)
	}
	m.xmemcfg[primary] = value
}

func (m *Memory) MapperRead(window int) byte {
	return m.rammap[window&3] | ^byte(len(m.ram)-1)
}

func (m *Memory) MapperWrite(window int, value byte) {
	window &= 3
	if m.mmm != nil && m.mmm.control&mmmIndependent == 0 {
		m.mmm.setBank(window, value)
	}
	m.setInternalMapperSegment(window, value)
}

func (m *Memory) setInternalMapperSegment(window int, value byte) {
	if m.flatRAM {
		return
	}
	value &= byte(len(m.ram) - 1)
	if m.rammap[window] == value {
		return
	}
	m.rammap[window] = value
	m.updateMap()
}

func (m *Memory) SetNextorBank(bank byte) {
	bank &= 7
	if len(m.nextor) < PageSize || bank == m.nextorBank {
		return
	}
	m.nextorBank = bank
	m.updateMap()
}

func (m *Memory) HasNextor() bool  { return m.hasNextor }
func (m *Memory) HasDOS1() bool    { return m.hasDOS1 }
func (m *Memory) NextorBank() byte { return m.nextorBank }

func (m *Memory) Read(address uint16) byte {
	window := &m.windows[address>>14]
	offset := int(address & (PageSize - 1))
	if window.expandedLast && offset == PageSize-1 {
		return m.ExpansionRead()
	}
	if window.directRead {
		return window.page[offset]
	}
	if kind := window.cartridge; kind != pageEmpty {
		return m.readCartridge(kind, window.board, address)
	}
	if window.megaRAM {
		return m.megaRAM.read(address)
	}
	if window.network {
		return m.network.Read(address)
	}
	if window.sunrise {
		if value, ok := m.sunrise.read(address); ok {
			return value
		}
	}
	return window.page[offset]
}

func (m *Memory) ReadWord(address uint16) uint16 {
	window := &m.windows[address>>14]
	offset := int(address & (PageSize - 1))
	if window.directRead && offset < PageSize-1 &&
		(!window.expandedLast || offset < PageSize-2) {
		return binary.LittleEndian.Uint16(window.page[offset:])
	}
	return uint16(m.Read(address)) | uint16(m.Read(address+1))<<8
}

func (m *Memory) readCartridge(kind pageKind, board *cartridgeBoard, address uint16) byte {
	switch kind {
	case pageDenYoNet:
		return m.denyo.read(address)
	case pageGR8Net:
		return m.gr8.read(address)
	case pageFSCA1:
		return m.fsCA1.read(address)
	case pageSFG:
		return m.sfg.read(address)
	case pageMusicalMemoryMapper:
		return m.mmm.read(address)
	default:
		return board.read(address)
	}
}

func (m *Memory) Write(address uint16, value byte) {
	window := int(address >> 14)
	offset := int(address & (PageSize - 1))
	if m.windows[window].expandedLast && offset == PageSize-1 {
		m.ExpansionWrite(value)
		return
	}
	if kind := m.windows[window].cartridge; kind != pageEmpty {
		switch kind {
		case pageDenYoNet:
			m.denyo.write(address, value)
		case pageGR8Net:
			m.gr8.write(address, value)
		case pageFSCA1:
			m.fsCA1.write(address, value)
		case pageSFG:
			m.sfg.write(address, value)
		case pageMusicalMemoryMapper:
			m.mmm.write(address, value)
		default:
			m.windows[window].board.write(address, value)
		}
		return
	}
	if m.windows[window].sunrise {
		if m.sunrise.write(m, address, value) {
			return
		}
	} else if m.windows[window].nextor && address&0xf800 == 0x6000 {
		m.SetNextorBank(value)
		return
	}
	if m.windows[window].megaRAM {
		m.megaRAM.write(address, value)
		return
	}
	if m.windows[window].network {
		m.network.Write(address, value)
		return
	}
	if !m.windows[window].readOnly {
		m.windows[window].page[offset] = value
	}
}

func (m *Memory) ReadBlock(address uint16, dst []byte) {
	for i := range dst {
		dst[i] = m.Read(address + uint16(i))
	}
}

func (m *Memory) WriteBlock(address uint16, src []byte) {
	for i, value := range src {
		m.Write(address+uint16(i), value)
	}
}

func (m *Memory) RAMLive() int { return m.ramLive }

// MapperSegments is physical capacity, independent of sparse backing pages.
func (m *Memory) MapperSegments() int { return len(m.ram) }

func (m *Memory) RAMSlotCapacity(slot byte) int {
	if slot == internalMapperSlot {
		return m.MapperSegments()
	}
	if slot == musicalMemoryMapperSlot && m.mmm != nil {
		return len(m.mmm.ram)
	}
	return 0
}

// MapperSlot describes a physical memory mapper and its capacity.
type MapperSlot struct {
	Slot     byte
	Segments int
}

// MapperSlots returns the system mapper first, followed by any cartridge mappers.
func (m *Memory) MapperSlots() []MapperSlot {
	var slots []MapperSlot
	if !m.flatRAM {
		slots = append(slots, MapperSlot{Slot: internalMapperSlot, Segments: m.MapperSegments()})
	}
	if m.mmm != nil {
		slots = append(slots, MapperSlot{Slot: musicalMemoryMapperSlot, Segments: len(m.mmm.ram)})
	}
	return slots
}

// MapperSegmentForSlot reports the address window's bank in the given mapper,
// even while another slot occupies that window.
func (m *Memory) MapperSegmentForSlot(slot byte, address uint16) (byte, bool) {
	window := address >> 14
	switch slot {
	case internalMapperSlot:
		return m.rammap[window], true
	case musicalMemoryMapperSlot:
		if m.mmm != nil {
			return m.mmm.banks[window], true
		}
	}
	return 0, false
}

// SetMapperSegmentForSlot changes one mapper's bank without a broadcast port
// write or a change to the CPU's slot selectors.
func (m *Memory) SetMapperSegmentForSlot(slot byte, address uint16, value byte) {
	window := int(address >> 14)
	switch slot {
	case internalMapperSlot:
		m.setInternalMapperSegment(window, value)
	case musicalMemoryMapperSlot:
		if m.mmm != nil {
			m.mmm.setBank(window, value)
		}
	}
}

// ReadMapperSlotRAM accesses a physical segment of the specified mapper.
func (m *Memory) ReadMapperSlotRAM(slot, page byte, offset uint16) byte {
	switch {
	case slot == internalMapperSlot:
		return m.ReadMapperRAM(page, offset)
	case slot == musicalMemoryMapperSlot && m.mmm != nil:
		return m.mmm.readRAM(page, offset)
	}
	return 0xff
}

// WriteMapperSlotRAM writes a physical segment of the specified mapper.
func (m *Memory) WriteMapperSlotRAM(slot, page byte, offset uint16, value byte) {
	switch {
	case slot == internalMapperSlot:
		m.WriteMapperRAM(page, offset, value)
	case slot == musicalMemoryMapperSlot && m.mmm != nil:
		m.mmm.ramPage(page)[offset&(PageSize-1)] = value
	}
}

// ReadMapperRAM accesses physical RAM, independently of the CPU's slot and
// mapper windows. Like the hardware mapper, page and offset wrap. Reading an
// untouched page does not allocate it. Callers must own the machine lane.
func (m *Memory) ReadMapperRAM(page byte, offset uint16) byte {
	return m.mapperRAM.readRAM(page, offset)
}

func (m *mapperRAM) readRAM(page byte, offset uint16) byte {
	p := m.ram[page&byte(len(m.ram)-1)]
	if p == nil {
		return 0
	}
	return p[offset&(PageSize-1)]
}

func (m *Memory) WriteMapperRAM(page byte, offset uint16, value byte) {
	m.ramPage(page)[offset&(PageSize-1)] = value
	// Physical host access bypasses the CPU window's write protection. Keep
	// a host-owned edit coherent with the next dispatched shadow hook too.
	if m.hiddenDRAMSegment(page & byte(len(m.ram)-1)) {
		m.invalidateDRAMTraps()
	}
}

// SecondarySlots reads the physical secondary-slot latch without temporarily
// selecting its primary slot in CPU page 3. It does not update BIOS shadows.
func (m *Memory) SecondarySlots(primary byte) byte {
	primary &= 3
	if !m.expanded[primary] {
		return 0
	}
	return m.xmemcfg[primary]
}
