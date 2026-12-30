package ethernet

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"

	"go.one-one.info/network-clients/dhcpv4"
	"go.one-one.info/network-clients/dnswire"
	"github.com/miekg/dns"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/adapters/gonet"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
)

const (
	ipv4Protocol   = header.IPv4ProtocolNumber
	ethernetHeader = header.EthernetMinimumSize
)

type Virtual struct {
	port   *Port
	link   *dhcpLink
	dhcp   *dhcpv4.Service
	asking *dhcpv4.Asking
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	lease  dhcpv4.Lease
	closed bool
}

// OpenVirtual configures the existing gVisor NIC using DHCP on its Ethernet port.
func OpenVirtual(port *Port, mac [6]byte) (*Virtual, error) {
	ctx, cancel := context.WithCancel(context.Background())
	v := &Virtual{port: port, cancel: cancel, done: make(chan struct{})}
	v.link = &dhcpLink{port: port, mac: mac, watches: make(map[*arpWatch]struct{})}
	var err error
	if v.dhcp, err = dhcpv4.Open(v.link, dhcpv4.Config{}); err != nil {
		cancel()
		return nil, err
	}
	if v.asking, err = v.dhcp.Ask(dhcpv4.Request{On: v.link, Hardware: mac, Party: v}); err != nil {
		v.dhcp.Release()
		cancel()
		return nil, err
	}
	replies := make(chan EchoReply, 16)
	port.tcpip.echoReplies.Store(&replies)
	go v.receive(ctx)
	return v, nil
}

func (v *Virtual) receive(ctx context.Context) {
	defer close(v.done)
	for {
		select {
		case <-ctx.Done():
			return
		case <-v.port.done:
			v.Lost(dhcpv4.Moved)
			return
		case frame := <-v.port.input:
			v.link.receive(frame)
		}
	}
}

func (v *Virtual) Close() error {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return nil
	}
	v.closed = true
	v.mu.Unlock()
	v.port.tcpip.echoReplies.Store(nil)
	v.asking.End(true)
	v.dhcp.Release()
	v.cancel()
	<-v.done
	return nil
}

func (v *Virtual) Given(lease dhcpv4.Lease) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return
	}
	nic := v.port.tcpip.stack
	_ = nic.SetNICAddress(ethernetNIC, tcpip.LinkAddress(string(v.link.mac[:])))
	if v.lease.Addr.IsValid() && (v.lease.Addr != lease.Addr || v.lease.Bits != lease.Bits) {
		_ = nic.RemoveAddress(ethernetNIC, tcpip.AddrFrom4(v.lease.Addr.As4()))
	}
	if v.lease.Addr != lease.Addr || v.lease.Bits != lease.Bits {
		if err := nic.AddProtocolAddress(ethernetNIC, tcpip.ProtocolAddress{
			Protocol:          ipv4Protocol,
			AddressWithPrefix: tcpip.AddressWithPrefix{Address: tcpip.AddrFrom4(lease.Addr.As4()), PrefixLen: lease.Bits},
		}, stack.AddressProperties{}); err != nil {
			v.lease = dhcpv4.Lease{}
			nic.SetRouteTable(nil)
			return
		}
	}
	prefix := netip.PrefixFrom(lease.Addr, lease.Bits).Masked()
	routes := make([]tcpip.Route, 0, 3+len(lease.Routes))
	for _, route := range lease.Routes {
		routes = append(routes, virtualRoute(route.To, route.Router))
	}
	routes = append(routes, virtualRoute(prefix, netip.Addr{}),
		tcpip.Route{Destination: header.IPv4Broadcast.WithPrefix().Subnet(), NIC: ethernetNIC})
	if len(lease.Routers) != 0 {
		routes = append(routes, tcpip.Route{Destination: header.IPv4EmptySubnet,
			Gateway: tcpip.AddrFrom4(lease.Routers[0].As4()), NIC: ethernetNIC})
	}
	nic.SetRouteTable(routes)
	v.port.configured.Store(true)
	v.lease = lease
}

func virtualRoute(prefix netip.Prefix, gateway netip.Addr) tcpip.Route {
	route := tcpip.Route{
		Destination: tcpip.AddressWithPrefix{Address: tcpip.AddrFrom4(prefix.Addr().As4()), PrefixLen: prefix.Bits()}.Subnet(),
		NIC:         ethernetNIC,
	}
	if gateway.Is4() && !gateway.IsUnspecified() {
		route.Gateway = tcpip.AddrFrom4(gateway.As4())
	}
	return route
}

func (v *Virtual) Lost(dhcpv4.Why) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.lease.Addr.IsValid() && !v.closed {
		_ = v.port.tcpip.stack.RemoveAddress(ethernetNIC, tcpip.AddrFrom4(v.lease.Addr.As4()))
		v.port.tcpip.stack.SetRouteTable(nil)
		v.lease = dhcpv4.Lease{}
	}
}

func (*Virtual) Unanswered()            {}
func (*Virtual) IPv6Only(time.Duration) {}
func (*Virtual) Reached(dhcpv4.Reach)   {}
func (*Virtual) InUse(dhcpv4.Conflict)  {}

func (v *Virtual) Lease() dhcpv4.Lease {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.lease
}

func (v *Virtual) Resolve(ctx context.Context, name string) (netip.Addr, byte) {
	if _, ok := dns.IsDomainName(name); !ok {
		return netip.Addr{}, 1
	}
	q := new(dns.Msg).SetQuestion(dns.Fqdn(name), dns.TypeA)
	failure := byte(16) // No reply from a DNS server.
	for _, server := range v.Lease().Resolvers {
		resolver, err := dnswire.New(dnswire.Config{
			Server: server, Transport: dnswire.UDPTCP, Timeout: 4 * time.Second,
		})
		if err != nil {
			continue
		}
		r, err := resolver.Exchange(ctx, virtualDNSPath{v.port.tcpip.stack}, q)
		if err != nil {
			continue
		}
		if r.Rcode != dns.RcodeSuccess {
			failure = byte(r.Rcode)
			if r.Rcode == dns.RcodeNameError {
				break
			}
			continue
		}
		if addr := dnsIPv4Answer(q.Question[0].Name, r.Answer); addr.IsValid() {
			return addr, 0
		}
		return netip.Addr{}, 20
	}
	return netip.Addr{}, failure
}

func dnsIPv4Answer(name string, answers []dns.RR) netip.Addr {
	name = dns.CanonicalName(name)
	for range len(answers) {
		next := ""
		for _, rr := range answers {
			h := rr.Header()
			if h.Class != dns.ClassINET || dns.CanonicalName(h.Name) != name {
				continue
			}
			switch value := rr.(type) {
			case *dns.A:
				if addr, ok := netip.AddrFromSlice(value.A); ok && addr.Unmap().Is4() {
					return addr.Unmap()
				}
			case *dns.CNAME:
				next = dns.CanonicalName(value.Target)
			}
		}
		if next == "" || next == name {
			break
		}
		name = next
	}
	return netip.Addr{}
}

type virtualDNSPath struct{ stack *stack.Stack }

func (p virtualDNSPath) Datagram(_ context.Context, dest netip.AddrPort) (dnswire.DatagramConn, error) {
	remote := socketAddress(dest)
	return gonet.DialUDP(p.stack, nil, &remote, ipv4Protocol)
}

func (p virtualDNSPath) Stream(ctx context.Context, dest netip.AddrPort) (net.Conn, error) {
	return gonet.DialContextTCP(ctx, p.stack, socketAddress(dest), ipv4Protocol)
}
