package vsx

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/ethernet"
)

const virtualNetworkPortID = 0xbf

const (
	portNetConfig byte = iota + 1
	portNetTCPConnect
	portNetTCPListen
	portNetTCPClose
	portNetTCPShutdown
	portNetTCPState
	portNetTCPSend
	portNetTCPReceive
	portNetUDPOpen
	portNetUDPClose
	portNetUDPStatus
	portNetUDPSend
	portNetUDPReceive
	portNetDNSStart
	portNetDNSResult
	portNetFrameSend
	portNetFrameReceive
	portNetUDPDiscard
	portNetTCPDisconnect
)

type networkChannel struct {
	service *NetworkService
	frames  *ethernet.FrameReceiver
	frame   []byte
	dns     networkDNS
	tcp     [9]networkSocket
	udp     [9]networkSocket
}

func (p *networkChannel) Close() {
	if p.frames != nil {
		p.frames.Close()
	}
	if p.dns.cancel != nil {
		p.dns.cancel()
	}
	for i := range p.tcp {
		p.tcp[i].abort(0)
		p.udp[i].abort(0)
	}
}

func (p *networkChannel) Request(_ *msx.Machine, op byte, data []byte, complete func(byte, []byte)) {
	code, reply := p.request(op, data)
	complete(code, reply)
}

func (p *networkChannel) request(op byte, data []byte) (byte, []byte) {
	s := p.service
	if op == portNetConfig {
		if len(data) != 0 {
			return msx.BufferedInvalid, nil
		}
		// Mode, link state, MAC, IPv4 address, mask, gateway and two DNS addresses.
		var config [28]byte
		if s.port.LinkUp() {
			config[1] = 1
		}
		copy(config[2:], s.mac[:])
		if s.tcpip != nil {
			config[0] = 1
			lease := s.tcpip.Lease()
			if config[1] == 1 && lease.Addr.IsValid() {
				config[1] = 2
			}
			for i, which := range [...]byte{1, 3, 4, 5, 6} {
				if ip, _ := networkIPInfo(lease, which); ip.Is4() {
					octets := ip.As4()
					copy(config[8+i*4:], octets[:])
				}
			}
		} else {
			config[0] = 2
		}
		return msx.BufferedOK, config[:]
	}
	if p.frames != nil {
		return p.raw(op, data)
	}
	switch op {
	case portNetTCPConnect, portNetTCPListen, portNetUDPOpen:
		return p.open(op, data)
	case portNetTCPClose, portNetTCPShutdown, portNetTCPState, portNetTCPSend, portNetTCPReceive, portNetTCPDisconnect:
		return p.stream(op, data)
	case portNetUDPClose, portNetUDPStatus, portNetUDPSend, portNetUDPReceive, portNetUDPDiscard:
		return p.datagram(op, data)
	case portNetDNSStart, portNetDNSResult:
		return p.resolve(op, data)
	}
	return msx.BufferedUnsupported, nil
}

func (p *networkChannel) open(op byte, data []byte) (byte, []byte) {
	length := 2
	if op == portNetTCPConnect {
		length = 8
	}
	if len(data) != length {
		return msx.BufferedInvalid, nil
	}
	s := p.service
	if !s.port.LinkUp() || !s.tcpip.Lease().Addr.IsValid() {
		return msx.BufferedUnavailable, nil
	}
	table := &p.tcp
	if op == portNetUDPOpen {
		table = &p.udp
	}
	number, slot := availableNetworkSocket(table)
	if slot == nil {
		return msx.BufferedNoSpace, nil
	}
	local := binary.LittleEndian.Uint16(data)
	var socket *ethernet.VirtualSocket
	var err ethernet.SocketError
	switch op {
	case portNetUDPOpen:
		socket, err = s.tcpip.OpenUDP(local)
	case portNetTCPListen:
		socket, err = s.tcpip.OpenTCP(local, netip.AddrPort{}, true)
	case portNetTCPConnect:
		remote := bufferedPeer(data[2:])
		if remote.Addr().IsUnspecified() || remote.Port() == 0 {
			return msx.BufferedInvalid, nil
		}
		socket, err = s.tcpip.OpenTCP(local, remote, false)
	}
	if err != ethernet.SocketOK {
		return bufferedSocketStatus(err), nil
	}
	*slot = networkSocket{VirtualSocket: socket}
	return msx.BufferedOK, binary.LittleEndian.AppendUint16([]byte{number}, socket.LocalPort())
}

