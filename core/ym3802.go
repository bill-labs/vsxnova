// SPDX-License-Identifier: GPL-3.0-or-later
package msx

import (
	"go.one-one.info/emulation/byteport"
	sn "go.one-one.info/sn-go"
)

// YM3802 implements the register bus, UART and timers from Yamaha's
// MCS Application Manual, sections 3 through 5 and appendices D/E. It deliberately
// knows nothing about Classroom Network packets or guest workspace addresses.
// MIDI sequencer and FSK remain separate work.
//
// Time uses 1/704 of a master tick: all periods of the board's nominal 4 MHz,
// 500 kHz and 614.4 kHz clocks are integral in this domain. No host clock is used.
type YM3802 struct {
	regs                                                  [0xa0]byte
	group                                                 byte
	pins                                                  byte
	pending                                               byte
	rx                                                    [128]ymReceived
	rxHead, rxCount                                       int
	receiveQueue                                          *serialReceiveQueue[ymReceived]
	rxOverruns                                            uint64 // observation only, not a guest register
	rxCleared                                             uint64 // words discarded by guest FIFO/reset commands
	tx                                                    [16]byte
	txHead, txCount                                       int
	rxFlags                                               byte
	txIdle                                                bool
	now, resetAt, timerAt, timerPeriod, idleAt, offlineAt uint64
	midiClockAt, midiClockLoadAt                          uint64
	midiClockReload                                       uint16
	resetHeld                                             bool
	lowFrom, lowThrough, breakAt                          uint64
	breakDetected                                         bool
	txBreakAt, lineBreakAt                                uint64
	lineBreakActive                                       bool
	shifting                                              bool
	frame                                                 YM3802Frame
	incoming                                              [128]YM3802Frame
	incomingHead, incomingCount                           int
	lineIndex                                             int
	hunter                                                [3]ymReceived
	hunterCount                                           int
	hunterBusy, hunterDiscard                             bool
	p7Changed                                             func(bool)

	// Transmit observes the start of a physical UART character. The owner must
	// schedule delivery on the same virtual clock, never on a wall-clock timer.
	Transmit func(YM3802Frame)
	// TransmitBreak reports changes to the forced-low TxD output, in chip quanta.
	TransmitBreak func(at uint64, active bool)
	// AbortTransmit reports reset truncating a character already announced.
	AbortTransmit func()

	// Output observes a completed character for a byte bridge. It is exclusive
	// with Transmit when connected through Machine.SetNetworkPort.
	Output func(byteport.Word)
}

type ymReceived struct{ data, errors byte }

// YM3802Frame is one serial character, not a network packet. Start and End
// are in the chip's exact clock domain. Receivers sample its actual bits.
type YM3802Frame struct {
	Start, End   uint64
	BitPeriod    uint64
	Data, Format byte
	Break        bool
}

const ymQuanta uint64 = 704
const ymTCLK uint64 = 10080 // nominal 4 MHz CPU interface clock
const ymCLKM uint64 = 80640 // nominal 500 kHz
const ymCLKF uint64 = 65625 // nominal 614.4 kHz
const ymDetectorPeriod uint64 = ymCLKF * 8192

const ymMIDIClockIRQ byte = 0x02
const ymMIDIClockIRQSource byte = 0x08 // R05.C/T selects clock detection over CLICK.

func NewYM3802() *YM3802 {
	return &YM3802{idleAt: 6 * ymDetectorPeriod, offlineAt: 24 * ymDetectorPeriod}
}

// SetInputs drives the board's external GPIO inputs; output-configured pins
// read their own output levels. In particular the station DIP occupies bits 0..3.
func (c *YM3802) SetInputs(pins byte) {
	previous := c.gpio()
	c.pins = pins
	c.notifyP7(previous)
}

func (c *YM3802) gpio() byte {
	return c.pins&^c.regs[0x94] | c.regs[0x95]&c.regs[0x94]
}

func (c *YM3802) notifyP7(previous byte) {
	if c.p7Changed != nil {
		current := c.gpio()
		if (current^previous)&0x80 != 0 {
			c.p7Changed(current&0x80 != 0)
		}
	}
}

