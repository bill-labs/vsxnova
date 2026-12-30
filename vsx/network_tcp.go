package vsx

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"

	"go.one-one.info/network-clients/dhcpv4"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/ethernet"
)

const (
	unapiOK byte = iota
	unapiUnsupported
	unapiNoNetwork
	unapiNoData
	unapiParameter
	unapiQueryExists
	unapiInvalidIP
	unapiNoDNS
	unapiDNSFailure
	unapiNoConnectionSlot
	unapiConnectionExists
	unapiNoConnection
	unapiConnectionState
	unapiBuffer
	unapiDatagramTooLarge
)

func (s *NetworkService) tcpCall(m *msx.Machine) msx.TrapDisposition {
	c := &m.CPU
	fn := c.A
	c.A = unapiOK
	switch fn {
	case 0:
		s.networkInfo(m)
	case 1:
		s.capabilities(m)
	case 2:
		addr, ok := networkIPInfo(s.tcpip.Lease(), c.B)
		networkReturnIP(m, addr)
		if !ok {
			c.A = unapiParameter
		}
	case 3:
		c.B = 0
		if s.port.LinkUp() {
			c.B = 1
			if s.tcpip.Lease().Addr.IsValid() {
				c.B = 2
			}
		}
	case 4, 5:
		c.A = s.echoCall(m, fn)
	case 6:
		c.A = s.beginDNS(m)
	case 7:
		c.A = s.dnsStatus(m)
	case 8:
		c.A = s.openUDP(m)
	case 9:
		c.A = closeNetworkSockets(&s.udp, c.B, true)
	case 10, 11, 12:
		c.A = s.udpCall(m, fn)
	case 13:
		c.A = s.openTCP(m)
	case 14:
		c.A = closeNetworkSockets(&s.tcp, c.B, false)
	case 15:
		c.A = closeNetworkSockets(&s.tcp, c.B, true)
	case 16, 17, 18:
		c.A = s.streamCall(m, fn)
	case 25:
		if c.B > 1 || (c.B == 1 && c.C&^3 != 0) {
			c.A = unapiParameter
		} else if c.B == 1 && c.C != 3 {
			c.A = unapiUnsupported
		}
		c.C = 3
	case 28:
		if c.B > 1 || c.B == 1 && c.C > 1 {
			c.A = unapiParameter
		} else {
			if c.B == 1 {
				s.tcpip.SetPingReply(c.C != 0)
			}
			c.C = 0
			if s.tcpip.PingReply() {
				c.C = 1
			}
		}
	case 29:
		c.PC = networkWait
		return msx.TrapContinue
	default:
		c.A = unapiUnsupported
	}
	return msx.TrapReturn
}

func (s *NetworkService) networkInfo(m *msx.Machine) {
	c := &m.CPU
	setBasicFilePair(&c.H, &c.L, networkName)
	c.D, c.E, c.B, c.C = 1, 1, 0, 1
}

func (s *NetworkService) capabilities(m *msx.Machine) {
	c := &m.CPU
	switch c.B {
	case 1:
		const caps = 1 | 1<<2 | 1<<3 | 1<<5 | 1<<10 | 1<<13 | 1<<14
		setBasicFilePair(&c.H, &c.L, caps)
		c.D, c.E, c.B = 2, 0, 3
	case 2:
		s.reapTCP()
		c.B, c.C = byte(len(s.tcp)-1), byte(len(s.udp)-1)
		c.D, c.E = freeNetworkSockets(&s.tcp), freeNetworkSockets(&s.udp)
		c.H, c.L = 0, 0
	case 3:
		setBasicFilePair(&c.H, &c.L, ethernet.VirtualDatagramSize+28)
		setBasicFilePair(&c.D, &c.E, ethernet.VirtualDatagramSize+28)
	case 4:
		c.H, c.L, c.D, c.E = 0, 3, 0, 0
	default:
		c.A = unapiParameter
	}
}

