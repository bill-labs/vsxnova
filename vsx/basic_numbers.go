package vsx

import (
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx/basicnum"
)

func (s *Service) installNativeDiskConversions() {
	for _, spec := range []struct {
		address uint16
		size    byte
		make    bool
	}{
		{0xfe30, 2, true},  // MKI$
		{0xfe35, 4, true},  // MKS$
		{0xfe3a, 8, true},  // MKD$
		{0xfe3f, 2, false}, // CVI
		{0xfe44, 4, false}, // CVS
		{0xfe49, 8, false}, // CVD
	} {
		s.bindBasicDiskHook(spec.address, func() msx.TrapDisposition {
			if spec.make {
				return s.makeNativeDiskNumber(spec.size)
			}
			return s.convertNativeDiskNumber(spec.size)
		})
	}
}

func (s *Service) makeNativeDiskNumber(size byte) msx.TrapDisposition {
	m := s.machine
	m.CPU.A = size
	return s.callBASIC(0x517a, func() {
		var data [8]byte
		address := uint16(0xf7f6) // DAC
		if size == 2 {
			address += 2
		}
		m.Memory.ReadBlock(address, data[:size])
		m.CPU.A = size
		s.callBASIC(0x668e, func() { // GETSPA
			address := m.CPU.DE()
			descriptor, err := s.basicTemporary(int(size), address)
			if err != nil {
				s.nativeDiskError(16)
				return
			}
			m.Memory.WriteBlock(address, data[:size])
			s.publishBasicString(descriptor)
			s.nativeDiskReturn(1)
		})
	})
}

func (s *Service) convertNativeDiskNumber(size byte) msx.TrapDisposition {
	m := s.machine
	return s.callBASIC(basicString, func() {
		length, address, err := readBasicString(m, m.CPU.HL())
		if err != nil || length < int(size) {
			s.nativeDiskError(5)
			return
		}
		var data [8]byte
		m.Memory.ReadBlock(address, data[:size])
		number, err := basicnum.Decode(size, data[:size])
		if err != nil {
			s.nativeDiskError(5)
			return
		}
		s.publishBasicNumber(number)
		s.nativeDiskReturn(1)
	})
}

func readBasicString(m *msx.Machine, descriptor uint16) (int, uint16, error) {
	if descriptor > 0xfffc {
		return 0, 0, localize.Errorf("wrapping BASIC string descriptor")
	}
	length, address := int(m.Read(descriptor)), readWord(m, descriptor+1)
	if int(address)+length > 65536 {
		return 0, 0, localize.Errorf("wrapping BASIC string payload")
	}
	return length, address, nil
}

func readBASICNumber(m *msx.Machine) (basicnum.Value, error) {
	typ := m.Read(basicValueType)
	address := uint16(0xf7f6) // DAC
	if typ == 2 {
		address += 2
	}
	var data [8]byte
	m.Memory.ReadBlock(address, data[:])
	return basicnum.Decode(typ, data[:])
}

func (s *Service) basicTemporary(length int, address uint16) (uint16, error) {
	m := s.machine
	const tempPointer, tempBase, tempLimit = 0xf678, 0xf67a, 0xf698
	p := readWord(m, tempPointer)
	if m.Read(0xff6b) != 0xc9 || p < tempBase || p >= tempLimit || (p-tempBase)%3 != 0 {
		return 0, localize.Errorf("BASIC temporary string stack unavailable")
	}
	m.Write(tempLimit, byte(length)) // DSCTMP
	writeWord(m, tempLimit+1, address)
	m.Write(p, byte(length))
	writeWord(m, p+1, address)
	writeWord(m, tempPointer, p+3)
	return p, nil
}

func (s *Service) publishBasicString(descriptor uint16) {
	m := s.machine
	var acc [16]byte
	acc[2], acc[3] = byte(descriptor), byte(descriptor>>8)
	m.Memory.WriteBlock(0xf7f6, acc[:]) // DAC
	m.Write(basicValueType, 3)
}
