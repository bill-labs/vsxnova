package msx

import (
	"go.one-one.info/clock"
	"go.one-one.info/clock/timezone"
	"go.one-one.info/emulation/ay"
	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/emulation/rtctime"
	"go.one-one.info/emulation/z80"
	msxaudio "go.one-one.info/vsxnova/audio"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/ukc"
)

const (
	MasterTicksPerTState   uint64 = 16
	MasterClockNumerator          = masterclock.Numerator
	MasterClockDenominator        = masterclock.Denominator
	CPUClockNumerator             = MasterClockNumerator
	CPUClockDenominator           = MasterClockDenominator * MasterTicksPerTState
)

// Machine is the hardware spine already shared by every later MSX subsystem.
// RTC and Kanji ports are added without changing this Z80 bus.
type Machine struct {
	r800           r800State
	clockCycle     uint64
	clockTicks     uint64
	clockShift     uint8
	serialReceive  SerialReceiveConfig
	schedule       cpuSchedule
	schedulerStats schedulerStats
	peripheralIRQ  peripheralIRQ // Sampled levels from sources other than the VDP.
	timedHalt      cpuTimedHalt
	hostIO         *hostIOQueue
	cpuHolds       uint
	switchedDevice byte
	CPU            z80.CPU // active processor; S1990 switches this view at a boundary
	Memory         *Memory
	PSG            *ay.AY
	Sound          *msxaudio.Sound
	PCM            *msxaudio.TurboRPCM
	MIDI           *TurboRMIDI
	VDP            *VDP
	GFX9000        *V9990
	MP3MSX         *msxaudio.MP3MSX
	PPI            *PPI
	RTC            *RTC
	Network        *NetworkCartridge
	Serial         *SerialCartridge
	printer        parallelPrinter
	opna           *msxaudio.OPNA
	cassette       cassetteTransport
	Kanji          *Kanji
	Keyboard       Keyboard
	inputDeadline  uint64
	Joysticks      [2]Joystick
	Mice           [2]Mouse
	Traps          *TrapDispatcher
	fields         uint64
	systemF4       byte
	keyboardKeypad byte // numpad presses owned by the matrix until their release

	blockBackend       BlockBackend
	blockBuffered      *BufferedIO
	switchedExtensions map[byte]SwitchedIO

	language        *LanguageROM
	languageReady   bool
	languageChord   msxtext.LayoutChord
	languageCompose msxtext.Composer
	languageToggle  bool
	kanaRomaji      bool
	romaji          string

	screen9Available bool
	screen9          *screen9Console
	screen9Hangul    screen9Hangul
}

func NewMachine(roms ROMSet) *Machine {
	return NewMachineWithWallClock(roms, clock.System())
}

// NewMachineWithWallClock seeds the calendar from wall time. The RTC then
// advances on the machine's master clock.
func NewMachineWithWallClock(roms ROMSet, wall clock.Clock) *Machine {
	return newMachineWithWallClock(roms, wall, nil)
}

// NewMachineWithRTCClock uses an explicit calendar tick source in UTC.
// A nil source uses the same master-clock-driven RTC as NewMachine.
func NewMachineWithRTCClock(roms ROMSet, rtcClock RTCClock) *Machine {
	if rtcClock == nil {
		return NewMachine(roms)
	}
	return newMachine(roms, rtcClock, nil)
}

// NewMachineAfterReset constructs reset hardware with the previous machine's
// RAM and video RAM. The previous machine must be stopped and the memory
// configuration must be the same.
func NewMachineAfterReset(roms ROMSet, wall clock.Clock, previous *Machine) *Machine {
	return newMachineWithWallClock(roms, wall, previous)
}

func newMachineWithWallClock(roms ROMSet, wall clock.Clock, previous *Machine) *Machine {
	rtcClock := &machineRTCClock{wall: rtctime.WallClock{Source: wall}}
	m := newMachine(roms, rtcClock, previous)
	rtcClock.master = m.MasterTicks
	rtcClock.sync()
	m.RTC.SetDefaultTimeZone(timezone.Local())
	return m
}

