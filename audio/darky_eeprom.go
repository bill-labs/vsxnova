package audio

import (
	"errors"

	"go.one-one.info/emulation/ay"
)

const (
	DarkyFXEEPROMSize = 4096
	darkyEEPROMPage   = 32
	darkyEEPROMPages  = DarkyFXEEPROMSize / darkyEEPROMPage

	// 24LC32A, DS20001713N, pp. 1, 3, 8, 11: 400 kHz maximum bus
	// clock and 5 ms maximum page-programming cycle. Darky firmware's
	// SCL rate isn't published; use the specified fast-mode rate.
	// Random sequential read: address + two address bytes + repeated
	// start/read address + 32 data bytes, each with a ninth clock.
	darkyEEPROMClockDen   = 400_000 * ay.ClockDenominator
	darkyEEPROMReadClocks = 9 * (4 + darkyEEPROMPage)
	// Page write: address + two address bytes + 32 data, then tWC.
	darkyEEPROMWriteClocks = 9*(3+darkyEEPROMPage) + 400_000*5/1000
	darkyEEPROMReadDelay   = (darkyEEPROMReadClocks*ay.ClockNumerator + darkyEEPROMClockDen - 1) / darkyEEPROMClockDen
	darkyEEPROMWriteDelay  = (darkyEEPROMWriteClocks*ay.ClockNumerator + darkyEEPROMClockDen - 1) / darkyEEPROMClockDen
)

// DarkyFXEEPROM holds the raw 24LC32A image, eight 512-byte FV-1 programs.
// This format is also the full-image format of the native DKFXLOAD/DKFXSAVE.
type DarkyFXEEPROM [DarkyFXEEPROMSize]byte

// The AVR exposes a 32-byte transfer buffer and a nibble latch over port 42h.
// The EEPROM's transfer timeline is independent of the CPLD mailbox BUSY bit.
type darkyEEPROM struct {
	data      DarkyFXEEPROM
	buffer    [darkyEEPROMPage]byte
	index     byte
	lowNibble byte
	page      byte
	writing   bool
	readyAt   uint64
}

func newDarkyEEPROM() darkyEEPROM {
	var e darkyEEPROM
	for i := range e.data {
		e.data[i] = 0xff
	}
	return e
}

func (e *darkyEEPROM) advance(tick uint64) {
	if e.readyAt == 0 || tick < e.readyAt {
		return
	}
	start := int(e.page) * darkyEEPROMPage
	page := e.data[start : start+darkyEEPROMPage]
	if e.writing {
		copy(page, e.buffer[:])
	} else {
		copy(e.buffer[:], page)
	}
	e.readyAt = 0
}

func (e *darkyEEPROM) status() byte {
	if e.readyAt != 0 {
		return 1
	}
	return 0
}

func (e *darkyEEPROM) readBuffer() byte {
	if e.readyAt != 0 {
		return 0xff
	}
	value := e.buffer[e.index]
	e.index = (e.index + 1) & (darkyEEPROMPage - 1)
	return value
}

func (e *darkyEEPROM) write(register, value byte, tick uint64) {
	// The hardware manual requires polling 28h before accessing the
	// buffer or launching another transfer. Keep the active page intact
	// if software violates that protocol.
	if e.readyAt != 0 {
		return
	}
	switch register {
	case 0x29:
		e.index = value & (darkyEEPROMPage - 1)
	case 0x2b:
		e.lowNibble = value & 15
	case 0x2c:
		e.buffer[e.index] = (value&15)<<4 | e.lowNibble
		e.index = (e.index + 1) & (darkyEEPROMPage - 1)
	case 0x2d, 0x2e:
		e.page = value & (darkyEEPROMPages - 1)
		e.writing = register == 0x2e
		delay := darkyEEPROMReadDelay
		if e.writing {
			delay = darkyEEPROMWriteDelay
		}
		e.readyAt = tick + delay
	}
}

// DarkyFXEEPROM returns the completed contents of the external EEPROM.
// The volatile page buffer and partially completed transfers are not stored.
func (s *Sound) DarkyFXEEPROM(masterTick uint64) (DarkyFXEEPROM, bool) {
	if s.darky == nil {
		return DarkyFXEEPROM{}, false
	}
	s.advanceDarky(masterTick)
	return s.darky.eeprom.data, true
}

// LoadDarkyFXEEPROM imports an exact raw EEPROM image at machine startup.
func (s *Sound) LoadDarkyFXEEPROM(data DarkyFXEEPROM) error {
	if s.darky == nil {
		return errors.New("Darky is not installed")
	}
	if s.Rendering() {
		return errors.New("load Darky FX EEPROM before attaching audio")
	}
	s.darky.eeprom = darkyEEPROM{data: data}
	return nil
}