func (c *YM3802) IRQAsserted() bool { return c.irqStatus()&c.regs[0x06] != 0 }
func (c *YM3802) irqStatus() byte {
	if c.regs[5]&ymMIDIClockIRQSource == 0 {
		return c.pending &^ ymMIDIClockIRQ // CLICK counter is not implemented.
	}
	return c.pending
}

func (c *YM3802) vector() byte {
	active := c.irqStatus() & c.regs[0x06]
	for i := 7; i >= 0; i-- {
		if active&(1<<i) != 0 {
			return c.regs[4] | byte(i<<1)
		}
	}
	return c.regs[4] | 0x10
}
func (c *YM3802) InterruptVector() (byte, bool) {
	return c.vector(), c.regs[5]&2 != 0 && (c.regs[5]&1 != 0 || c.IRQAsserted())
}
func (c *YM3802) address(port byte) byte {
	i := port & 7
	if i < 4 {
		return i
	}
	return c.group<<4 | i
}
func (c *YM3802) Read(port byte, tick uint64) byte {
	c.AdvanceTo(tick)
	return c.readRegister(c.address(port))
}

func (c *YM3802) readRegister(address byte) byte {
	switch address {
	case 0:
		return c.vector()
	case 2:
		return c.irqStatus()
	case 0x16:
		return 0 // FIFO-IRx consumes F8 automatically. Other messages are not implemented.
	case 0x34:
		s := c.rxFlags
		if c.hunterBusy {
			s |= 2
		}
		if c.rxCount > 0 {
			s |= 0x80 | c.rx[c.rxHead].errors
		}
		if c.incomingCount > 0 && c.incoming[c.incomingHead].Start <= c.now {
			s |= 1
		}
		return s
	case 0x36:
		if c.rxCount == 0 {
			return 0
		}
		b := c.rx[c.rxHead].data
		c.rxHead = (c.rxHead + 1) % len(c.rx)
		c.rxCount--
		if c.rxCount == 0 {
			c.pending &^= 0x20
		}
		c.receiveQueue.read(masterFromYM(c.now))
		c.presentReceive()
		return b
	case 0x54:
		var s byte
		if c.txCount == 0 {
			s |= 0x80
		}
		if c.txCount < len(c.tx) {
			s |= 0x40
		}
		if c.txIdle {
			s |= 4
		}
		if c.shifting {
			s |= 1
		}
		return s
	case 0x64:
		if c.incomingCount > 0 && c.incoming[c.incomingHead].Start <= c.now {
			f := c.incoming[c.incomingHead]
			if f.bit(int((c.now-f.Start)/f.BitPeriod)) == 0 {
				return 0
			}
		}
		return 0x80 // RxD idles high; FSK detection flags are not implemented
	case 0x74:
		return 0 // sequencer is not implemented
	case 0x96:
		return c.gpio()
	default:
		return 0xff // includes write-only and unassigned registers
	}
}

