package msx

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/vsxnova/audio"
	"go.one-one.info/vsxnova/internal/localize"
)

const (
	SFG01ROMSize = PageSize
	SFG05ROMSize = 2 * PageSize
)

type yamahaSFG struct {
	rom           []byte
	fm            *audio.OPM
	uart          ym2148
	clock         func() uint64
	changed       func()
	midiVector    byte
	outsideVector byte
}

func (s *yamahaSFG) read(address uint16) byte {
	register := address & 0x3fff
	if register < 0x3ff0 || register > 0x3ff7 {
		return s.rom[int(address)&(len(s.rom)-1)]
	}
	if s.fm == nil {
		return 0xff
	}
	switch register {
	case 0x3ff1:
		return s.fm.Status(s.clock())
	case 0x3ff5:
		tick := s.clock()
		s.uart.advance(tick)
		value := s.uart.read(tick)
		s.changed()
		return value
	case 0x3ff6:
		s.uart.advance(s.clock())
		s.changed()
		return s.uart.status()
	}
	return 0xff // no music keyboard connected; reserved locations are open bus
}

func (s *yamahaSFG) write(address uint16, value byte) {
	if s.fm == nil {
		return
	}
	switch address & 0x3fff {
	case 0x3ff0:
		s.fm.WriteAddress(value)
	case 0x3ff1:
		if s.fm.WriteData(value, s.clock()) {
			s.changed()
		}
	case 0x3ff3:
		s.midiVector = value
	case 0x3ff4:
		s.outsideVector = value
	case 0x3ff5:
		tick := s.clock()
		s.uart.advance(tick)
		s.uart.transmit(value, tick)
		s.changed()
	case 0x3ff6:
		tick := s.clock()
		s.uart.advance(tick)
		s.uart.configure(value, tick)
		s.uart.presentReceive(tick)
		s.uart.stageRX(tick, false)
		s.changed()
	}
}

func (s *yamahaSFG) irq(tick uint64) bool {
	s.uart.advance(tick)
	fmIRQ := s.fm.IRQ(tick)
	return s.uart.irq() || fmIRQ
}

// SetSFGMIDIPort connects the SFG's YM2148 to a borrowed MIDI byte transport.
func (m *Machine) SetSFGMIDIPort(port byteport.Port) error {
	if m.Memory.sfg == nil {
		return localize.New("msx: Yamaha SFG is not installed")
	}
	u := &m.Memory.sfg.uart
	u.port = port
	u.receiveQueue = nil
	if port != nil {
		u.receiveQueue = newSerialReceiveQueue[byteport.Word](m.serialReceive, 1, u.receiveCount(), 1)
	}
	return nil
}