func networkIPInfo(l dhcpv4.Lease, which byte) (netip.Addr, bool) {
	switch which {
	case 1:
		return l.Addr, true
	case 3:
		if l.Addr.IsValid() {
			return netip.AddrFrom4([4]byte(net.CIDRMask(l.Bits, 32))), true
		}
	case 4:
		if len(l.Routers) != 0 {
			return l.Routers[0], true
		}
		for _, r := range l.Routes {
			if r.To.Bits() == 0 {
				return r.Router, true
			}
		}
	case 5, 6:
		i := int(which - 5)
		if i < len(l.Resolvers) {
			return l.Resolvers[i], true
		}
	default:
		return netip.Addr{}, false
	}
	return netip.Addr{}, true
}

func (s *NetworkService) beginDNS(m *msx.Machine) byte {
	c := &m.CPU
	s.updateDNS()
	if c.B&1 != 0 {
		if s.dns.status == 1 {
			s.dns.cancel()
			s.dns = networkDNS{status: 2, answer: dnsAnswer{err: 18}}
		}
		return unapiOK
	}
	if c.B&^7 != 0 {
		return unapiParameter
	}
	if s.dns.status == 1 && c.B&4 != 0 {
		return unapiQueryExists
	}
	var host [254]byte
	length := 0
	for ; length < len(host); length++ {
		host[length] = m.Read(c.HL() + uint16(length))
		if host[length] == 0 {
			break
		}
	}
	if length == len(host) || length == 0 {
		return unapiParameter
	}
	name := string(host[:length])
	if addr, err := netip.ParseAddr(name); err == nil && addr.Is4() {
		s.clearDNS()
		s.dns = networkDNS{status: 2, kind: 1, answer: dnsAnswer{addr: addr}}
		c.B = 1
		networkReturnIP(m, addr)
		return unapiOK
	}
	if c.B&2 != 0 {
		return unapiInvalidIP
	}
	if !s.tcpip.Lease().Addr.IsValid() {
		return unapiNoNetwork
	}
	if len(s.tcpip.Lease().Resolvers) == 0 {
		return unapiNoDNS
	}
	s.clearDNS()
	ctx, cancel := context.WithCancel(s.ctx)
	result := make(chan dnsAnswer, 1)
	s.dns = networkDNS{cancel: cancel, result: result, status: 1}
	s.workers.Go(func() {
		addr, err := s.tcpip.Resolve(ctx, name)
		result <- dnsAnswer{addr, err}
	})
	c.B = 0
	return unapiOK
}

func (s *NetworkService) clearDNS() {
	if s.dns.cancel != nil {
		s.dns.cancel()
	}
	s.dns = networkDNS{}
}

func (s *NetworkService) updateDNS() {
	select {
	case answer := <-s.dns.result:
		s.dns.cancel()
		s.dns = networkDNS{answer: answer, status: 2}
	default:
	}
}

func (s *NetworkService) dnsStatus(m *msx.Machine) byte {
	c := &m.CPU
	if c.B&^1 != 0 {
		return unapiParameter
	}
	s.updateDNS()
	clearResult := c.B&1 != 0
	c.B, c.C = s.dns.status, s.dns.kind
	if s.dns.status != 2 {
		return unapiOK
	}
	answer := s.dns.answer
	if clearResult {
		s.clearDNS()
	}
	if answer.err != 0 {
		c.B = answer.err
		return unapiDNSFailure
	}
	networkReturnIP(m, answer.addr)
	return unapiOK
}

func (s *NetworkService) echoCall(m *msx.Machine, fn byte) byte {
	addr := m.CPU.HL()
	if fn == 4 {
		p := networkBlock(m, addr, 11)
		size := networkWord(p[9:])
		if size > ethernet.VirtualDatagramSize {
			return unapiDatagramTooLarge
		}
		if !s.tcpip.SendEcho(networkAddress(p), p[4], networkWord(p[5:]), networkWord(p[7:]), size) {
			return unapiNoNetwork
		}
		return unapiOK
	}
	echo, ok := s.tcpip.ReadEcho()
	if !ok {
		return unapiNoData
	}
	var p [11]byte
	ip := echo.Source.As4()
	copy(p[:], ip[:])
	p[4] = echo.TTL
	binary.LittleEndian.PutUint16(p[5:], echo.ID)
	binary.LittleEndian.PutUint16(p[7:], echo.Sequence)
	binary.LittleEndian.PutUint16(p[9:], echo.Size)
	m.Memory.WriteBlock(addr, p[:])
	return unapiOK
}