func (c *YM3802) Write(port, value byte, tick uint64) {
	c.AdvanceTo(tick)
	a := c.address(port)
	if a == 1 {
		c.group = value & 15
		if value&0x80 != 0 && !c.resetHeld {
			c.resetHeld = true
			c.resetAt = c.now + 32*ymTCLK
		}
		if value&0x80 == 0 {
			c.resetHeld = false
		}
		return
	}
	if c.resetHeld {
		return
	}
	switch a {
	case 3:
		if c.regs[5]&ymMIDIClockIRQSource == 0 {
			value &^= ymMIDIClockIRQ // Only the selected IRQ1 source is acknowledged.
		}
		c.pending &^= value
		if value&0x10 != 0 {
			c.rxFlags &^= 12
		} // manual 3.4.8: IC4 clears BRK and RxOL
	case 4:
		c.regs[a] = value & 0xe0
	case 5:
		c.regs[a] = value & 15
	case 0x94, 0x95:
		previous := c.gpio()
		c.regs[a] = value
		c.notifyP7(previous)
	case 6, 0x26, 0x27, 0x84, 0x86:
		c.regs[a] = value
	case 0x14, 0x45, 0x75:
		c.regs[a] = value & 0x3f
	case 0x24, 0x25:
		wasEnabled := c.receiveEnabled()
		c.regs[a] = value & 0x3f
		c.updateBreakReceiver(wasEnabled)
	case 0x44:
		wasLow := c.transmittingBreak()
		c.regs[a] = value & 0x7f
		c.updateBreakOutput(wasLow)
	case 0x35:
		wasEnabled := c.receiveEnabled()
		c.regs[a] = value & 0x13
		if value&2 == 0 {
			c.hunterCount = 0
			c.hunterBusy = false
			c.hunterDiscard = false
		}
		if value&0x80 != 0 {
			c.receiveQueue.reconfigure(masterFromYM(c.now), 0, false, c.rxCount)
			c.rxCleared += uint64(c.rxCount)
			c.rxHead = 0
			c.rxCount = 0
			c.pending &^= 0x20
		}
		if value&0x40 != 0 {
			c.rxFlags &^= 0x40
		}
		if value&8 != 0 {
			c.rxFlags &^= 8
			c.pending &^= 0x10
		}
		if value&4 != 0 {
			c.rxFlags &^= 4
			c.pending &^= 0x10
		}
		if value&1 == 0 {
			c.incomingHead, c.incomingCount, c.lineIndex = 0, 0, 0
			c.breakAt = 0
			c.lowThrough = 0
			c.breakDetected = false
		}
		c.updateBreakReceiver(wasEnabled)
	case 0x55:
		wasLow := c.transmittingBreak()
		c.regs[a] = value & 9
		c.updateBreakOutput(wasLow)
		if value&0x80 != 0 {
			c.txCount = 0
			c.txHead = 0
		} // does not create IRQ6
		if value&4 != 0 {
			c.txIdle = false
		}
		c.startTransmit()
	case 0x56:
		if c.txCount < len(c.tx) {
			c.tx[(c.txHead+c.txCount)%len(c.tx)] = value
			c.txCount++
			c.pending &^= 0x40
			c.startTransmit()
		}
	case 0x65:
		c.regs[a] = value & 0x8f
	case 0x66:
		c.regs[a] = value & 3
	case 0x67, 0x76, 0x77:
		c.regs[a] = value
	case 0x85:
		c.regs[a] = value & 0x3f
		if value&0x80 != 0 {
			c.loadTimer()
		}
	case 0x87:
		c.regs[a] = value & 0x3f
		c.midiClockReload = uint16(c.regs[0x86]) | uint16(c.regs[a])<<8
		if value&0x80 != 0 {
			c.midiClockLoadAt = c.now + 32*ymTCLK
		}
	}
	c.presentReceive()
}

func (c *YM3802) loadTimer() {
	n := uint64(c.regs[0x84]) | uint64(c.regs[0x85])<<8
	if n < 2 {
		c.timerAt = 0
		c.timerPeriod = 0
		return
	} // unspecified/inhibited loads
	c.timerPeriod = n * c.timerUnit()
	c.timerAt = c.now + c.timerPeriod
}

func (c *YM3802) timerUnit() uint64 {
	// Four CLKM periods with the nominal 0.5 MHz input, or eight when
	// configured for 1 MHz. The interface scan imposes a 16-TCLK minimum.
	unit := 4 * ymCLKM
	if c.regs[0x66]&2 != 0 {
		unit = 8 * ymCLKM
	}
	return max(unit, 16*ymTCLK)
}

func (c *YM3802) midiClockTimerSelected() bool { return c.regs[0x14]&3 == 3 }

func (c *YM3802) loadMIDIClock(from uint64) uint64 {
	if c.midiClockReload < 2 {
		c.midiClockAt = 0 // Manual figure 4.2(1) inhibits these load values.
		return 0
	}
	period := uint64(c.midiClockReload) * c.timerUnit()
	c.midiClockAt = from + period
	if c.midiClockTimerSelected() {
		// With only F8 in FIFO-IRx, the clock is detected and consumed
		// automatically. It never enters the ordinary UART receive FIFO.
		c.pending |= ymMIDIClockIRQ
	}
	return period
}

