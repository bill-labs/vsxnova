package ethernet

import "net/netip"

type TapOptions struct {
	Interface, Script, DownScript string
	Bridge, Helper                string
	FD                            *int
}

type VDEOptions struct {
	Socket, Group string
	Port, Mode    int
}

type UserOptions struct {
	Network                  netip.Prefix
	Host, DHCPStart, DNS     netip.Addr
	Network6                 netip.Prefix
	Host6, DNS6              netip.Addr
	Restrict                 bool
	Hostname, Domain         string
	DNSSearch                []string
	TFTP, TFTPName, Bootfile string
	HostForwards             []HostForward
}

type HostForward struct {
	UDP         bool
	Host, Guest netip.AddrPort
}

func DefaultUserOptions() UserOptions {
	return UserOptions{
		Network:   netip.MustParsePrefix("10.0.2.0/24"),
		Host:      netip.MustParseAddr("10.0.2.2"),
		DHCPStart: netip.MustParseAddr("10.0.2.15"),
		DNS:       netip.MustParseAddr("10.0.2.3"),
		Network6:  netip.MustParsePrefix("fec0::/64"),
		Host6:     netip.MustParseAddr("fec0::2"),
		DNS6:      netip.MustParseAddr("fec0::3"),
	}
}
