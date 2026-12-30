package ethernet

import (
	"github.com/sagernet/gvisor/pkg/tcpip/checksum"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/icmp"
)

// SagerNet delivers echo requests to a transport handler. The W5100 answers
// valid unicast requests in hardware unless the guest sets MR.PB.
func (s *netstack) replyToPing(id stack.TransportEndpointID, packet *stack.PacketBuffer) bool {
	request := header.ICMPv4(packet.TransportHeader().Slice())
	if len(request) >= header.ICMPv4MinimumSize && request.Type() == header.ICMPv4EchoReply {
		return s.receiveEcho(id, packet, request)
	}
	if len(request) < header.ICMPv4MinimumSize || request.Type() != header.ICMPv4Echo {
		return false
	}
	if s.pingBlocked.Load() || request.Code() != 0 || packet.NetworkPacketInfo.LocalAddressBroadcast ||
		header.IsV4MulticastAddress(id.LocalAddress) || id.LocalAddress == header.IPv4Any ||
		checksum.Checksum(request, packet.Data().Checksum()) != 0xffff {
		return true
	}
	route, err := s.stack.FindRoute(packet.NICID, id.LocalAddress, id.RemoteAddress, ipv4.ProtocolNumber, false)
	if err != nil {
		return true
	}
	defer route.Release()
	reply := stack.NewPacketBuffer(stack.PacketBufferOptions{
		ReserveHeaderBytes: int(route.MaxHeaderLength()) + len(request),
		Payload:            packet.Data().ToBuffer(),
	})
	defer reply.DecRef()
	message := header.ICMPv4(reply.TransportHeader().Push(len(request)))
	copy(message, request)
	message.SetType(header.ICMPv4EchoReply)
	message.SetChecksum(0)
	message.SetChecksum(^checksum.Checksum(message, reply.Data().Checksum()))
	_ = route.WritePacket(stack.NetworkHeaderParams{Protocol: icmp.ProtocolNumber4, TTL: route.DefaultTTL()}, reply)
	return true
}