func (c *YM3802) advanceMIDIClock(target uint64) {
	due := c.midiClockAt
	if due == 0 || due > target {
		return
	}
	if period := c.loadMIDIClock(due); period != 0 && c.midiClockAt <= target {
		// Once IRQ1 is latched, more identical pulses only advance phase.
		c.midiClockAt = target + (period - (target-due)%period)
	}
}

func ymBitPeriod(rate byte) uint64 {
	switch rate & 0x18 {
	case 0:
		return ymCLKM * 16
	case 8:
		return ymCLKM * 32
	case 0x10:
		return ymCLKF * 32
	default:
		return ymCLKF * (64 << uint(rate&7))
	}
}
func ymDataBits(format byte) int {
	if format&0x20 != 0 {
		return 7
	}
	return 8
}
func ymParityBits(format byte) int {
	if format&0x10 == 0 {
		return 0
	}
	if format&0x28 == 8 {
		return 4
	}
	return 1
}
func ymFrameBits(format byte) int {
	n := 1 + ymDataBits(format) + ymParityBits(format) + 1
	if format&2 != 0 {
		n++
	}
	return n
}
func (f YM3802Frame) bit(index int) byte {
	if f.Break {
		return 0
	}
	if index <= 0 {
		return 0
	}
	n := ymDataBits(f.Format)
	if index <= n {
		return f.Data >> uint(index-1) & 1
	}
	p := ymParityBits(f.Format)
	if index <= n+p {
		v := f.Data
		if n == 7 {
			v &= 0x7f
		}
		if p == 4 {
			v >>= uint(2 * (index - n - 1))
			v &= 3
		}
		var b byte
		for ; v != 0; v >>= 1 {
			b ^= v & 1
		}
		if f.Format&4 != 0 {
			b ^= 1
		}
		return b
	}
	if f.Format&3 == 3 && index == n+p+1 {
		return 0
	} // LH stop type
	return 1
}
func (c *YM3802) startTransmit() {
	if c.shifting || c.txCount == 0 || !c.transmitterEnabled() {
		return
	}
	b := c.tx[c.txHead]
	c.txHead = (c.txHead + 1) % len(c.tx)
	c.txCount--
	if c.txCount == 0 {
		c.pending |= 0x40
	}
	c.shifting = true
	period := ymBitPeriod(c.regs[0x44])
	c.frame = YM3802Frame{Start: c.now, End: c.now + period*uint64(ymFrameBits(c.regs[0x45])), BitPeriod: period, Data: b, Format: c.regs[0x45], Break: c.transmittingBreak()}
	c.txIdle = false
	if c.Transmit != nil && (!c.frame.Break || c.TransmitBreak == nil) {
		c.Transmit(c.frame)
	}
}

func (c *YM3802) transmitterEnabled() bool {
	// Serial TxD can be bypassed or routed to the FSK modulator.
	return !c.resetHeld && c.regs[0x55]&1 != 0 && c.regs[0x44]&0x60 == 0
}

func (c *YM3802) transmitCharacterPeriod() uint64 {
	return ymBitPeriod(c.regs[0x44]) * uint64(ymFrameBits(c.regs[0x45]))
}

func (c *YM3802) receiveBreakDuration() uint64 {
	return 2 * ymBitPeriod(c.regs[0x24]) * uint64(ymFrameBits(c.regs[0x25]))
}

func (c *YM3802) transmittingBreak() bool {
	return c.regs[0x55]&8 != 0 && c.regs[0x44]&0x60 == 0
}

func (c *YM3802) updateBreakOutput(wasLow bool) {
	low := c.transmittingBreak()
	if low == wasLow {
		return
	}
	if low {
		// BRKE overrides the output line, even with an empty FIFO. The
		// internal transmitter still clocks queued characters as usual.
		c.txBreakAt = c.now + 2*c.transmitCharacterPeriod()
		if c.shifting {
			c.frame.Break = true
		}
	} else {
		c.txBreakAt = 0
	}
	if c.TransmitBreak != nil {
		c.TransmitBreak(c.now, low)
	}
}

