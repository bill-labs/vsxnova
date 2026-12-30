package msx

import (
	"go.one-one.info/emulation/z80"
	sn "go.one-one.info/sn-go"
)

type schedulerEvent uint8

const (
	schedulerField schedulerEvent = iota
	schedulerSerialRX
	schedulerSerialTX
	schedulerStorage
	schedulerHostTask
	schedulerSerialTXWrite
	schedulerSerialTXComplete
	schedulerSerialTXEnqueue
)

// cpuSchedule is owned by the machine lane. IO can shorten the current slice;
// no transport worker changes CPU state or this virtual deadline.
type cpuSchedule struct {
	paced, transmitted bool
	running            bool
	limit              uint64
	limitCycles        uint64
}

type cpuTimedHalt struct {
	tick   uint64
	pc, sp uint16
}

type peripheralIRQ uint8

const (
	irqYM3802 peripheralIRQ = 1 << iota
	irq8251
	irqOtherPeripherals
)

type schedulerIORefresh uint8

const (
	schedulerIORefreshAll schedulerIORefresh = iota
	schedulerIORefreshYM3802
	schedulerIORefresh8251
)

// HaltUntil idles instruction issue as a hardware HALT would. An interrupt
// can wake the CPU earlier. Otherwise instruction issue resumes at tick.
func (m *Machine) HaltUntil(tick uint64) {
	m.timedHalt = cpuTimedHalt{}
	m.CPU.Halted = tick > m.MasterTicks()
	if !m.CPU.Halted {
		return
	}
	m.timedHalt = cpuTimedHalt{tick: tick, pc: m.CPU.PC, sp: m.CPU.SP}
	if m.schedule.running {
		m.setCPUSliceLimit(min(m.schedule.limit, tick))
	}
}

func (m *Machine) updateTimedHalt() {
	wake := m.timedHalt
	if wake.tick == 0 {
		return
	}
	if !m.CPU.Halted || m.CPU.PC != wake.pc || m.CPU.SP != wake.sp {
		m.timedHalt = cpuTimedHalt{}
	} else if m.MasterTicks() >= wake.tick {
		m.CPU.Halted = false
		m.timedHalt = cpuTimedHalt{}
	}
}

func (m *Machine) setCPUSliceLimit(tick uint64) {
	m.schedule.limit = tick
	cycles := m.clockCycle
	if tick > m.clockTicks {
		cycles += 1 + ((tick - m.clockTicks - 1) >> m.clockShift)
	}
	m.schedule.limitCycles = cycles
}

// Like xzx2026's device-write adjustment, preserve the admitted CPU budget
// unless an access changes its next event. Update /INT directly so an already
// pending source enabled by this access is visible to the next instruction.
func (m *Machine) refreshCPUSlice() {
	if !m.schedule.running {
		return
	}
	m.recordSchedulerIORefresh(schedulerIORefreshAll)
	m.updateInterruptLine()
	m.setCPUSliceLimit(min(m.schedule.limit, m.nextCPUEvent(m.VDP.NextEvent(m.MasterTicks()))))
}

func (m *Machine) refreshVDPSlice(tick uint64) {
	if !m.schedule.running {
		return
	}
	m.publishInterruptLine()
	if next := m.VDP.NextEvent(tick); next < m.schedule.limit {
		m.setCPUSliceLimit(next)
	}
}

// UART accesses have already advanced their board through the bus timestamp.
// The other sources retain their levels and deadlines from the admitted
// slice. If an instruction has crossed another deadline, the planner will
// service that event before admitting another instruction.
func (m *Machine) refreshUARTSlice(source peripheralIRQ) {
	if !m.schedule.running {
		return
	}
	var asserted bool
	var next uint64
	if source == irqYM3802 {
		asserted, next = m.Network.Chip.IRQAsserted(), m.Network.nextEvent()
		m.recordSchedulerIORefresh(schedulerIORefreshYM3802)
	} else {
		asserted, next = m.Serial.IRQAsserted(), m.Serial.nextEvent()
		m.recordSchedulerIORefresh(schedulerIORefresh8251)
	}
	m.peripheralIRQ &^= source
	if asserted {
		m.peripheralIRQ |= source
	}
	m.publishInterruptLine()
	if next < m.schedule.limit {
		m.setCPUSliceLimit(next)
	}
}

func masterFromYM(at uint64) uint64 {
	if at == sn.MaxUint64 {
		return at
	}
	tick := at / ymQuanta
	if at%ymQuanta != 0 {
		tick++
	}
	return tick
}