func (s *NetworkService) openTCP(m *msx.Machine) byte {
	c := &m.CPU
	p := networkBlock(m, c.HL(), 11)
	flags := p[10]
	if flags&0xf0 != 0 || networkWord(p[8:]) > 1080 && networkWord(p[8:]) != 0xffff {
		return unapiParameter
	}
	ip := networkAddress(p)
	remote := netip.AddrPortFrom(ip, networkWord(p[4:]))
	passive := flags&1 != 0
	if flags&0x0c != 0 || passive && !ip.IsUnspecified() {
		return unapiUnsupported
	}
	if !passive && (ip.IsUnspecified() || remote.Port() == 0) {
		return unapiParameter
	}
	if !s.tcpip.Lease().Addr.IsValid() {
		return unapiNoNetwork
	}
	s.reapTCP()
	number, slot := availableNetworkSocket(&s.tcp)
	if slot == nil {
		return unapiNoConnectionSlot
	}
	conn, result := s.tcpip.OpenTCP(networkWord(p[6:]), remote, passive)
	if result == ethernet.SocketOK {
		*slot = networkSocket{VirtualSocket: conn, resident: flags&2 != 0}
		c.B = number
	}
	return unapiSocketError(result)
}

func (s *NetworkService) reapTCP() {
	for i := range s.tcp {
		slot := &s.tcp[i]
		if slot.VirtualSocket != nil {
			if state, reason := slot.TCPStatus(); state == ethernet.TCPClosed {
				slot.abort(reason)
			}
		}
	}
}

func (s *NetworkService) openUDP(m *msx.Machine) byte {
	c := &m.CPU
	if c.B > 1 {
		return unapiParameter
	}
	if !s.tcpip.Lease().Addr.IsValid() {
		return unapiNoNetwork
	}
	number, slot := availableNetworkSocket(&s.udp)
	if slot == nil {
		return unapiNoConnectionSlot
	}
	conn, result := s.tcpip.OpenUDP(c.HL())
	if result == ethernet.SocketOK {
		*slot = networkSocket{VirtualSocket: conn, resident: c.B == 1}
		c.B = number
	}
	return unapiSocketError(result)
}

func (s *NetworkService) streamCall(m *msx.Machine, fn byte) byte {
	c := &m.CPU
	slot := lookupNetworkSocket(&s.tcp, c.B)
	if slot == nil {
		return unapiNoConnection
	}
	if slot.VirtualSocket == nil {
		c.C = slot.reason
		return unapiNoConnection
	}
	state, reason := slot.TCPStatus()
	if state == ethernet.TCPClosed {
		slot.abort(reason)
		c.C = reason
		return unapiNoConnection
	}
	switch fn {
	case 16:
		if c.HL() != 0 {
			var info [8]byte
			peer := slot.Peer()
			if peer.IsValid() {
				ip := peer.Addr().As4()
				copy(info[:], ip[:])
				binary.LittleEndian.PutUint16(info[4:], peer.Port())
			}
			binary.LittleEndian.PutUint16(info[6:], slot.LocalPort())
			m.Memory.WriteBlock(c.HL(), info[:])
		}
		rx := slot.Readable()
		// Keep the final response visible until the guest drains it.
		if state == ethernet.TCPCloseWait && rx != 0 {
			state = ethernet.TCPEstablished
		}
		c.B, c.C = byte(state), 0
		setBasicFilePair(&c.H, &c.L, uint16(min(rx, 65535)))
		c.D, c.E = 0, 0
		c.IX = uint16(min(slot.Writable(), 65535))
	case 17:
		if c.C&^3 != 0 {
			return unapiParameter
		}
		if state != ethernet.TCPEstablished && state != ethernet.TCPCloseWait {
			return unapiConnectionState
		}
		return unapiSocketError(slot.SendTCP(networkBlock(m, c.DE(), c.HL())))
	case 18:
		buf := make([]byte, c.HL())
		n := slot.ReadTCP(buf)
		m.Memory.WriteBlock(c.DE(), buf[:n])
		setBasicFilePair(&c.B, &c.C, uint16(n))
		c.H, c.L = 0, 0
	}
	return unapiOK
}