func (c *YM3802) receiveBreakLine(at uint64, active bool) {
	c.lineBreakActive = active
	if !active {
		if c.lineBreakAt > at {
			c.lineBreakAt = 0
		}
		return
	}
	if c.receiveEnabled() {
		c.lineBreakAt = max(c.now, at+c.receiveBreakDuration())
	}
}

func (c *YM3802) updateBreakReceiver(wasEnabled bool) {
	if !c.receiveEnabled() {
		c.lineBreakAt = 0
	} else if !wasEnabled && c.lineBreakActive {
		c.lineBreakAt = c.now + c.receiveBreakDuration()
	}
}

func (c *YM3802) signalBreak() {
	c.rxFlags |= 8
	if c.regs[5]&4 != 0 {
		c.pending |= 0x10
	}
}

// Receive schedules a serial character from another transmitter. It is not a
// public NET-BIOS shortcut: framing/parity and FIFO insertion occur at the
// receiver's last stop-bit sample, at the configured receiver rate.
func (c *YM3802) Receive(frame YM3802Frame) {
	if frame.BitPeriod == 0 || frame.End <= frame.Start {
		return
	}
	if c.regs[0x35]&1 == 0 || c.regs[0x24]&0x20 != 0 || c.resetHeld {
		return
	}
	if c.incomingCount > 0 && frame.Start < c.receiveAt(c.incoming[c.incomingIndex(c.incomingCount-1)]) {
		return
	} // receiver still shifting
	if c.incomingCount == len(c.incoming) {
		c.rxFlags |= 0x40
		return
	} // bound a misdriven external source
	c.incoming[c.incomingIndex(c.incomingCount)] = frame
	c.incomingCount++
}

func (c *YM3802) incomingIndex(offset int) int {
	return (c.incomingHead + offset) % len(c.incoming)
}
func (c *YM3802) observeLine(frame YM3802Frame) {
	// Observe continuous LOW independently of character decoding. Adjacent BREAK
	// records have no MARK interval; acknowledge does not create a new edge.
	if frame.Break {
		if frame.Start > c.lowThrough || c.lowThrough == 0 {
			c.lowFrom = frame.Start
			c.breakDetected = false
		}
		c.lowThrough = frame.End
		duration := c.receiveBreakDuration()
		if !c.breakDetected && c.lowThrough-c.lowFrom >= duration {
			c.breakAt = c.lowFrom + duration
		}
	} else {
		c.lowThrough = 0
		c.breakAt = 0
		c.breakDetected = false
	}
}

func (c *YM3802) receiveAt(f YM3802Frame) uint64 {
	return f.Start + ymBitPeriod(c.regs[0x24])*uint64(2*ymFrameBits(c.regs[0x25])-1)/2
}
func (c *YM3802) finishReceive(f YM3802Frame) {
	format := c.regs[0x25]
	period := ymBitPeriod(c.regs[0x24])
	sample := func(i int) byte {
		q := period * uint64(2*i+1) / 2
		if q >= f.End-f.Start {
			return 1
		}
		return f.bit(int(q / f.BitPeriod))
	}
	var data, errors, parityErrors byte
	n, p := ymDataBits(format), ymParityBits(format)
	for i := 0; i < n; i++ {
		data |= sample(i+1) << uint(i)
	}
	for i := 0; i < p; i++ {
		want := YM3802Frame{Data: data, Format: format}.bit(n + 1 + i)
		if sample(n+1+i) != want {
			errors |= 0x10
			parityErrors |= 1 << uint(i)
		}
	}
	stop := n + p + 1
	if sample(stop) != (YM3802Frame{Format: format}).bit(stop) {
		errors |= 0x20
	}
	if format&2 != 0 && sample(stop+1) != 1 {
		errors |= 0x20
	}
	c.offlineAt = c.now + 24*ymDetectorPeriod
	if data == 0xf8 && errors == 0 && c.regs[0x35]&0x10 != 0 {
		return
	}
	c.huntReceive(ymReceived{data: data, errors: errors})
	if p == 4 && errors != 0 {
		c.huntReceive(ymReceived{data: parityErrors})
	} // manual 3.4.1
}

