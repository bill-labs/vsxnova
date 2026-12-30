package ethernet

import (
	"net/netip"

	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/checksum"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
)

type EchoReply struct {
	Source             netip.Addr
	TTL                byte
	ID, Sequence, Size uint16
}

func (s *netstack) receiveEcho(id stack.TransportEndpointID, packet *stack.PacketBuffer, h header.ICMPv4) bool {
	q := s.echoReplies.Load()
	if q == nil || h.Code() != 0 || id.RemoteAddress.Len() != 4 ||
		checksum.Checksum(h, packet.Data().Checksum()) != 0xffff {
		return false
	}
	ip := header.IPv4(packet.NetworkHeader().Slice())
	echo := EchoReply{Source: netip.AddrFrom4(id.RemoteAddress.As4()), TTL: ip.TTL(),
		ID: h.Ident(), Sequence: h.Sequence(), Size: uint16(packet.Data().Size())}
	select {
	case *q <- echo:
	default:
	}
	return true
}

func (v *Virtual) SendEcho(dest netip.Addr, ttl byte, id, sequence, size uint16) bool {
	if !dest.Is4() || dest.IsUnspecified() || size > VirtualDatagramSize || !v.Lease().Addr.IsValid() {
		return false
	}
	route, err := v.port.tcpip.stack.FindRoute(ethernetNIC, tcpip.Address{}, tcpip.AddrFrom4(dest.As4()), ipv4Protocol, false)
	if err != nil {
		return false
	}
	defer route.Release()
	if ttl == 0 {
		ttl = route.DefaultTTL()
	}
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte(i)
	}
	packet := stack.NewPacketBuffer(stack.PacketBufferOptions{
		ReserveHeaderBytes: int(route.MaxHeaderLength()) + header.ICMPv4MinimumSize,
		Payload:            buffer.MakeWithData(payload),
	})
	defer packet.DecRef()
	message := header.ICMPv4(packet.TransportHeader().Push(header.ICMPv4MinimumSize))
	message.SetType(header.ICMPv4Echo)
	message.SetIdent(id)
	message.SetSequence(sequence)
	message.SetChecksum(^checksum.Checksum(message, packet.Data().Checksum()))
	return route.WritePacket(stack.NetworkHeaderParams{Protocol: header.ICMPv4ProtocolNumber, TTL: ttl}, packet) == nil
}

func (v *Virtual) ReadEcho() (EchoReply, bool) {
	if q := v.port.tcpip.echoReplies.Load(); q != nil {
		select {
		case echo := <-*q:
			return echo, true
		default:
		}
	}
	return EchoReply{}, false
}

func (v *Virtual) PingReply() bool      { return !v.port.tcpip.pingBlocked.Load() }
func (v *Virtual) SetPingReply(on bool) { v.port.tcpip.pingBlocked.Store(!on) }