func newMachine(roms ROMSet, rtcClock RTCClock, previous *Machine) *Machine {
	var mapper *mapperRAM
	var vram *vdpRAM
	var gfxVRAM *[gfxVRAMSize]byte
	if previous != nil {
		mapper, vram = previous.Memory.mapperRAM, previous.VDP.vdpRAM
		if previous.GFX9000 != nil {
			gfxVRAM = previous.GFX9000.vram
		}
	}
	sound := msxaudio.NewSoundWithPSG(roms.PSGModel)
	if roms.IntegratedPSG {
		sound.UseIntegratedPSG()
	}
	m := &Machine{
		clockShift:    4,
		serialReceive: roms.SerialReceive,

		Memory:   newMemory(roms, mapper),
		PSG:      sound.Chip(),
		Sound:    sound,
		VDP:      newVDP(vram),
		PPI:      NewPPI(),
		RTC:      NewRTC(rtcClock),
		Kanji:    NewKanji(roms.Kanji),
		Traps:    NewTrapDispatcher(),
		language: roms.Language,
	}
	if roms.InvertSystemFlags {
		m.systemF4 = 0xff
	}
	if previous != nil && previous.cassette.input != nil {
		m.cassette.input = previous.cassette.input
		m.cassette.position = previous.cassette.positionAt(previous.MasterTicks())
	}
	if roms.GFX9000 {
		m.installGFX9000(gfxVRAM)
	}
	if roms.Darky {
		model := ay.AY8930
		if roms.DarkyJunior {
			model = ay.AY38910
		}
		sound.EnableDarkyWithROM(model, roms.DarkyFactoryROM)
		if previous != nil {
			if battery, installed := previous.Sound.DarkyBattery(previous.MasterTicks()); installed {
				// The board is new and has no renderer yet. Its eight
				// nonvolatile sets survive reconstruction of the machine.
				_ = sound.LoadDarkyBattery(battery)
			}
			if eeprom, installed := previous.Sound.DarkyFXEEPROM(previous.MasterTicks()); installed {
				_ = sound.LoadDarkyFXEEPROM(eeprom)
			}
		}
	}
	if board := m.Memory.mmm; board != nil {
		sound.EnableSN76489()
		if previous != nil && previous.Memory.mmm != nil {
			board.mapperRAM = previous.Memory.mmm.mapperRAM
		}
	}
	if roms.MoonSound || roms.MoonSoundROM != nil {
		sound.EnableMoonSoundWithRAM(roms.MoonSoundRAMKiB)
		if roms.MoonSoundROM != nil {
			sound.InstallMoonSoundROM(roms.MoonSoundROM)
		}
	}
	if roms.OPNA || roms.OPNARhythmROM != nil {
		m.opna = sound.EnableOPNA(roms.OPNARhythmROM)
	}
	if m.Memory.fsCA1 != nil {
		sound.EnableFSCA1(roms.MSXAudioStereo, roms.MSXAudioExpandedRAM, roms.FSCA1BootSynth)
	} else if roms.MSXAudio || len(roms.MSXAudioROM) != 0 {
		sound.EnableMSXAudio(roms.MSXAudioStereo, roms.MSXAudioExpandedRAM)
	}
	if sfg := m.Memory.sfg; sfg != nil {
		sfg.fm = sound.EnableOPM(len(sfg.rom) == SFG05ROMSize)
		sfg.clock, sfg.changed = m.MasterTicks, m.refreshCPUSlice
	}
	if board := m.Memory.cartridge; board != nil && board.scc != nil {
		board.clock = m.MasterTicks
		sound.EnableSCC(board.scc)
	}
	for _, board := range m.Memory.addonBoards {
		if board != nil {
			board.clock = m.MasterTicks
			sound.EnableSCC(board.scc)
		}
	}

	if board := m.Memory.cartridge; board != nil && board.fmPAC != nil {
		sound.EnableFMPAC()
		board.fmPAC.writeOPLL = func(port, value byte) {
			sound.WriteFMPAC(port, value, m.MasterTicks())
		}
	}
	if g := m.Memory.gr8; g != nil {
		g.clock = m.MasterTicks
		g.timerChanged = m.refreshCPUSlice
	}
	m.Network = m.Memory.network
	m.Serial = m.Memory.serial
	m.Traps.installBuiltins()
	if sunrise := m.Memory.sunrise; sunrise != nil {
		sunrise.device.SetIOQueue(m.QueueHostIO)
	}

	m.installCBIOS(roms)
	m.installR800(roms)
	m.installLanguage(roms)
	m.installScreen9(roms)
	if roms.NativeBlockDisk {
		m.installBlockDiskTraps(roms)
		m.installNextorCBIOS(roms)
	}
	m.CPU.Reset()
	m.Keyboard.Reset()
	m.Keyboard.layout = roms.KeyboardLayout
	m.Joysticks[0].Reset(JoystickKeypad)
	m.Joysticks[1].Reset(JoystickNone)
	m.syncPPISlots()
	// A cold V9938 has a zero-length field due at tick zero. Absorb it here,
	// exactly as xzx2026 primes its scheduler, so the first public field is real.
	m.VDP.Plan(0)
	return m
}