// Address hunter, manual section 4.4: buffer only the SysEx prefix,
// compare maker/device IDs, then pass or discard until the next status byte.
// This is a chip function, independent of Yamaha's Classroom wire protocol.
func (c *YM3802) huntReceive(v ymReceived) {
	if c.regs[0x35]&2 == 0 || v.data >= 0xf8 {
		c.pushReceive(v)
		return
	}
	if v.errors != 0 {
		// An erroneous word bypasses ID/start/stop checks. Release any
		// unexamined header, but do not accept an already rejected message.
		for i := 0; i < c.hunterCount; i++ {
			c.pushReceive(c.hunter[i])
		}
		c.hunterCount = 0
		c.pushReceive(v)
		return
	}
	if v.data >= 0x80 {
		c.hunterCount = 0
		c.hunterBusy = v.data == 0xf0
		c.hunterDiscard = false
		if c.hunterBusy {
			c.hunter[0] = v
			c.hunterCount = 1
			return
		}
		c.pushReceive(v)
		return
	}
	if !c.hunterBusy {
		c.pushReceive(v)
		return
	}
	if c.hunterDiscard {
		return
	}
	if c.hunterCount == 0 {
		c.pushReceive(v)
		return
	}
	c.hunter[c.hunterCount] = v
	c.hunterCount++
	if c.hunterCount == 2 && c.regs[0x26]&0x80 != 0 {
		return
	}
	// Manual 4.4.2: compare after all selected ID bytes have arrived.
	if c.hunter[1].data != c.regs[0x26]&0x7f ||
		(c.hunterCount == 3 && v.data != c.regs[0x27]&0x7f && !(v.data == 0x7f && c.regs[0x27]&0x80 != 0)) {
		c.hunterCount = 0
		c.hunterDiscard = true
		return
	}
	for i := 0; i < c.hunterCount; i++ {
		c.pushReceive(c.hunter[i])
	}
	c.hunterCount = 0
}

func (c *YM3802) pushReceive(v ymReceived) {
	if c.receiveQueue == nil {
		c.pushReceiveFIFO(v)
		return
	}
	c.receiveQueue.add(masterFromYM(c.now), v)
	c.presentReceive()
}

func (c *YM3802) receiveEnabled() bool {
	return !c.resetHeld && c.regs[0x35]&1 != 0 && c.regs[0x24]&0x20 == 0
}

func (c *YM3802) presentReceive() {
	if c.receiveQueue != nil {
		now := masterFromYM(c.now)
		period := masterFromYM(ymBitPeriod(c.regs[0x24]) * uint64(ymFrameBits(c.regs[0x25])))
		c.receiveQueue.reconfigure(now, period, c.receiveEnabled(), 0)
		c.receiveQueue.present(now, c.rxCount, 1, c.receiveEnabled(), c.pushReceiveFIFO)
	}
}

func (c *YM3802) pushReceiveFIFO(v ymReceived) {
	if c.rxCount == len(c.rx) {
		c.rxOverruns++
		// Section 3.4.1: preserve the oldest word, lose the SECOND oldest.
		old := c.rx[c.rxHead]
		c.rxHead = (c.rxHead + 1) % len(c.rx)
		c.rx[c.rxHead] = old
		c.rxCount--
		c.rxFlags |= 0x40
	}
	if c.rxCount == 0 {
		c.pending |= 0x20
	}
	c.rx[(c.rxHead+c.rxCount)%len(c.rx)] = v
	c.rxCount++
}

