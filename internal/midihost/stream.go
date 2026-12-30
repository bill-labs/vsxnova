package midihost

// Stream decodes one MIDI byte stream into the host engine's complete messages.
// Channel running status survives real-time bytes, but not system-common or
// SysEx status. Interrupted/incomplete messages and orphan data are discarded,
// as on a receiver; transport/timecode messages do not drive this renderer.
type Stream struct {
	channel     func(uint64, uint32) error
	exclusive   func(uint64, []byte) error
	status      byte
	data        [2]byte
	count, need byte
	sysex       bool
	payload     []byte
	size        int
}

func NewStream(channel func(uint64, uint32) error, exclusive func(uint64, []byte) error, maxSysEx int) *Stream {
	return &Stream{channel: channel, exclusive: exclusive, payload: make([]byte, maxSysEx)}
}

func (s *Stream) Reset() { s.status, s.count, s.need, s.sysex, s.size = 0, 0, 0, false, 0 }

// Push timestamps a message when its final byte is received. The callbacks
// must copy any SysEx data they retain (the shared engine already does so).
func (s *Stream) Push(time uint64, b byte) error {
	if b >= 0xf8 {
		if b == 0xff {
			return Status(0x39)
		} // System Reset is not a GM reset.
		return nil
	}
	if b&0x80 != 0 {
		if b == 0xf7 && s.sysex {
			s.sysex = false
			if s.size == 0 {
				return nil
			}
			if s.exclusive == nil {
				return Status(0x39)
			}
			return s.exclusive(time, s.payload[:s.size])
		}
		s.status, s.count, s.need, s.sysex, s.size = b, 0, 0, false, 0
		switch {
		case b < 0xf0:
			s.need = 2
			if b&0xf0 == 0xc0 || b&0xf0 == 0xd0 {
				s.need = 1
			}
		case b == 0xf0:
			s.sysex = true
		case b == 0xf1 || b == 0xf3:
			s.need = 1
		case b == 0xf2:
			s.need = 2
		}
		return nil
	}
	if s.sysex {
		if s.size == len(s.payload) {
			return Status(0x21)
		}
		s.payload[s.size] = b
		s.size++
		return nil
	}
	if s.need == 0 {
		return nil
	}
	s.data[s.count] = b
	s.count++
	if s.count < s.need {
		return nil
	}
	s.count = 0
	if s.status >= 0xf0 {
		s.status, s.need = 0, 0
		return nil
	}
	message := uint32(s.status) | uint32(s.data[0])<<8
	if s.need == 2 {
		message |= uint32(s.data[1]) << 16
	}
	if s.channel == nil {
		return Status(0x39)
	}
	return s.channel(time, message)
}
