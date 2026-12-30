package msx

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/serialstream"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

// SetNetworkPort borrows a completed-character connection. Call only on the
// machine lane; the port itself may communicate with host workers. Nil detaches
// without closing it. The bit-level NetworkPair harness is mutually exclusive.
func (m *Machine) SetNetworkPort(port byteport.Port) error {
	if m.Serial != nil && !m.Serial.standard() {
		return m.setSerialEndpoint(port)
	}
	if m.Network == nil {
		return localize.Errorf("msx: Yamaha network ROM is not installed")
	}
	n := m.Network
	if port != nil && (n.port != nil || n.Chip.Transmit != nil || n.Chip.TransmitBreak != nil) {
		return localize.Errorf("msx: network board already connected")
	}
	n.port = port
	n.buffer = nil
	n.Chip.receiveQueue = nil
	n.rxReadyAt = 0
	n.Chip.Output = nil
	n.Chip.p7Changed = nil
	if port != nil {
		n.Chip.receiveQueue = newSerialReceiveQueue[ymReceived](m.serialReceive, len(n.Chip.rx), n.Chip.rxCount, len(n.Chip.hunter))
		n.buffer = newNetworkBuffer(port, n.Chip.rxOverruns, n.Chip.rxCleared)
		buffer := n.buffer
		if p, ok := port.(queuedNetworkWords); ok {
			buffer.rawPending = p.PendingInputWords
		}
		var splitCharacterEnd uint64
		if line, ok := port.(interface{ SetYamahaP7(bool) }); ok {
			line.SetYamahaP7(n.Chip.gpio()&0x80 != 0)
			n.Chip.p7Changed = func(high bool) {
				if n.Chip.shifting {
					splitCharacterEnd = n.Chip.frame.End
				}
				line.SetYamahaP7(high)
				buffer.player = serialstream.Player{}
				buffer.rxHead, buffer.rxCount = 0, 0
				n.rxReadyAt = 0
			}
		}
		n.Chip.Output = func(w byteport.Word) {
			// A character split across the two conductors is not a valid
			// completed word on either one.
			if w.Valid && n.Chip.now == splitCharacterEnd {
				return
			}
			period := n.Chip.frame.End - n.Chip.frame.Start
			if w.Faults&byteport.Break != 0 {
				period = n.Chip.transmitCharacterPeriod()
			}
			m.sendNetworkOutput(buffer, w, masterFromYM(n.Chip.now), masterFromYM(period))
		}
	}
	return nil
}

// SetSerialPort attaches a device to the standard RS-232C connector. The
// caller owns the endpoint and can detach it by passing nil.
func (m *Machine) SetSerialPort(port SerialPort) error {
	if m.Serial == nil || !m.Serial.standard() {
		return localize.Errorf("msx: standard RS-232C cartridge is not installed")
	}
	return m.setSerialEndpoint(port)
}

func (m *Machine) setSerialEndpoint(port byteport.Port) error {
	n := m.Serial
	if port != nil && n.port != nil {
		return localize.Errorf("msx: serial board already connected")
	}
	n.port, n.buffer, n.UART.Output = port, nil, nil
	n.receiveQueue = nil
	n.rxReadyAt = 0
	if port != nil {
		n.receiveQueue = newSerialReceiveQueue[byteport.Word](m.serialReceive, 1, i8251Resident(n.UART), 1)
		if modem, ok := port.(SerialPort); ok {
			modem.SetOutputLines(n.outputLines())
		}
		n.buffer = newNetworkBuffer(port, n.UART.Overruns, n.UART.Cleared)
		buffer := n.buffer
		if p, ok := port.(queuedNetworkWords); ok && !n.standard() {
			buffer.rawPending = p.PendingInputWords
		}
		n.UART.Output = func(w byteport.Word) {
			period := serialMasterTick(uint64(n.Timer.Channels[1].Period()) * n.UART.CharacterClocks())
			m.sendNetworkOutput(buffer, w, serialMasterTick(n.now), period)
		}
	}
	n.sampleModem()
	return nil
}

