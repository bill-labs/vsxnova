package ethernet

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/link/channel"
	"github.com/sagernet/gvisor/pkg/tcpip/link/ethernet"
	"github.com/sagernet/gvisor/pkg/tcpip/network/arp"
	"github.com/sagernet/gvisor/pkg/tcpip/network/ipv4"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/icmp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/raw"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/tcp"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/udp"
	"github.com/sagernet/gvisor/pkg/waiter"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const ethernetNIC = 1

// Packet ownership and Close/Wait ordering follow the VIE Ethernet stack's
// stack/link.go and stack/stack.go. This NIC carries complete Ethernet frames.
type netstack struct {
	stack       *stack.Stack
	link        *channel.Endpoint
	config      msx.W5100NetworkConfig
	configured  bool
	pingBlocked atomic.Bool
	echoReplies atomic.Pointer[chan EchoReply]
	tcpSend     sync.Map // local uint16 port to *tcpSendProgress
}

func newNetstack() (*netstack, error) {
	n := new(netstack)
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocolProbe(n.acknowledge), udp.NewProtocol, icmp.NewProtocol4},
	})
	link := channel.New(64, 1500, "")
	if err := s.CreateNIC(ethernetNIC, ethernet.New(link)); err != nil {
		link.Close()
		s.Close()
		s.Wait()
		return nil, localize.Errorf("msx: create Ethernet NIC: %s", err.String())
	}
	n.stack, n.link = s, link
	s.SetTransportProtocolHandler(icmp.ProtocolNumber4, n.replyToPing)
	return n, nil
}

func (s *netstack) inject(frame []byte) {
	// The host's receive buffer is borrowed and reused on the next read.
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(frame)})
	s.link.InjectInbound(0, pkt)
	pkt.DecRef()
}

func (s *netstack) transmit(ctx context.Context, send func([]byte) bool) {
	for pkt := s.link.ReadContext(ctx); pkt != nil; pkt = s.link.ReadContext(ctx) {
		view := pkt.ToView()
		frame := append([]byte(nil), view.AsSlice()...)
		view.Release()
		pkt.DecRef()
		if len(frame) < 60 {
			frame = append(frame, make([]byte, 60-len(frame))...)
		}
		s.recordInitialSequence(frame)
		send(frame)
	}
}

func (s *netstack) close() {
	s.stack.RemoveNIC(ethernetNIC)
	s.link.Close()
	s.stack.Close()
	s.stack.Wait()
}

func (s *netstack) configure(cfg msx.W5100NetworkConfig) {
	s.pingBlocked.Store(cfg.PingBlocked)
	cfg.PingBlocked = false
	if s.configured && cfg == s.config {
		return
	}
	if !s.configured || cfg.MAC != s.config.MAC {
		s.stack.SetNICAddress(ethernetNIC, tcpip.LinkAddress(string(cfg.MAC[:])))
	}
	prefix, _ := net.IPMask(cfg.Mask[:]).Size()
	addr := tcpip.AddrFrom4(cfg.IP)
	if !s.configured || cfg.IP != s.config.IP || cfg.Mask != s.config.Mask {
		if s.configured {
			s.stack.RemoveAddress(ethernetNIC, tcpip.AddrFrom4(s.config.IP))
		}
		s.stack.AddProtocolAddress(ethernetNIC, tcpip.ProtocolAddress{
			Protocol:          ipv4.ProtocolNumber,
			AddressWithPrefix: tcpip.AddressWithPrefix{Address: addr, PrefixLen: prefix},
		}, stack.AddressProperties{})
	}
	routes := []tcpip.Route{
		{Destination: header.IPv4Broadcast.WithPrefix().Subnet(), NIC: ethernetNIC},
	}
	if cfg.IP != [4]byte{} {
		routes = append(routes, tcpip.Route{Destination: tcpip.AddressWithPrefix{Address: addr, PrefixLen: prefix}.Subnet(), NIC: ethernetNIC})
	}
	if cfg.Gateway != [4]byte{} {
		routes = append(routes, tcpip.Route{Destination: header.IPv4EmptySubnet, Gateway: tcpip.AddrFrom4(cfg.Gateway), NIC: ethernetNIC})
	}
	s.stack.SetRouteTable(routes)
	s.config, s.configured = cfg, true
}

