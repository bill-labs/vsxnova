package ethernet

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"sync"

	"go.one-one.info/network-clients/dhcpv4"
	"github.com/sagernet/gvisor/pkg/tcpip"
	"github.com/sagernet/gvisor/pkg/tcpip/checksum"
	"github.com/sagernet/gvisor/pkg/tcpip/header"
	"github.com/sagernet/gvisor/pkg/tcpip/transport/udp"
	"github.com/sagernet/gvisor/pkg/waiter"
	"go.one-one.info/vsxnova/internal/localize"
)

const virtualLinkID = 1

var ethernetBroadcast = [6]byte{255, 255, 255, 255, 255, 255}

type dhcpLink struct {
	port *Port
	mac  [6]byte

	mu        sync.Mutex
	deliver   func(dhcpv4.Delivery)
	watches   map[*arpWatch]struct{}
	renewal   tcpip.Endpoint
	renewalIP netip.Addr
}

type arpWatch struct {
	link    *dhcpLink
	address netip.Addr
	handler func(dhcpv4.ARPClaim)
}

func (d *dhcpLink) ID() dhcpv4.LinkID { return virtualLinkID }

func (d *dhcpLink) ClaimBeforeAddress(port uint16, deliver func(dhcpv4.Delivery)) (dhcpv4.Binding, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if port != dhcpv4.Port || d.deliver != nil {
		return nil, localize.Errorf("DHCP client port %d is unavailable", port)
	}
	d.deliver = deliver
	return d, nil
}

func (d *dhcpLink) Release() {
	d.mu.Lock()
	d.deliver = nil
	d.closeRenewal()
	d.mu.Unlock()
}

func (d *dhcpLink) closeRenewal() {
	if d.renewal != nil {
		d.renewal.Close()
		d.renewal = nil
	}
}

func (d *dhcpLink) sendUnicast(from netip.Addr, to netip.AddrPort, data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.renewal == nil || d.renewalIP != from {
		d.closeRenewal()
		local := socketAddress(netip.AddrPortFrom(from, dhcpv4.Port))
		conn, err := d.port.tcpip.stack.NewEndpoint(udp.ProtocolNumber, ipv4Protocol, new(waiter.Queue))
		if err != nil {
			return localize.Errorf("DHCP socket: %s", err.String())
		}
		if err := conn.Bind(local); err != nil {
			conn.Close()
			return localize.Errorf("DHCP bind: %s", err.String())
		}
		d.renewal, d.renewalIP = conn, from
	}
	remote := socketAddress(to)
	if _, err := d.renewal.Write(bytes.NewReader(data), tcpip.WriteOptions{To: &remote}); err != nil {
		return localize.Errorf("DHCP unicast: %s", err.String())
	}
	return nil
}

func (d *dhcpLink) SendFromOn(_ dhcpv4.LinkID, from netip.Addr, to netip.AddrPort, data []byte) error {
	if !to.Addr().Is4() || !from.Is4() {
		return localize.Errorf("DHCP requires IPv4 source and destination")
	}
	if to.Addr() != netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return d.sendUnicast(from, to, data)
	}

	// Before a lease exists, DHCP uses a limited broadcast from 0.0.0.0.
	// Use the same Ethernet port as gVisor for this bootstrap traffic.
	const sizes = ethernetHeader + header.IPv4MinimumSize + header.UDPMinimumSize
	frame := make([]byte, sizes+len(data))
	d.ethernetHeader(frame, ethernetBroadcast, uint16(ipv4Protocol))
	ip := header.IPv4(frame[ethernetHeader:])
	ip.Encode(&header.IPv4Fields{
		TotalLength: uint16(len(ip)), TTL: 64, Protocol: uint8(header.UDPProtocolNumber),
		SrcAddr: tcpip.AddrFrom4(from.As4()), DstAddr: header.IPv4Broadcast,
	})
	ip.SetChecksum(^ip.CalculateChecksum())
	udp := header.UDP(ip.Payload())
	udp.Encode(&header.UDPFields{SrcPort: dhcpv4.Port, DstPort: to.Port(), Length: uint16(len(udp))})
	copy(udp.Payload(), data)
	return d.send(frame)
}

func (d *dhcpLink) ethernetHeader(frame []byte, to [6]byte, protocol uint16) {
	copy(frame[:6], to[:])
	copy(frame[6:12], d.mac[:])
	binary.BigEndian.PutUint16(frame[12:], protocol)
}

func (d *dhcpLink) send(frame []byte) error {
	if !d.port.SendFrame(frame) {
		return localize.Errorf("Ethernet send queue is unavailable")
	}
	return nil
}

