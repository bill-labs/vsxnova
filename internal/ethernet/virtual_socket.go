package ethernet

import (
	"bytes"
	"math/rand/v2"
	"net/netip"

	"go.one-one.info/network-clients/dhcpv4"

	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/tcp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/udp"
	"github.com/sagernet/gvisor/pkg/waiter"
)

const VirtualDatagramSize = 1472

type VirtualSocket struct {
	ep      tcpip.Endpoint
	packets []Datagram
}

type Datagram struct {
	Data   []byte
	Source netip.AddrPort
}

type TCPState uint8

const (
	TCPClosed TCPState = iota
	TCPListen
	TCPSynSent
	TCPSynReceived
	TCPEstablished
	TCPFinWait1
	TCPFinWait2
	TCPCloseWait
	TCPClosing
	TCPLastAck
	TCPTimeWait
)

type SocketError uint8

const (
	SocketOK SocketError = iota
	SocketAddressInUse
	SocketNoRoute
	SocketUnavailable
	SocketBufferFull
	SocketClosed
)

func socketError(err tcpip.Error) SocketError {
	switch err.(type) {
	case nil, *tcpip.ErrConnectStarted:
		return SocketOK
	case *tcpip.ErrPortInUse:
		return SocketAddressInUse
	case *tcpip.ErrNetworkUnreachable, *tcpip.ErrBadLocalAddress, *tcpip.ErrHostUnreachable:
		return SocketNoRoute
	case *tcpip.ErrWouldBlock, *tcpip.ErrNoBufferSpace:
		return SocketBufferFull
	case *tcpip.ErrClosedForSend, *tcpip.ErrNotConnected:
		return SocketClosed
	default:
		return SocketUnavailable
	}
}

func (v *Virtual) OpenTCP(local uint16, remote netip.AddrPort, listen bool) (*VirtualSocket, SocketError) {
	s, err := v.newSocket(tcp.ProtocolNumber, local)
	if err != SocketOK {
		return nil, err
	}
	if listen {
		err = socketError(s.ep.Listen(1))
	} else {
		err = socketError(s.ep.Connect(socketAddress(remote)))
	}
	if err != SocketOK {
		s.Abort()
		return nil, err
	}
	return s, SocketOK
}

func (v *Virtual) OpenUDP(local uint16) (*VirtualSocket, SocketError) {
	if local == dhcpv4.Port {
		return nil, SocketAddressInUse
	}
	return v.newSocket(udp.ProtocolNumber, local)
}

func (v *Virtual) newSocket(protocol tcpip.TransportProtocolNumber, port uint16) (*VirtualSocket, SocketError) {
	ep, err := v.port.tcpip.stack.NewEndpoint(protocol, ipv4Protocol, new(waiter.Queue))
	if err != nil {
		return nil, socketError(err)
	}
	if protocol == udp.ProtocolNumber {
		ep.SocketOptions().SetBroadcast(true)
	}
	if port == 0xffff {
		for range 64 {
			random := uint16(0x4000 + rand.IntN(0x4000))
			err = ep.Bind(tcpip.FullAddress{NIC: ethernetNIC, Port: random})
			if _, used := err.(*tcpip.ErrPortInUse); !used {
				break
			}
		}
	} else {
		err = ep.Bind(tcpip.FullAddress{NIC: ethernetNIC, Port: port})
	}
	if err != nil {
		ep.Close()
		return nil, socketError(err)
	}
	return &VirtualSocket{ep: ep}, SocketOK
}

func (s *VirtualSocket) LocalPort() uint16 {
	addr, _ := s.ep.GetLocalAddress()
	return addr.Port
}

func (s *VirtualSocket) Peer() netip.AddrPort {
	addr, _ := s.ep.GetRemoteAddress()
	return fromSocketAddress(addr)
}