func (m *Machine) Fetch(address uint16) (byte, uint16) {
	return m.Memory.Fetch(address)
}

// InstallMP3MSX connects an optional decoder before the CPU or sound starts.
func (m *Machine) InstallMP3MSX(decoder msxaudio.MP3Decoder) {
	m.MP3MSX = msxaudio.NewMP3MSX(decoder)
	m.Sound.InstallMP3MSX(m.MP3MSX)
}

// SelectSlot keeps the PPI latch and physical slot bus coherent when a
// platform implements an MSX slot service outside the BIOS ROM.
func (m *Machine) SelectSlot(id byte, address uint16) {
	m.Memory.SelectSlot(id, address)
	m.PPI.Write(PPIPortA, m.Memory.SlotRead())
}

// SelectBIOSSlot is a software slot service, unlike raw OUT/FFFF hardware IO.
// Only the selected secondary-slot pair is published into BIOS-owned RAM.
func (m *Machine) SelectBIOSSlot(id byte, address uint16, workspaceBank byte) {
	m.SelectBIOSSlotInRAM(id, address, RAMBank{Slot: internalMapperSlot, Segment: workspaceBank})
}

func (m *Machine) SelectBIOSSlotInRAM(id byte, address uint16, workspace RAMBank) {
	m.SelectSlot(id, address)
	primary := id & 3
	if workspace.Read(m.Memory, 0xfcc1+uint16(primary))&0x80 != 0 {
		field := uint16(0xfcc5) + uint16(primary)
		mask := byte(3 << ((address >> 14) * 2))
		old := workspace.Read(m.Memory, field)
		workspace.Write(m.Memory, field, old&^mask|m.Memory.SecondarySlots(primary)&mask)
	}
}

// RestoreBIOSMapping restores one immutable host-call context, not time or RAM.
// Raw hardware OUT/FFFF behavior remains independent of BIOS shadow publishing.
func (m *Machine) RestoreBIOSMapping(mapping MemoryMapping, ppi PPI, bank byte) {
	m.RestoreBIOSMappingInRAM(mapping, ppi, RAMBank{Slot: internalMapperSlot, Segment: bank})
}

func (m *Machine) RestoreBIOSMappingInRAM(mapping MemoryMapping, ppi PPI, workspace RAMBank) {
	var before [4]byte
	for primary := range before {
		before[primary] = m.Memory.SecondarySlots(byte(primary))
	}
	m.Memory.RestoreMapping(mapping)
	*m.PPI = ppi
	m.publishBIOSSlotChanges(before, workspace)
}

// RestoreBIOSSlotSelection ends an inter-slot call without rolling back writes
// to cartridge bank registers or other devices while the slot was selected.
func (m *Machine) RestoreBIOSSlotSelection(mapping MemoryMapping, ppi PPI, bank byte) {
	m.RestoreBIOSSlotSelectionInRAM(mapping, ppi, RAMBank{Slot: internalMapperSlot, Segment: bank})
}

func (m *Machine) RestoreBIOSSlotSelectionInRAM(mapping MemoryMapping, ppi PPI, workspace RAMBank) {
	var before [4]byte
	for primary := range before {
		before[primary] = m.Memory.SecondarySlots(byte(primary))
	}
	m.Memory.RestoreSlotSelection(mapping)
	*m.PPI = ppi
	m.publishBIOSSlotChanges(before, workspace)
}

// PublishBIOSSlotChanges is a continuation boundary. Unchanged hardware pairs
// retain their guest-owned RAM shadows, including unrelated hidden-slot bits.
func (m *Machine) PublishBIOSSlotChanges(before [4]byte, workspaceBank byte) {
	m.publishBIOSSlotChanges(before, RAMBank{Slot: internalMapperSlot, Segment: workspaceBank})
}