// nextCPUEvent is asked after advancing devices, not per instruction. Include
// device state transitions even when their interrupts are masked or disabled.
func (m *Machine) nextCPUEvent(next uint64) uint64 {
	if m.timedHalt.tick != 0 {
		next = min(next, m.timedHalt.tick)
	}
	if m.inputDeadline != 0 {
		next = min(next, m.inputDeadline)
	}
	if m.GFX9000 != nil {
		next = min(next, m.GFX9000.nextEvent())
	}
	if n := m.Network; n != nil {
		next = min(next, n.nextEvent())
	}
	if m.Serial != nil {
		next = min(next, m.Serial.nextEvent())
	}
	if m.MIDI != nil {
		next = min(next, m.MIDI.nextEvent())
	}
	if g := m.Memory.gr8; g != nil {
		next = min(next, g.timer.nextIRQ())
	}
	if m.MP3MSX != nil {
		next = min(next, m.MP3MSX.NextEvent())
	}
	next = min(next, m.Sound.NextMoonSoundIRQ(), m.Sound.NextMSXAudioIRQ())
	if m.opna != nil {
		next = min(next, m.opna.NextEvent())
	}
	if sfg := m.Memory.sfg; sfg != nil {
		next = min(next, sfg.fm.NextEvent(), sfg.uart.next())
	}
	return next
}

func (m *Machine) advanceCPUEvents() uint64 {
	m.updateTimedHalt()
	m.pollNetworkPort()
	// A service trap may charge more than a field. Close each elapsed field
	// in order, including its VDP command and raster work.
	tick := m.MasterTicks()
	next := m.advanceVideo(tick)
	m.advanceInput(tick)
	m.updateInterruptLineAfterNetworkPoll(true)
	return next
}

func (m *Machine) skipCPUIdleCycles() bool {
	if !m.CPU.Halted || m.CPU.NMIRequested || m.CPU.Interrupted && m.CPU.IFF1 && !m.CPU.PendingEI {
		return false
	}
	// Both processor contexts account for an idle Step in four cycles.
	remaining := m.schedule.limitCycles - m.CPU.Cycles
	m.CPU.Cycles += 4 * (1 + (remaining-1)/4)
	return true
}

func (m *Machine) runCPUSlice() z80.Trap {
	if m.r800.enabled {
		// A processor handoff also recomputes limitCycles for the resumed clock.
		for m.CPU.Cycles < m.schedule.limitCycles {
			if m.skipCPUIdleCycles() {
				break
			}
			if trap := m.stepCPU(); trap.Active() {
				return trap
			}
		}
		return z80.Trap{}
	}
	for m.CPU.Cycles < m.schedule.limitCycles {
		if m.skipCPUIdleCycles() {
			break
		}
		if trap := m.CPU.Step(m); trap.Active() {
			return trap
		}
	}
	return z80.Trap{}
}

// runScheduled preserves instruction and bus-event timestamps. Only reaching
// a deadline, an event-changing IO access or a service trap returns to the
// planner. Step is the instruction-level diagnostic reference.
func (m *Machine) runScheduled(target, fieldTarget uint64, frame *networkBuffer) z80.Trap {
	if m.CPU.InputPending() {
		return z80.Trap{Code: z80.TrapInput, PC: m.CPU.PC}
	}
	if m.MasterTicks() >= target {
		return z80.Trap{}
	}
	lastField := m.fields
	for {
		hostNext := m.pollHostIO()
		vdpNext := m.advanceCPUEvents()
		if m.schedule.transmitted {
			return z80.Trap{}
		}
		now := m.MasterTicks()
		if now >= target || fieldTarget != 0 && m.fields >= fieldTarget {
			return z80.Trap{}
		}
		if m.fields != lastField {
			// Drain PCM before continuing the budget. The caller drains at the final tick.
			if m.Sound.Rendering() {
				m.Sound.Sync(now)
			}
			if frame != nil && m.activeNetworkBuffer() == frame {
				frame.end()
				frame.begin()
			}
		}
		lastField = m.fields
		deviceNext := m.nextCPUEvent(vdpNext)
		next := min(target, deviceNext, hostNext)
		m.recordSchedulerBudget(target, deviceNext, hostNext)
		if m.cpuExecutionHeld() {
			// Use the original master tick for each device event even though
			// instruction issue is suspended.
			m.holdCPUUntil(max(now+1, next))
			continue
		}
		m.setCPUSliceLimit(next)
		m.schedule.running = true
		trap := m.runCPUSlice()
		m.schedule.running = false
		m.recordSchedulerSlice(next, trap.Active())
		if m.CPU.InputPending() {
			return trap
		}
		if trap.Active() {
			m.advanceCPUEvents()
			if !m.Traps.Handle(m, trap) {
				return trap
			}
		}
	}
}