// NextSerialIO reports the next host pacing boundary for a serial endpoint.
// Pending input can still be in the transport after its wake was consumed.
// An enabled idle transmitter bounds the next CPU budget by the earliest
// completion of a character the guest could start during that budget.
func (m *Machine) NextSerialIO() (uint64, bool) {
	b := m.activeNetworkBuffer()
	if b == nil {
		return 0, false
	}
	input := b.rxCount != 0 || b.player.Queued() != 0
	if !input {
		if port, ok := b.port.(interface{ InputPending() bool }); ok {
			input = port.InputPending()
		}
	}
	next := uint64(sn.MaxUint64)
	if n := m.Serial; n != nil {
		clocks := n.UART.TXClocksToEvent()
		if clocks == 0 && n.UART.Command&1 != 0 && n.UART.CTS && m.cpuMayStartSerialTX() {
			if character := n.UART.CharacterClocks(); character != 0 {
				clocks = character + 1 // include the edge that loads the shifter
			}
		}
		if clocks != 0 {
			next = serialMasterTick(n.Timer.Channels[1].NextEvent(clocks))
		}
		if input && n.receiveCharacterTicks() != 0 {
			next = min(next, serialMasterTick(n.rxReadyAt))
		}
	} else {
		n := m.Network
		if n.Chip.shifting {
			next = masterFromYM(n.Chip.frame.End)
		} else if n.Chip.transmitterEnabled() && m.cpuMayStartSerialTX() {
			next = networkDeadline(m.MasterTicks(), masterFromYM(n.Chip.transmitCharacterPeriod()))
		}
		if n.Chip.txBreakAt != 0 {
			next = min(next, masterFromYM(n.Chip.txBreakAt))
		}
		if input {
			next = min(next, masterFromYM(n.rxReadyAt))
		}
	}
	return next, next != sn.MaxUint64
}

func (m *Machine) cpuMayStartSerialTX() bool {
	return !m.cpuExecutionHeld() &&
		(!m.CPU.Halted || m.CPU.IFF1 || m.CPU.NMIRequested || m.timedHalt.tick != 0)
}

func (n *NetworkCartridge) nextEvent() uint64 {
	next := masterFromYM(n.Chip.nextEvent())
	if n.port != nil && !n.buffer.rxUnobserved {
		next = min(next, masterFromYM(n.rxReadyAt))
	}
	return next
}

func (m *Machine) pollNetworkPort() {
	if m.Serial != nil {
		m.pollSerialPort()
		return
	}
	if m.Network == nil || m.Network.port == nil {
		return
	}
	n := m.Network
	c := n.Chip
	c.AdvanceTo(m.MasterTicks())
	if m.schedule.paced && n.buffer.rxUnobserved {
		return
	}
	n.buffer.rxUnobserved = false
	// Host queues can contain a whole field of completed characters. Native
	// records retain their source wire cadence; unknown-rate input falls back
	// to the local RX clock. Neither path turns a host batch into a CPU-speed
	// burst. No remote clock epoch is used. Strict mode discards completions
	// while RX is off. The optional queue leaves those words on the endpoint.
	if c.now < n.rxReadyAt {
		return
	}
	// An observed empty slot advances the service deadline, just like a word.
	if n.rxReadyAt == 0 {
		n.rxReadyAt = c.now
	}
	// Keep the oscillator phase across instruction boundaries. Rescheduling
	// from now would add each instruction's overshoot to every character and
	// make a sustained input stream progressively slower than the transmitter.
	period := ymBitPeriod(c.regs[0x24]) * uint64(ymFrameBits(c.regs[0x25]))
	if wire := n.buffer.inputPeriod(0); wire != 0 {
		period = min(wire, sn.MaxUint64/ymQuanta) * ymQuanta
	}
	ready := c.receiveEnabled()
	// The address hunter can release up to three words for one character.
	if c.receiveQueue == nil || ready && c.receiveQueue.space(len(c.hunter)) {
		if w, ok := m.receiveNetworkInput(n.buffer); ok {
			m.recordSerialReceive(n.buffer, masterFromYM(n.rxReadyAt))
			n.buffer.rxServiced++
			if !ready {
				n.buffer.rxDiscarded++
			}
			c.ReceiveWord(w)
		}
	}
	if n.buffer.rxUnobserved {
		return
	}
	n.rxReadyAt = nextReceiveSlot(n.rxReadyAt, c.now, period, m.schedule.paced && n.buffer.checkpointsInput())
	if due := n.buffer.player.Deadline(); due > m.MasterTicks() {
		n.rxReadyAt = min(due, sn.MaxUint64/ymQuanta) * ymQuanta
	}
}

// ReceiveWord accepts an already completed character on this receiver's lane.
// The byte bridge does not simulate a second UART shift or use a remote clock.
// Hardware FIFO, address hunter, interrupt and enable rules still apply.
func (c *YM3802) ReceiveWord(w byteport.Word) {
	if !c.receiveEnabled() {
		return
	}
	if w.Faults&byteport.Overrun != 0 {
		c.rxFlags |= 0x40
	}
	if w.Faults&byteport.Break != 0 {
		c.signalBreak()
	}
	if !w.Valid {
		return
	}
	var faults byte
	if w.Faults&byteport.Parity != 0 {
		faults |= 0x10
	}
	if w.Faults&byteport.Framing != 0 {
		faults |= 0x20
	}
	w.Data &= byte((1 << ymDataBits(c.regs[0x25])) - 1)
	c.offlineAt = c.now + 24*ymDetectorPeriod
	if w.Data == 0xf8 && faults == 0 && c.regs[0x35]&0x10 != 0 {
		return
	}
	c.huntReceive(ymReceived{data: w.Data, errors: faults})
}