func (m *Machine) publishBIOSSlotChanges(before [4]byte, workspace RAMBank) {
	for primary, old := range before {
		value := m.Memory.SecondarySlots(byte(primary))
		var mask byte
		for shift := uint(0); shift < 8; shift += 2 {
			pair := byte(3 << shift)
			if (old^value)&pair != 0 {
				mask |= pair
			}
		}
		if mask != 0 {
			field := uint16(0xfcc5 + primary)
			previous := workspace.Read(m.Memory, field)
			workspace.Write(m.Memory, field, previous&^mask|value&mask)
		}
	}
}

func (m *Machine) Read(address uint16) byte {
	return m.Memory.Read(address)
}

// ReadWord implements z80.WordReadBus for operand and data accesses.
func (m *Machine) ReadWord(address uint16) uint16 {
	return m.Memory.ReadWord(address)
}

func (m *Machine) Write(address uint16, value byte) {
	m.Memory.Write(address, value)
}

func (m *Machine) MasterTicks() uint64 {
	return masterclock.CPUEvent(m.clockTicks, m.clockTicks, m.clockCycle, m.CPU.EventCycles(), m.clockShift)
}

// Complete the source instruction before swapping contexts. Its bus events
// and final cycles belong to that CPU's clock.
func (m *Machine) stepCPU() z80.Trap {
	if !m.r800.enabled {
		return m.CPU.Step(m)
	}
	m.r800.stepping = true
	trap := m.CPU.Step(m)
	m.r800.stepping = false
	if !m.CPU.InputPending() {
		m.applyCPUSelection()
	}
	return trap
}

func (m *Machine) syncPPISlots() {
	m.Memory.SlotWrite(m.PPI.Read(PPIPortA, 0))
}

func (m *Machine) advanceVideo(tick uint64) uint64 {
	if m.GFX9000 != nil {
		m.GFX9000.advance(tick)
	}
	return m.planVDP(tick)
}

func (m *Machine) planVDP(tick uint64) uint64 {
	for {
		fieldEnd := m.NextFieldTick()
		plan := m.VDP.Plan(tick)
		if !plan.FieldEnded {
			return plan.Next
		}
		if m.screen9 != nil {
			m.refreshScreen9(fieldEnd)
			plan.Next = m.VDP.NextEvent(fieldEnd)
		}
		m.fields++
		m.recordSchedulerEvent(schedulerField, fieldEnd)
		if tick == fieldEnd {
			return plan.Next
		}
	}
}

func (m *Machine) advanceInput(tick uint64) {
	if m.languageToggle {
		m.languageToggle = false
		national, _ := m.NationalLayout()
		m.SetNationalLayout(!national)
	}
	period := m.VDP.events[eventField] - m.VDP.fieldStart
	m.Keyboard.advance(tick, period)
	m.inputDeadline = m.Keyboard.resumeAt
	for port := range m.Joysticks {
		joystick, mouse := &m.Joysticks[port].input, &m.Mice[port].buttons
		joystick.advance(tick, period)
		mouse.advance(tick, period)
		m.inputDeadline = earlierInputDeadline(m.inputDeadline, joystick.next)
		m.inputDeadline = earlierInputDeadline(m.inputDeadline, mouse.next)
	}
}

func (m *Machine) FeedInput(event ukc.UKC) {
	if m.language != nil && m.language.Codec.Locale().HasNationalLayout() && !m.japaneseKeyboard() && m.languageChord.Feed(event) {
		m.languageToggle = !m.languageToggle
	}
	m.FeedPhysicalInput(event)
}

// FeedPhysicalInput publishes switches when a console owner already handles
// its own layout chord. It never translates a second character stream.
func (m *Machine) FeedPhysicalInput(event ukc.UKC) {
	var keypad byte
	if event.IsRaw() {
		for index, binding := range joystickKeys {
			if event.Code() == binding.key {
				keypad = 1 << index
				break
			}
		}
	}
	if m.keyboardKeypad&keypad != 0 {
		if event.Released() {
			m.keyboardKeypad &^= keypad
		}
		m.Keyboard.enqueue(event)
		return
	}
	for index := range m.Joysticks {
		if m.Joysticks[index].Feed(event) {
			return
		}
	}
	if !event.Released() {
		m.keyboardKeypad |= keypad
	}
	m.Keyboard.enqueue(event)
}

func (m *Machine) SetJoystickSource(connector int, source JoystickSource) {
	if connector >= 0 && connector < len(m.Joysticks) {
		m.Joysticks[connector].SetSource(source)
		m.Mice[connector] = Mouse{}
	}
}