func (p *networkChannel) stream(op byte, data []byte) (byte, []byte) {
	if len(data) < 1 {
		return msx.BufferedInvalid, nil
	}
	slot := lookupNetworkSocket(&p.tcp, data[0])
	if slot == nil || slot.VirtualSocket == nil {
		return msx.BufferedNotFound, nil
	}
	switch op {
	case portNetTCPSend:
		return bufferedSocketStatus(slot.SendTCP(data[1:])), nil
	case portNetTCPReceive:
		if len(data) != 3 {
			return msx.BufferedInvalid, nil
		}
		limit := min(int(binary.LittleEndian.Uint16(data[1:])), msx.BufferedIOCapacity)
		buf := make([]byte, limit)
		return msx.BufferedOK, buf[:slot.ReadTCP(buf)]
	}
	if len(data) != 1 {
		return msx.BufferedInvalid, nil
	}
	switch op {
	case portNetTCPClose:
		slot.abort(0)
	case portNetTCPShutdown:
		slot.CloseWrite()
	case portNetTCPDisconnect:
		slot.Close()
		*slot = networkSocket{}
	case portNetTCPState:
		state, reason := slot.TCPStatus()
		reply := appendBufferedPeer([]byte{byte(state), reason}, slot.Peer())
		reply = binary.LittleEndian.AppendUint16(reply, uint16(min(slot.Readable(), 65535)))
		reply = binary.LittleEndian.AppendUint16(reply, uint16(min(slot.Writable(), 65535)))
		return msx.BufferedOK, reply
	}
	return msx.BufferedOK, nil
}

func (p *networkChannel) datagram(op byte, data []byte) (byte, []byte) {
	if len(data) < 1 {
		return msx.BufferedInvalid, nil
	}
	slot := lookupNetworkSocket(&p.udp, data[0])
	if slot == nil || slot.VirtualSocket == nil {
		return msx.BufferedNotFound, nil
	}
	switch op {
	case portNetUDPClose, portNetUDPStatus, portNetUDPDiscard:
		if len(data) != 1 {
			return msx.BufferedInvalid, nil
		}
		switch op {
		case portNetUDPClose:
			slot.abort(0)
			return msx.BufferedOK, nil
		case portNetUDPDiscard:
			if _, ok := slot.ReadUDP(); !ok {
				return msx.BufferedNoData, nil
			}
			return msx.BufferedOK, nil
		}
		datagram, ok := slot.PeekUDP()
		if !ok {
			return msx.BufferedNoData, nil
		}
		count, _ := slot.PendingUDP()
		return msx.BufferedOK, append(binary.LittleEndian.AppendUint16(appendBufferedPeer(nil, datagram.Source), uint16(len(datagram.Data))), byte(count))
	case portNetUDPSend:
		if len(data) < 7 || len(data)-7 > ethernet.VirtualDatagramSize {
			return msx.BufferedInvalid, nil
		}
		peer := bufferedPeer(data[1:])
		if peer.Addr().IsUnspecified() || peer.Port() == 0 {
			return msx.BufferedInvalid, nil
		}
		return bufferedSocketStatus(slot.SendUDP(data[7:], peer)), nil
	case portNetUDPReceive:
		if len(data) != 3 {
			return msx.BufferedInvalid, nil
		}
		datagram, ok := slot.PeekUDP()
		if !ok {
			return msx.BufferedNoData, nil
		}
		if len(datagram.Data) > int(binary.LittleEndian.Uint16(data[1:])) {
			return msx.BufferedNoSpace, binary.LittleEndian.AppendUint16(nil, uint16(len(datagram.Data)))
		}
		slot.ReadUDP()
		return msx.BufferedOK, append(appendBufferedPeer(nil, datagram.Source), datagram.Data...)
	}
	return msx.BufferedUnsupported, nil
}