func (d *dhcpLink) Watch(addr netip.Addr, handler func(dhcpv4.ARPClaim)) (dhcpv4.Watch, error) {
	if !addr.Is4() {
		return nil, localize.Errorf("cannot watch non-IPv4 address %s", addr)
	}
	watch := &arpWatch{link: d, address: addr, handler: handler}
	d.mu.Lock()
	d.watches[watch] = struct{}{}
	d.mu.Unlock()
	return watch, nil
}

func (w *arpWatch) End() {
	w.link.mu.Lock()
	delete(w.link.watches, w)
	w.link.mu.Unlock()
}

func (d *dhcpLink) Probe(addr netip.Addr) error {
	return d.arp(netip.IPv4Unspecified(), addr, ethernetBroadcast)
}

func (d *dhcpLink) Announce(addr netip.Addr) error {
	return d.arp(addr, addr, ethernetBroadcast)
}

func (d *dhcpLink) Neighbour(addr netip.Addr) ([6]byte, bool) {
	entries, _ := d.port.tcpip.stack.Neighbors(ethernetNIC, ipv4Protocol)
	for _, entry := range entries {
		if entry.Addr.Len() == 4 && entry.Addr.As4() == addr.As4() && len(entry.LinkAddr) == 6 {
			return [6]byte([]byte(entry.LinkAddr)), true
		}
	}
	return [6]byte{}, false
}

func (d *dhcpLink) Reach(addr netip.Addr, mac [6]byte) error {
	addresses, _ := d.port.tcpip.stack.GetMainNICAddress(ethernetNIC, ipv4Protocol)
	if addresses.Address.Len() != 4 {
		return localize.Errorf("no IPv4 address for ARP request")
	}
	return d.arp(netip.AddrFrom4(addresses.Address.As4()), addr, mac)
}

func (d *dhcpLink) arp(from, to netip.Addr, mac [6]byte) error {
	frame := make([]byte, 60)
	d.ethernetHeader(frame, mac, uint16(header.ARPProtocolNumber))
	p := frame[ethernetHeader:]
	copy(p, []byte{0, 1, 8, 0, 6, 4, 0, 1})
	copy(p[8:], d.mac[:])
	sender, target := from.As4(), to.As4()
	copy(p[14:], sender[:])
	copy(p[24:], target[:])
	return d.send(frame)
}

func (d *dhcpLink) receive(frame []byte) {
	switch binary.BigEndian.Uint16(frame[12:14]) {
	case uint16(ipv4Protocol):
		d.receiveDHCP(frame[ethernetHeader:])
	case uint16(header.ARPProtocolNumber):
		d.receiveARP(frame[ethernetHeader:])
	}
}

func (d *dhcpLink) receiveDHCP(packet []byte) {
	ip := header.IPv4(packet)
	if len(ip) < header.IPv4MinimumSize || !ip.IsValid(len(ip)) || !ip.IsChecksumValid() ||
		ip.Protocol() != uint8(header.UDPProtocolNumber) || ip.FragmentOffset() != 0 || ip.Flags()&header.IPv4FlagMoreFragments != 0 {
		return
	}
	udp := header.UDP(packet[ip.HeaderLength():ip.TotalLength()])
	if len(udp) < header.UDPMinimumSize || udp.SourcePort() != 67 || udp.DestinationPort() != dhcpv4.Port ||
		int(udp.Length()) > len(udp) || udp.Length() < header.UDPMinimumSize {
		return
	}
	if udp.Checksum() != 0 {
		pseudo := header.PseudoHeaderChecksum(header.UDPProtocolNumber, ip.SourceAddress(), ip.DestinationAddress(), udp.Length())
		if checksum.Checksum(udp[:udp.Length()], pseudo) != 0xffff {
			return
		}
	}
	d.mu.Lock()
	deliver := d.deliver
	d.mu.Unlock()
	if deliver != nil {
		deliver(dhcpv4.Delivery{Link: d.ID(), Payload: udp[header.UDPMinimumSize:udp.Length()]})
	}
}

func (d *dhcpLink) receiveARP(arp []byte) {
	if len(arp) < 28 || binary.BigEndian.Uint16(arp) != 1 || binary.BigEndian.Uint16(arp[2:]) != uint16(ipv4Protocol) ||
		arp[4] != 6 || arp[5] != 4 || arp[6] != 0 || (arp[7] != 1 && arp[7] != 2) {
		return
	}
	mac := [6]byte(arp[8:14])
	if mac == d.mac {
		return
	}
	addr := netip.AddrFrom4([4]byte(arp[14:18]))
	probe := addr.IsUnspecified() && arp[7] == 1
	if probe {
		addr = netip.AddrFrom4([4]byte(arp[24:28]))
	}
	d.mu.Lock()
	var watchers []*arpWatch
	for w := range d.watches {
		if w.address == addr {
			watchers = append(watchers, w)
		}
	}
	d.mu.Unlock()
	for _, w := range watchers {
		w.handler(dhcpv4.ARPClaim{Addr: addr, By: mac, Probe: probe})
	}
}