func (m *Machine) SetJoystickState(connector int, closed byte) {
	if connector >= 0 && connector < len(m.Joysticks) {
		m.Joysticks[connector].SetGamepad(closed)
	}
}

// FeedJoystickState records host transitions before the next CPU budget.
// SetJoystickState remains available for an explicit level resynchronization.
func (m *Machine) FeedJoystickState(connector int, closed byte) {
	if connector >= 0 && connector < len(m.Joysticks) && m.Joysticks[connector].Source() == JoystickGamepad {
		m.Joysticks[connector].input.feed(closed)
	}
}

func (m *Machine) ReleaseKeyboardInput() {
	m.romaji = ""
	m.languageChord.Reset()
	m.languageCompose.Reset()
	m.keyboardKeypad = 0
	m.languageToggle = false
	m.Keyboard.Reset()
	for index := range m.Joysticks {
		if m.Joysticks[index].Source() == JoystickKeypad {
			m.Joysticks[index].ReleaseAll()
		}
	}
}

func (m *Machine) ReleaseInput() {
	m.ReleaseKeyboardInput()
	for index := range m.Joysticks {
		m.Joysticks[index].ReleaseAll()
		m.Mice[index].Release()
	}
}

func (m *Machine) FieldCount() uint64 { return m.fields }

// NextFieldTick returns the scheduled end of the current VDP field.
func (m *Machine) NextFieldTick() uint64 { return m.VDP.events[eventField] }

// RunToMasterTick advances the complete machine to an absolute point on its
// fixed master clock. A Z80 instruction may cross the target; the following
// call continues from that exact boundary, so the long-term rate never drifts.
func (m *Machine) RunToMasterTick(target uint64) z80.Trap {
	var frame *networkBuffer
	if target > m.MasterTicks() {
		frame = m.beginNetworkFrame()
		if frame != nil {
			defer frame.end()
		}
	}
	return m.runToMasterTick(target, frame)
}

// RunToClockCheckpoint yields on a deferred port read, a completed
// transmission, or the target. The caller paces the returned guest timestamp.
func (m *Machine) RunToClockCheckpoint(target uint64) z80.Trap {
	m.schedule.paced = true
	defer func() { m.schedule = cpuSchedule{} }()
	if target <= m.MasterTicks() {
		// Input or a worker can wake the frontend before it has another CPU cycle.
		m.pollHostIO()
		tick := m.MasterTicks()
		var serialDue bool
		if b := m.activeNetworkBuffer(); b != nil && !b.checkpointsInput() {
			serialTick, serialScheduled := m.NextSerialIO()
			serialDue = serialScheduled && serialTick <= tick
		}
		fieldDue := m.NextFieldTick() <= tick
		if serialDue {
			m.pollNetworkPort()
		}
		if fieldDue {
			m.advanceVideo(tick)
		}
		if serialDue || fieldDue {
			m.updateInterruptLineAfterNetworkPoll(serialDue)
		}
		return z80.Trap{}
	}
	if buffer := m.activeNetworkBuffer(); buffer != nil {
		buffer.depth++
		defer buffer.end()
	}
	return m.runToMasterTick(target, nil)
}

// ResumeInput completes the port read at its original bus timestamp. Call
// after the host has reached that tick, on the same machine lane as the CPU.
func (m *Machine) ResumeInput() {
	m.schedule.paced = true
	defer func() { m.schedule = cpuSchedule{} }()
	m.CPU.ResumeInput(m)
	m.applyCPUSelection()
}

func (m *Machine) runToMasterTick(target uint64, frame *networkBuffer) z80.Trap {
	trap := m.runScheduled(target, 0, frame)
	if !trap.Active() {
		m.Sound.Sync(m.MasterTicks())
	}
	return trap
}

// RunField is the headless/event-oriented form of RunToMasterTick.
func (m *Machine) RunField() z80.Trap {
	frame := m.beginNetworkFrame()
	if frame != nil {
		defer frame.end()
	}
	trap := m.runScheduled(^uint64(0), m.fields+1, frame)
	if !trap.Active() {
		m.Sound.Sync(m.MasterTicks())
	}
	return trap
}