func (p *networkChannel) resolve(op byte, data []byte) (byte, []byte) {
	s := p.service
	if op == portNetDNSStart {
		if len(data) == 0 || len(data) > 253 || bytes.IndexByte(data, 0) != -1 {
			return msx.BufferedInvalid, nil
		}
		if p.dns.status != 0 {
			return msx.BufferedNoSpace, nil
		}
		name := string(data)
		if ip, err := netip.ParseAddr(name); err == nil && ip.Is4() {
			p.dns = networkDNS{status: 2, answer: dnsAnswer{addr: ip}}
		} else {
			ctx, cancel := context.WithCancel(s.ctx)
			result := make(chan dnsAnswer, 1)
			p.dns = networkDNS{status: 1, cancel: cancel, result: result}
			s.workers.Go(func() {
				addr, err := s.tcpip.Resolve(ctx, name)
				result <- dnsAnswer{addr, err}
			})
		}
		return msx.BufferedOK, nil
	}
	if len(data) != 0 {
		return msx.BufferedInvalid, nil
	}
	select {
	case answer := <-p.dns.result:
		p.dns.cancel()
		p.dns = networkDNS{status: 2, answer: answer}
	default:
	}
	if p.dns.status != 2 {
		return msx.BufferedNoData, nil
	}
	answer := p.dns.answer
	p.dns = networkDNS{}
	if answer.err != 0 || !answer.addr.Is4() {
		return msx.BufferedIOError, []byte{answer.err}
	}
	ip := answer.addr.As4()
	return msx.BufferedOK, ip[:]
}

func (p *networkChannel) raw(op byte, data []byte) (byte, []byte) {
	switch op {
	case portNetFrameSend:
		if len(data) < 14 || len(data) > 1514 {
			return msx.BufferedInvalid, nil
		}
		if !p.service.port.LinkUp() {
			return msx.BufferedUnavailable, nil
		}
		frame := make([]byte, max(len(data), 64))
		copy(frame, data)
		if !p.service.port.SendFrame(frame) {
			return msx.BufferedNoSpace, nil
		}
		return msx.BufferedOK, nil
	case portNetFrameReceive:
		if len(data) != 2 {
			return msx.BufferedInvalid, nil
		}
		if p.frame == nil {
			p.frame = p.frames.Receive()
		}
		if p.frame == nil {
			return msx.BufferedNoData, nil
		}
		if len(p.frame) > int(binary.LittleEndian.Uint16(data)) {
			return msx.BufferedNoSpace, binary.LittleEndian.AppendUint16(nil, uint16(len(p.frame)))
		}
		frame := p.frame
		p.frame = nil
		return msx.BufferedOK, frame
	}
	return msx.BufferedUnsupported, nil
}

func bufferedPeer(p []byte) netip.AddrPort {
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte(p[:4])), binary.LittleEndian.Uint16(p[4:]))
}

func appendBufferedPeer(buf []byte, peer netip.AddrPort) []byte {
	var ip [4]byte
	if peer.Addr().Is4() {
		ip = peer.Addr().As4()
	}
	return binary.LittleEndian.AppendUint16(append(buf, ip[:]...), peer.Port())
}

func bufferedSocketStatus(code ethernet.SocketError) byte {
	switch code {
	case ethernet.SocketOK:
		return msx.BufferedOK
	case ethernet.SocketBufferFull, ethernet.SocketAddressInUse:
		return msx.BufferedNoSpace
	case ethernet.SocketNoRoute, ethernet.SocketUnavailable:
		return msx.BufferedUnavailable
	case ethernet.SocketClosed:
		return msx.BufferedNotFound
	default:
		return msx.BufferedIOError
	}
}