func fromSocketAddress(addr tcpip.FullAddress) netip.AddrPort {
	if addr.Addr.Len() != 4 {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(netip.AddrFrom4(addr.Addr.As4()), addr.Port)
}

func (s *VirtualSocket) CloseWrite() { _ = s.ep.Shutdown(tcpip.ShutdownWrite) }
func (s *VirtualSocket) Close()      { s.ep.Close() }
func (s *VirtualSocket) Abort()      { s.ep.Abort() }

func (s *VirtualSocket) TCPStatus() (TCPState, byte) {
	status := tcp.EndpointState(s.ep.State())
	if status == tcp.StateListen {
		if accepted, _, err := s.ep.Accept(nil); err == nil {
			s.ep.Close()
			s.ep = accepted
			status = tcp.EndpointState(accepted.State())
		}
	}
	switch status {
	case tcp.StateListen:
		return TCPListen, 0
	case tcp.StateConnecting, tcp.StateSynSent:
		return TCPSynSent, 0
	case tcp.StateSynRecv:
		return TCPSynReceived, 0
	case tcp.StateEstablished:
		return TCPEstablished, 0
	case tcp.StateFinWait1:
		return TCPFinWait1, 0
	case tcp.StateFinWait2:
		return TCPFinWait2, 0
	case tcp.StateCloseWait:
		return TCPCloseWait, 0
	case tcp.StateClosing:
		return TCPClosing, 0
	case tcp.StateLastAck:
		return TCPLastAck, 0
	case tcp.StateTimeWait:
		return TCPTimeWait, 0
	case tcp.StateError:
		err := s.ep.LastError()
		switch err.(type) {
		case *tcpip.ErrConnectionRefused, *tcpip.ErrConnectionReset:
			return TCPClosed, 4
		case *tcpip.ErrTimeout:
			return TCPClosed, 6
		default:
			return TCPClosed, 0
		}
	default:
		return TCPClosed, 0
	}
}

func (s *VirtualSocket) Readable() int {
	n, _ := s.ep.GetSockOptInt(tcpip.ReceiveQueueSizeOption)
	return n
}

func (s *VirtualSocket) Writable() int {
	used, _ := s.ep.GetSockOptInt(tcpip.SendQueueSizeOption)
	return max(0, int(s.ep.SocketOptions().GetSendBufferSize())-used)
}

func (s *VirtualSocket) SendTCP(data []byte) SocketError {
	if len(data) == 0 {
		return SocketOK
	}
	if len(data) > s.Writable() {
		return SocketBufferFull
	}
	n, err := s.ep.Write(bytes.NewReader(data), tcpip.WriteOptions{Atomic: true})
	if err == nil && int(n) != len(data) {
		return SocketClosed
	}
	return socketError(err)
}

func (s *VirtualSocket) ReadTCP(out []byte) int {
	if len(out) == 0 {
		return 0
	}
	w := sliceWriter{data: out}
	_, _ = s.ep.Read(&w, tcpip.ReadOptions{})
	return w.n
}

func (s *VirtualSocket) SendUDP(data []byte, dest netip.AddrPort) SocketError {
	remote := socketAddress(dest)
	_, err := s.ep.Write(bytes.NewReader(data), tcpip.WriteOptions{Atomic: true, To: &remote})
	return socketError(err)
}

func (s *VirtualSocket) PendingUDP() (int, int) {
	if len(s.packets) < 16 {
		var packet [VirtualDatagramSize]byte
		for len(s.packets) < 16 {
			w := sliceWriter{data: packet[:]}
			r, err := s.ep.Read(&w, tcpip.ReadOptions{NeedRemoteAddr: true})
			if err != nil {
				break
			}
			if r.Count == r.Total && r.RemoteAddr.Addr.Len() == 4 {
				s.packets = append(s.packets, Datagram{bytes.Clone(packet[:r.Count]), fromSocketAddress(r.RemoteAddr)})
			}
		}
	}
	if len(s.packets) == 0 {
		return 0, 0
	}
	return len(s.packets), len(s.packets[0].Data)
}

func (s *VirtualSocket) PeekUDP() (Datagram, bool) {
	s.PendingUDP()
	if len(s.packets) == 0 {
		return Datagram{}, false
	}
	return s.packets[0], true
}

func (s *VirtualSocket) ReadUDP() (Datagram, bool) {
	d, ok := s.PeekUDP()
	if !ok {
		return Datagram{}, false
	}
	s.packets[0] = Datagram{}
	s.packets = s.packets[1:]
	return d, true
}