func (c *YM3802) nextEvent() uint64 {
	n := ^uint64(0)
	if due := c.receiveQueue.next(); due <= sn.MaxUint64/ymQuanta {
		n = due * ymQuanta
	}
	for _, v := range []uint64{c.resetAt, c.timerAt, c.midiClockLoadAt, c.idleAt, c.offlineAt, c.breakAt, c.txBreakAt, c.lineBreakAt} {
		if v != 0 && v < n {
			n = v
		}
	}
	if c.midiClockAt != 0 && c.pending&ymMIDIClockIRQ == 0 && c.midiClockTimerSelected() {
		n = min(n, c.midiClockAt)
	}
	if c.shifting && c.frame.End < n {
		n = c.frame.End
	}
	if c.lineIndex < c.incomingCount {
		n = min(n, c.incoming[c.incomingIndex(c.lineIndex)].Start)
	}
	if c.incomingCount > 0 {
		if v := c.receiveAt(c.incoming[c.incomingHead]); v < n {
			n = v
		}
	}
	return n
}
func (c *YM3802) AdvanceTo(tick uint64) { c.advance(tick * ymQuanta) }
func (c *YM3802) advance(target uint64) {
	for {
		next := c.nextEvent()
		if next > target {
			break
		}
		c.now = next
		if c.resetAt != 0 && c.resetAt == next {
			pins, group, held, tx, output, abort := c.pins, c.group, c.resetHeld, c.Transmit, c.Output, c.AbortTransmit
			previous, p7Changed := c.gpio(), c.p7Changed
			txBreak, lineLow := c.TransmitBreak, c.lineBreakActive
			if c.transmittingBreak() && txBreak != nil {
				txBreak(next, false)
			}
			if c.shifting && abort != nil {
				abort()
			}
			cleared := c.rxCleared + uint64(c.rxCount)
			overruns := c.rxOverruns
			queue := c.receiveQueue
			queue.reconfigure(masterFromYM(next), 0, false, c.rxCount)
			*c = YM3802{now: next, pins: pins, group: group, resetHeld: held, Transmit: tx, TransmitBreak: txBreak, Output: output, AbortTransmit: abort, lineBreakActive: lineLow, idleAt: next + 6*ymDetectorPeriod, offlineAt: next + 24*ymDetectorPeriod, rxCleared: cleared, rxOverruns: overruns, receiveQueue: queue, p7Changed: p7Changed}
			c.notifyP7(previous)
			c.presentReceive()
			continue
		}
		c.presentReceive()
		c.advanceMIDIClock(next)
		if c.midiClockLoadAt != 0 && c.midiClockLoadAt == next {
			c.midiClockLoadAt = 0
			c.loadMIDIClock(next)
		}
		if c.breakAt != 0 && c.breakAt == next {
			c.breakAt = 0
			c.breakDetected = true
			c.signalBreak()
		}
		if c.lineBreakAt != 0 && c.lineBreakAt == next {
			c.lineBreakAt = 0
			if c.receiveEnabled() {
				c.signalBreak()
			}
		}
		if c.txBreakAt != 0 && c.txBreakAt == next {
			c.txBreakAt = 0
			if c.Output != nil {
				c.Output(byteport.Word{Faults: byteport.Break})
			}
		}
		for c.lineIndex < c.incomingCount && c.incoming[c.incomingIndex(c.lineIndex)].Start <= next {
			c.observeLine(c.incoming[c.incomingIndex(c.lineIndex)])
			c.lineIndex++
		}
		if c.timerAt != 0 && c.timerAt == next {
			c.pending |= 0x80
			c.loadTimer()
		}
		if c.idleAt != 0 && c.idleAt == next {
			c.txIdle = true
			c.idleAt += 6 * ymDetectorPeriod
		}
		if c.offlineAt != 0 && c.offlineAt == next {
			c.rxFlags |= 4
			if c.regs[5]&4 == 0 {
				c.pending |= 0x10
			}
			c.offlineAt += 24 * ymDetectorPeriod
		}
		if c.shifting && c.frame.End == next {
			c.shifting = false
			if c.Output != nil && !c.frame.Break {
				c.Output(byteport.Word{Data: c.frame.Data & byte((1<<ymDataBits(c.frame.Format))-1), Valid: true})
			}
			c.idleAt = next + 6*ymDetectorPeriod
			c.startTransmit()
		}
		for c.incomingCount > 0 && c.receiveAt(c.incoming[c.incomingHead]) <= next {
			f := c.incoming[c.incomingHead]
			c.incomingHead = c.incomingIndex(1)
			c.incomingCount--
			if c.lineIndex > 0 {
				c.lineIndex--
			}
			c.finishReceive(f)
		}
	}
	if target > c.now {
		c.advanceMIDIClock(target)
		c.now = target
	}
}