func (s *netstack) open(cfg msx.W5100SocketConfig) msx.W5100Socket {
	var ep tcpip.Endpoint
	var err tcpip.Error
	wq := new(waiter.Queue)
	switch cfg.Mode {
	case 1:
		ep, err = s.stack.NewEndpoint(tcp.ProtocolNumber, ipv4.ProtocolNumber, wq)
	case 2:
		ep, err = s.stack.NewEndpoint(udp.ProtocolNumber, ipv4.ProtocolNumber, wq)
	case 3:
		ep, err = raw.NewEndpoint(s.stack, ipv4.ProtocolNumber, tcpip.TransportProtocolNumber(cfg.Protocol), wq)
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	ep.SocketOptions().SetBroadcast(true)
	ep.SocketOptions().SetReceiveBufferSize(int64(cfg.RXCapacity), true)
	if cfg.Mode == 2 {
		// Several W5100 sockets can listen on the same multicast port.
		ep.SocketOptions().SetReuseAddress(true)
		ep.SocketOptions().SetReceivePacketInfo(true)
	}
	if cfg.Mode == 3 {
		// In SagerNet an unbound raw endpoint filters by the remote
		// address. A wildcard bind receives from every peer on this NIC.
		cfg.Port = 0
	}
	if err := ep.Bind(tcpip.FullAddress{NIC: ethernetNIC, Port: cfg.Port}); err != nil {
		ep.Close()
		return nil
	}
	socket := &offloadSocket{ep: ep, mode: cfg.Mode, rxCapacity: cfg.RXCapacity}
	if cfg.Multicast.IsValid() && !socket.joinGroup(s.stack, cfg.Multicast, cfg.Port) {
		socket.Close()
		return nil
	}
	if cfg.Mode == 1 {
		local, err := ep.GetLocalAddress()
		if err != nil {
			ep.Close()
			return nil
		}
		socket.sendProgress = new(tcpSendProgress)
		s.tcpSend.Store(local.Port, socket.sendProgress)
		socket.removeProgress = func() {
			s.tcpSend.CompareAndDelete(local.Port, socket.sendProgress)
		}
	}
	return socket
}

type offloadSocket struct {
	ep             tcpip.Endpoint
	group          tcpip.Address
	groupReceiver  tcpip.Endpoint
	mode           byte
	rxCapacity     int
	tos, ttl       byte
	sendProgress   *tcpSendProgress
	removeProgress func()
	submitted      uint32 // emulation lane only, modulo TCP sequence space
}

func (s *offloadSocket) joinGroup(st *stack.Stack, group netip.AddrPort, localPort uint16) bool {
	addr := socketAddress(group)
	ep := s.ep
	if group.Port() != localPort {
		// Sn_PORT still handles unicast and outgoing traffic. Only the
		// multicast receiver is bound to the group port in Sn_DPORT.
		var err tcpip.Error
		ep, err = st.NewEndpoint(udp.ProtocolNumber, ipv4.ProtocolNumber, new(waiter.Queue))
		if err != nil {
			return false
		}
		s.groupReceiver = ep
		ep.SocketOptions().SetReuseAddress(true)
		ep.SocketOptions().SetReceiveBufferSize(int64(s.rxCapacity), true)
		if ep.Bind(addr) != nil {
			return false
		}
	} else {
		s.group = addr.Addr
	}
	// Endpoint ownership gives the NIC one membership per socket, released
	// on Close even when other sockets still subscribe to the same group.
	return ep.SetSockOpt(&tcpip.AddMembershipOption{NIC: ethernetNIC, MulticastAddr: addr.Addr}) == nil
}

func socketAddress(addr netip.AddrPort) tcpip.FullAddress {
	return tcpip.FullAddress{NIC: ethernetNIC, Addr: tcpip.AddrFrom4(addr.Addr().As4()), Port: addr.Port()}
}

func (s *offloadSocket) Connect(addr netip.AddrPort) bool {
	switch s.ep.Connect(socketAddress(addr)).(type) {
	case nil, *tcpip.ErrConnectStarted, *tcpip.ErrAlreadyConnecting:
		return true
	}
	return false
}

func (s *offloadSocket) Listen() bool { return s.ep.Listen(1) == nil }

func (s *offloadSocket) Disconnect() { _ = s.ep.Shutdown(tcpip.ShutdownWrite) }

func (s *offloadSocket) Close() {
	if s.removeProgress != nil {
		s.removeProgress()
	}
	if s.groupReceiver != nil {
		s.groupReceiver.Close()
	}
	s.ep.Abort()
}

func (s *offloadSocket) State() byte {
	switch s.mode {
	case 2:
		return 0x22
	case 3:
		return 0x32
	}
	status := tcp.EndpointState(s.ep.State())
	if status == tcp.StateListen {
		ep, _, err := s.ep.Accept(nil)
		if err != nil {
			return 0x14
		}
		s.ep.Close()
		s.ep = ep
		s.ep.SocketOptions().SetReceiveBufferSize(int64(s.rxCapacity), true)
		status = tcp.EndpointState(s.ep.State())
	}
	switch status {
	case tcp.StateInitial, tcp.StateBound:
		return 0x13
	case tcp.StateConnecting, tcp.StateSynSent:
		return 0x15
	case tcp.StateSynRecv:
		return 0x16
	case tcp.StateEstablished:
		return 0x17
	case tcp.StateFinWait1:
		return 0x18
	case tcp.StateFinWait2:
		return 0x19
	case tcp.StateClosing:
		return 0x1a
	case tcp.StateTimeWait:
		return 0x1b
	case tcp.StateCloseWait:
		return 0x1c
	case tcp.StateLastAck:
		return 0x1d
	default:
		return 0
	}
}

func (s *offloadSocket) Peer() netip.AddrPort {
	addr, err := s.ep.GetRemoteAddress()
	if err != nil || addr.Addr.Len() != 4 {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(netip.AddrFrom4(addr.Addr.As4()), addr.Port)
}

func (s *offloadSocket) Send(data []byte, addr netip.AddrPort, tos, ttl byte) (int, bool) {
	opts := tcpip.WriteOptions{Atomic: s.mode != 1}
	if s.mode != 1 {
		to := socketAddress(addr)
		opts.To = &to
	}
	if s.tos != tos {
		_ = s.ep.SetSockOptInt(tcpip.IPv4TOSOption, int(tos))
		s.tos = tos
	}
	if s.ttl != ttl {
		_ = s.ep.SetSockOptInt(tcpip.IPv4TTLOption, int(ttl))
		s.ttl = ttl
	}
	n, err := s.ep.Write(bytes.NewReader(data), opts)
	s.submitted += uint32(n)
	switch err.(type) {
	case nil, *tcpip.ErrWouldBlock:
		return int(n), true
	}
	return 0, false
}

func (s *offloadSocket) SendComplete() bool {
	if s.sendProgress == nil {
		return true
	}
	progress := s.sendProgress
	progress.mu.Lock()
	defer progress.mu.Unlock()
	if !progress.started {
		return s.submitted == 0
	}
	return int32(progress.ack-progress.firstSeq-s.submitted) >= 0
}

// sliceWriter bounds TCP reads to the remaining guest RX capacity. Datagram
// reads also report the original length so truncated packets can be dropped.
type sliceWriter struct {
	data []byte
	n    int
}

func (w *sliceWriter) Write(p []byte) (int, error) {
	n := copy(w.data[w.n:], p)
	w.n += n
	if n != len(p) {
		return n, io.ErrShortWrite
	}
	return n, nil
}

func (s *offloadSocket) Receive(data []byte) (int, netip.AddrPort, bool) {
	var from netip.AddrPort
	w := sliceWriter{data: data}
	result, err := s.ep.Read(&w, tcpip.ReadOptions{NeedRemoteAddr: s.mode != 1})
	if err != nil && s.groupReceiver != nil {
		result, err = s.groupReceiver.Read(&w, tcpip.ReadOptions{NeedRemoteAddr: true})
	}
	if err != nil {
		return 0, from, false
	}
	if s.mode == 1 {
		return w.n, from, w.n != 0
	}
	// NIC membership is shared. A wildcard UDP endpoint must only accept
	// multicast for the group selected by its own OPEN.
	dst := result.ControlMessages.PacketInfo.DestinationAddr
	if s.mode == 2 && header.IsV4MulticastAddress(dst) && dst != s.group {
		return 0, from, false
	}
	if result.Total != w.n || result.RemoteAddr.Addr.Len() != 4 {
		return 0, from, false
	}
	from = netip.AddrPortFrom(netip.AddrFrom4(result.RemoteAddr.Addr.As4()), result.RemoteAddr.Port)
	if s.mode == 3 {
		if w.n < header.IPv4MinimumSize {
			return 0, from, false
		}
		n := int(header.IPv4(data[:w.n]).HeaderLength())
		if n < header.IPv4MinimumSize || n > w.n {
			return 0, from, false
		}
		w.n = copy(data, data[n:w.n])
	}
	return w.n, from, true
}