// Step is the instruction-level diagnostic reference for budgeted execution.
func (m *Machine) Step() z80.Trap {
	m.pollHostIO()
	m.updateTimedHalt()
	m.pollNetworkPort()
	m.advanceVideo(m.MasterTicks())
	m.advanceInput(m.MasterTicks())
	m.updateInterruptLine()
	var trap z80.Trap
	if m.cpuExecutionHeld() {
		m.holdCPUUntil(m.MasterTicks() + (4 << m.clockShift))
	} else {
		trap = m.stepCPU()
	}
	m.updateTimedHalt()
	m.advanceVideo(m.MasterTicks())
	m.advanceInput(m.MasterTicks())
	m.updateInterruptLine()
	if trap.Active() && m.Traps.Handle(m, trap) {
		// A platform-owned service may charge its own bounded instruction
		// cost. Publish that boundary before exposing the machine again.
		m.advanceVideo(m.MasterTicks())
		m.updateInterruptLine()
		return z80.Trap{}
	}
	return trap
}

// updateInterruptLine preserves all independent devices on the shared /INT.
func (m *Machine) updateInterruptLine() {
	m.updateInterruptLineAfterNetworkPoll(false)
}

func (m *Machine) updateInterruptLineAfterNetworkPoll(polled bool) {
	tick := m.MasterTicks()
	var levels peripheralIRQ
	irq := false
	if m.GFX9000 != nil {
		irq = m.GFX9000.interrupted()
	}
	if m.Network != nil {
		if !polled || m.Network.port == nil || m.Serial != nil {
			m.Network.Chip.AdvanceTo(tick)
		}
		if m.Network.Chip.IRQAsserted() {
			levels |= irqYM3802
		}
	}
	if m.Serial != nil {
		if !polled {
			m.Serial.advance(tick)
		}
		if m.Serial.IRQAsserted() {
			levels |= irq8251
		}
	}
	if m.MIDI != nil {
		m.MIDI.advance(tick)
		irq = irq || m.MIDI.IRQAsserted()
	}
	if g := m.Memory.gr8; g != nil && g.timer.interruptPending(tick) {
		irq = true
	}
	if m.MP3MSX != nil && m.MP3MSX.InterruptPending(tick) {
		irq = true
	}
	if m.Sound.MoonSoundIRQ(tick) {
		irq = true
	}
	if m.opna != nil && m.opna.IRQ(tick) {
		irq = true
	}
	if m.Sound.MSXAudioIRQ(tick) {
		irq = true
	}
	if m.Memory.sfg != nil && m.Memory.sfg.irq(tick) {
		irq = true
	}
	if irq {
		levels |= irqOtherPeripherals
	}
	m.peripheralIRQ = levels
	m.publishInterruptLine()
}

func (m *Machine) publishInterruptLine() {
	m.CPU.Interrupted = m.peripheralIRQ != 0 || m.VDP.Interrupted()
}

func (m *Machine) InterruptAcknowledge() byte {
	// The CPU consumes its interrupt indication on entry. Re-sample the
	// shared line after device acknowledgements so a held level survives EI.
	defer m.updateInterruptLine()
	mp3IRQ := m.MP3MSX != nil && m.MP3MSX.InterruptPending(m.MasterTicks())
	if mp3IRQ {
		m.MP3MSX.AcknowledgeIRQ()
		m.refreshCPUSlice()
	}
	if m.Serial != nil || m.Network != nil {
		m.refreshCommunicationRead()
	}
	if m.Serial != nil {
		return 0xff
	} // no vector driver; /INT uses the common pull-up
	if m.Network != nil {
		m.Network.Chip.AdvanceTo(m.MasterTicks())
		if v, drives := m.Network.Chip.InterruptVector(); drives {
			return v
		}
		return 0xff // the previous YM vector is not a bus latch for VDP IRQs
	}
	if sfg := m.Memory.sfg; sfg != nil {
		sfg.uart.advance(m.MasterTicks())
		if sfg.uart.irq() {
			return sfg.midiVector
		}
		return sfg.outsideVector
	}
	if m.MIDI != nil && m.MIDI.IRQAsserted() {
		return 0xff
	}
	if g := m.Memory.gr8; g != nil && g.timer.interruptPending(m.MasterTicks()) {
		return 0xff
	}
	if mp3IRQ || m.Sound.MoonSoundIRQ(m.MasterTicks()) || m.Sound.MSXAudioIRQ(m.MasterTicks()) ||
		m.opna != nil && m.opna.IRQ(m.MasterTicks()) {
		return 0xff
	}
	return m.CPU.Vector
}
