package vsx

import (
	"bytes"
	"context"

	msx "go.one-one.info/vsxnova/core"
)

func (s *NetworkService) ethCall(m *msx.Machine) msx.TrapDisposition {
	c := &m.CPU
	switch c.A {
	case 0:
		s.networkInfo(m)
		c.A = 0
	case 1:
		s.mac, s.enabled, s.filters = s.initialMAC, true, 6
		s.frame, s.sending, s.outStatus = nil, nil, 0
		s.port.SetMACRAW(false)
		s.port.SetMACRAW(true)
		c.A = 0
	case 2, 11:
		c.L, c.H, c.E, c.D, c.C, c.B = s.mac[0], s.mac[1], s.mac[2], s.mac[3], s.mac[4], s.mac[5]
	case 3:
		c.A = 0
		if s.port.LinkUp() {
			c.A = 1
		}
	case 4:
		switch c.B {
		case 1:
			s.enabled = true
			s.port.SetMACRAW(true)
		case 2:
			s.enabled = false
			s.frame = nil
			s.port.SetMACRAW(false)
		}
		c.A = 2
		if s.enabled {
			c.A = 1
		}
	case 5:
		c.A = 3
	case 6:
		if c.B&0x80 == 0 {
			s.filters = c.B & 0x16
		}
		c.A = s.filters
	case 7, 8:
		s.receiveEthernet()
		if s.frame == nil {
			if c.A == 7 {
				c.A = 0
			} else {
				c.A = 1
			}
			break
		}
		setBasicFilePair(&c.B, &c.C, uint16(len(s.frame)))
		if c.A == 7 {
			c.A, c.H, c.L = 1, s.frame[12], s.frame[13]
		} else {
			if c.HL() != 0 {
				m.Memory.WriteBlock(c.HL(), s.frame)
			}
			s.frame, c.A = nil, 0
		}
	case 9:
		return s.sendEthernet(m)
	case 10:
		c.A = s.ethernetStatus()
	default:
		c.A = 0xff
	}
	return msx.TrapReturn
}

func (s *NetworkService) receiveEthernet() {
	if !s.enabled || s.frame != nil {
		return
	}
	for range 64 {
		frame := s.port.ReceiveFrame()
		if frame == nil {
			return
		}
		if len(frame) < 14 || len(frame) < 64 && s.filters&2 == 0 {
			continue
		}
		if s.filters&0x10 != 0 || bytes.Equal(frame[:6], s.mac[:]) ||
			(s.filters&4 != 0 && [6]byte(frame[:6]) == [6]byte{255, 255, 255, 255, 255, 255}) {
			s.frame = frame
			return
		}
	}
}

func (s *NetworkService) sendEthernet(m *msx.Machine) msx.TrapDisposition {
	c := &m.CPU
	length := c.BC()
	status := s.ethernetStatus()
	switch {
	case length < 16 || length > 1514:
		c.A = 1
	case !s.enabled || !s.port.LinkUp():
		c.A = 3
	case status == 1:
		c.A = 2
	default:
		frame := make([]byte, max(length, 64))
		m.Memory.ReadBlock(c.HL(), frame[:length])
		result, queued := s.port.SendFrameResult(frame)
		if !queued {
			c.A = 2
			break
		}
		s.sending, s.outStatus = result, 1
		c.A = 0
		if c.D == 0 {
			var sent bool
			return m.AwaitHostTask(s.ctx, func(ctx context.Context) { sent = s.port.WaitFrame(ctx, result) }, func() msx.TrapDisposition {
				c.A, s.outStatus = 3, 3
				if sent {
					c.A, s.outStatus = 0, 2
				}
				s.sending = nil
				return msx.TrapReturn
			})
		}
	}
	return msx.TrapReturn
}

func (s *NetworkService) ethernetStatus() byte {
	if s.sending != nil {
		select {
		case sent := <-s.sending:
			s.sending, s.outStatus = nil, 3
			if sent {
				s.outStatus = 2
			}
		default:
			if !s.port.LinkUp() {
				s.sending, s.outStatus = nil, 3
			}
		}
	}
	return s.outStatus
}
