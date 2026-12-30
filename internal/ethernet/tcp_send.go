package ethernet

import (
	"sync"

	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/tcp"
)

// Netstack writes accept bytes before the peer acknowledges them. Record the
// first payload sequence before it reaches the wire, then observe cumulative
// ACKs after Netstack has validated and applied them. The W5100 can thereby
// keep its TX ring occupied until the peer acknowledges the entire SEND.
type tcpSendProgress struct {
	mu       sync.Mutex
	id       tcp.TCPEndpointID
	started  bool
	firstSeq uint32
	ack      uint32
}

func (s *netstack) recordInitialSequence(frame []byte) {
	network := frame[header.EthernetMinimumSize:]
	if len(network) < header.IPv4MinimumSize+header.TCPMinimumSize ||
		header.Ethernet(frame).Type() != header.IPv4ProtocolNumber {
		return
	}
	ip := header.IPv4(network)
	if ip.TransportProtocol() != tcp.ProtocolNumber {
		return
	}
	hlen, total := int(ip.HeaderLength()), int(ip.TotalLength())
	if hlen < header.IPv4MinimumSize || total > len(network) || hlen+header.TCPMinimumSize >= total {
		return
	}
	segment := header.TCP(network[hlen:total])
	if int(segment.DataOffset()) >= len(segment) {
		return
	}
	port := segment.SourcePort()
	value, ok := s.tcpSend.Load(port)
	if !ok {
		return
	}
	progress := value.(*tcpSendProgress)
	progress.mu.Lock()
	defer progress.mu.Unlock()
	if !progress.started {
		progress.id = tcp.TCPEndpointID{LocalPort: port, LocalAddress: ip.SourceAddress(),
			RemotePort: segment.DestinationPort(), RemoteAddress: ip.DestinationAddress()}
		progress.started = true
		progress.firstSeq = segment.SequenceNumber()
		progress.ack = progress.firstSeq
	}
}

func (s *netstack) acknowledge(state *tcp.TCPEndpointState) {
	value, ok := s.tcpSend.Load(state.ID.LocalPort)
	if !ok {
		return
	}
	progress := value.(*tcpSendProgress)
	progress.mu.Lock()
	defer progress.mu.Unlock()
	if progress.started && progress.id == state.ID {
		ack := uint32(state.Sender.SndUna)
		if int32(ack-progress.ack) > 0 {
			progress.ack = ack
		}
	}
}