func (s *NetworkService) udpCall(m *msx.Machine, fn byte) byte {
	c := &m.CPU
	slot := lookupNetworkSocket(&s.udp, c.B)
	if slot == nil || slot.VirtualSocket == nil {
		return unapiNoConnection
	}
	switch fn {
	case 10:
		count, length := slot.PendingUDP()
		c.B = byte(count)
		setBasicFilePair(&c.D, &c.E, uint16(length))
		setBasicFilePair(&c.H, &c.L, slot.LocalPort())
	case 11:
		p := networkBlock(m, c.DE(), 8)
		remote := netip.AddrPortFrom(networkAddress(p), networkWord(p[4:]))
		length := networkWord(p[6:])
		if remote.Addr().IsUnspecified() || remote.Port() == 0 {
			return unapiParameter
		}
		if length > ethernet.VirtualDatagramSize {
			return unapiDatagramTooLarge
		}
		return unapiSocketError(slot.SendUDP(networkBlock(m, c.HL(), length), remote))
	case 12:
		packet, ok := slot.ReadUDP()
		if !ok {
			return unapiNoData
		}
		n := min(len(packet.Data), int(c.DE()))
		m.Memory.WriteBlock(c.HL(), packet.Data[:n])
		setBasicFilePair(&c.B, &c.C, uint16(n))
		c.IX = packet.Source.Port()
		networkReturnIP(m, packet.Source.Addr())
	}
	return unapiOK
}

func lookupNetworkSocket(slots *[9]networkSocket, n byte) *networkSocket {
	if n == 0 || n >= byte(len(slots)) {
		return nil
	}
	return &slots[n]
}

func (s *networkSocket) abort(reason byte) {
	if s.VirtualSocket != nil {
		s.Abort()
	}
	*s = networkSocket{reason: reason}
}

func availableNetworkSocket(slots *[9]networkSocket) (byte, *networkSocket) {
	for i := 1; i < len(slots); i++ {
		if slots[i].VirtualSocket == nil {
			return byte(i), &slots[i]
		}
	}
	return 0, nil
}

func freeNetworkSockets(slots *[9]networkSocket) byte {
	var count byte
	for i := 1; i < len(slots); i++ {
		if slots[i].VirtualSocket == nil {
			count++
		}
	}
	return count
}

func closeNetworkSockets(slots *[9]networkSocket, number byte, abort bool) byte {
	closeSocket := func(s *networkSocket) {
		if abort {
			s.abort(3)
		} else {
			s.CloseWrite()
		}
	}
	if number == 0 {
		for i := 1; i < len(slots); i++ {
			if s := &slots[i]; s.VirtualSocket != nil && !s.resident {
				closeSocket(s)
			}
		}
		return unapiOK
	}
	s := lookupNetworkSocket(slots, number)
	if s == nil || s.VirtualSocket == nil {
		return unapiNoConnection
	}
	closeSocket(s)
	return unapiOK
}

func unapiSocketError(err ethernet.SocketError) byte {
	switch err {
	case ethernet.SocketOK:
		return unapiOK
	case ethernet.SocketAddressInUse:
		return unapiConnectionExists
	case ethernet.SocketNoRoute:
		return unapiNoNetwork
	case ethernet.SocketBufferFull:
		return unapiBuffer
	case ethernet.SocketClosed:
		return unapiConnectionState
	default:
		return unapiNoConnection
	}
}
