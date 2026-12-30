//go:build cgo && (linux || darwin) && !android && !ios

package ethernet

import "go.one-one.info/libslirp/src"

const UserNetworkingAvailable = true

func openSlirp(opts UserOptions) (frameLink, error) {
	config := slirp.Config{
		Network: opts.Network, Host: opts.Host, DHCPStart: opts.DHCPStart, DNS: opts.DNS,
		Network6: opts.Network6, Host6: opts.Host6, DNS6: opts.DNS6,
		Restrict: opts.Restrict, Hostname: opts.Hostname, Domain: opts.Domain, DNSSearch: opts.DNSSearch,
		TFTP: opts.TFTP, TFTPName: opts.TFTPName, Bootfile: opts.Bootfile,
	}
	for _, rule := range opts.HostForwards {
		config.HostForwards = append(config.HostForwards, slirp.HostForward(rule))
	}
	return slirp.OpenWithConfig(config)
}
