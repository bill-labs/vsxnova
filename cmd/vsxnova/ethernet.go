package main

import (
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/ethernet"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

const gr8netAvailable = false

const gr8netFirmwareURL = "https://www.gr8bit.ru/software/firmware/GR8NET/"

var errGR8NetROM = errors.New("GR8NET requires a firmware file (rom=PATH). Download update.bin from " + gr8netFirmwareURL)

type ethernetDevice struct {
	kind, netdev, firmware, rom, mode string
	mac                               *[6]byte
}

func (opts *options) addEthernetDevice(kind string, fields []string) error {
	if opts.ethernet.kind != "" {
		return localize.New("select one Ethernet adapter")
	}
	allowed := []string{"netdev", "mac"}
	switch kind {
	case "denyonet":
		allowed = append(allowed, "firmware")
	case "virtual":
		allowed = append(allowed, "mode")
	case "gr8net":
		if !gr8netAvailable {
			return localize.New("GR8NET is disabled in this release")
		}
		allowed = append(allowed, "rom")
	}
	p, err := namedProperties(fields, allowed...)
	if err != nil {
		return err
	}
	if p["netdev"] == "" {
		return localize.Errorf("%s requires netdev=ID", kind)
	}
	d := ethernetDevice{kind: kind, netdev: p["netdev"], firmware: p["firmware"], rom: p["rom"], mode: p["mode"]}
	switch d.firmware {
	case "", "tcp", "eth":
	default:
		return localize.New("denyonet firmware must be tcp or eth")
	}
	switch d.mode {
	case "", "tcp", "eth":
	default:
		return localize.New("virtual mode must be tcp or eth")
	}
	if p["mac"] != "" {
		mac, err := parseEthernetMAC(p["mac"])
		if err != nil {
			return err
		}
		d.mac = new([6]byte(mac))
	}
	opts.ethernet = d
	return nil
}

func defaultEthernetMAC() [6]byte {
	var mac [6]byte
	rand.Read(mac[:])
	mac[0] = mac[0]&^1 | 2
	return mac
}

func parseEthernetMAC(value string) (net.HardwareAddr, error) {
	mac, err := net.ParseMAC(value)
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || [6]byte(mac) == [6]byte{} {
		return nil, localize.New("mac must be a nonzero unicast Ethernet address")
	}
	return mac, nil
}

func (d ethernetDevice) loadROM(root string, roms *msx.ROMSet) error {
	switch d.kind {
	case "virtual":
		roms.NetworkService = vsx.NetworkServiceROM()
	case "denyonet":
		name := "denyotcp.rom"
		if d.firmware == "eth" {
			name = "denyoeth.rom"
		}
		path := filepath.Join(root, "net", name)
		data, err := readImage(path, 512<<10)
		if err != nil {
			return err
		}
		roms.DenYoNet, err = msx.NewDenYoNetROM(data)
		if err == nil && d.mac != nil {
			roms.DenYoNet, err = roms.DenYoNet.WithMAC(*d.mac)
		}
		if err != nil {
			return localize.Errorf("%s: %w", path, err)
		}
	case "gr8net":
		path := d.rom
		if path == "" {
			return errGR8NetROM
		}
		data, err := readImage(path, 1024<<10)
		if err != nil {
			return err
		}
		roms.GR8Net, err = msx.NewGR8NetROM(data)
		if err != nil {
			return localize.Errorf("%s: %w", path, err)
		}
		if d.mac != nil {
			roms.GR8Net = roms.GR8Net.WithMAC(*d.mac)
		}
	}
	return nil
}

type netdevOpen func() (*ethernet.Port, error)

func (opts *options) addNetdev(value string) error {
	fields := propertyFields(value)
	kind := fields[0]
	allowed := []string{"id"}
	switch kind {
	case "tap":
		allowed = append(allowed, "ifname", "fd", "script", "downscript", "br", "helper")
	case "vde":
		allowed = append(allowed, "sock", "port", "group", "mode")
	case "user":
		allowed = append(allowed, "ipv4", "net", "host", "dhcpstart", "dns", "ipv6", "ipv6-net", "ipv6-host",
			"ipv6-dns", "restrict", "hostname", "domainname", "dnssearch", "tftp", "tftp-server-name", "bootfile", "hostfwd")
	default:
		return localize.Errorf("unsupported -netdev %q; use tap, vde or user", kind)
	}
	p := make(map[string]string)
	var forwards, search []string
	for _, field := range fields[1:] {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			return localize.Errorf("expected a property in key=value form, got %q", field)
		}
		if key == "hostfwd" && kind == "user" {
			forwards = append(forwards, value)
			continue
		}
		if key == "dnssearch" && kind == "user" && value != "" {
			search = append(search, value)
			continue
		}
		if _, exists := p[key]; exists {
			return localize.Errorf("duplicate %s option %q", kind, key)
		}
		if _, err := namedProperties([]string{field}, allowed...); err != nil {
			if !(kind == "tap" && value == "" && (key == "script" || key == "downscript")) {
				return err
			}
		}
		p[key] = value
	}
	id := p["id"]
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return localize.New("-netdev requires id=ID without whitespace")
	}
	if _, exists := opts.netdevs[id]; exists {
		return localize.Errorf("duplicate -netdev id %q", id)
	}
	var open netdevOpen
	switch kind {
	case "tap":
		config, err := tapOptions(p)
		if err != nil {
			return err
		}
		open = func() (*ethernet.Port, error) { return ethernet.OpenTap(config) }
	case "vde":
		config, err := vdeOptions(p)
		if err != nil {
			return err
		}
		open = func() (*ethernet.Port, error) { return ethernet.OpenVDE(config) }
	case "user":
		config, err := userOptions(p, forwards, search)
		if err != nil {
			return err
		}
		open = func() (*ethernet.Port, error) { return ethernet.OpenUser(config) }
	}
	if opts.netdevs == nil {
		opts.netdevs = make(map[string]netdevOpen)
	}
	opts.netdevs[id] = open
	return nil
}

func tapOptions(p map[string]string) (ethernet.TapOptions, error) {
	config := ethernet.TapOptions{Interface: p["ifname"], Script: p["script"], DownScript: p["downscript"], Bridge: p["br"], Helper: p["helper"]}
	if value := p["fd"]; value != "" {
		fd, err := strconv.ParseUint(value, 10, 31)
		if err != nil || fd < 3 || len(p) != 2 {
			return config, localize.New("tap fd requires a descriptor number of at least 3 and only id")
		}
		config.FD = new(int(fd))
		return config, nil
	}
	if config.Bridge != "" || config.Helper != "" {
		if _, set := p["script"]; set || config.Interface != "" {
			return config, localize.New("tap br/helper cannot be combined with ifname or scripts")
		}
		if _, set := p["downscript"]; set {
			return config, localize.New("tap br/helper cannot be combined with ifname or scripts")
		}
		return config, nil
	}
	if _, set := p["script"]; !set {
		config.Script = "/etc/qemu-ifup"
	}
	if _, set := p["downscript"]; !set {
		config.DownScript = "/etc/qemu-ifdown"
	}
	return config, nil
}

func vdeOptions(p map[string]string) (ethernet.VDEOptions, error) {
	config := ethernet.VDEOptions{Socket: p["sock"], Group: p["group"], Mode: 0o700}
	if p["port"] != "" {
		port, err := strconv.ParseUint(p["port"], 10, 16)
		if err != nil {
			return config, localize.New("vde port must be 0–65535")
		}
		config.Port = int(port)
	}
	if p["mode"] != "" {
		mode, err := strconv.ParseUint(p["mode"], 8, 9)
		if err != nil {
			return config, localize.New("vde mode must be an octal permission mask")
		}
		config.Mode = int(mode)
	}
	return config, nil
}

func userOptions(p map[string]string, forwards, search []string) (ethernet.UserOptions, error) {
	config := ethernet.DefaultUserOptions()
	for _, key := range []string{"ipv4", "ipv6", "restrict"} {
		switch p[key] {
		case "", "on", "off":
		default:
			return config, localize.Errorf("user %s must be on or off", key)
		}
	}
	if p["ipv4"] == "off" && p["ipv6"] == "off" {
		return config, localize.New("user needs at least one of ipv4 or ipv6")
	}
	var err error
	if p["ipv4"] == "off" {
		if p["net"] != "" || p["host"] != "" || p["dhcpstart"] != "" || p["dns"] != "" || len(forwards) != 0 {
			return config, localize.New("user net, host, dhcpstart, dns and hostfwd require IPv4")
		}
		config.Network = netip.Prefix{}
	} else {
		if p["net"] != "" {
			config.Network, err = userPrefix(p["net"], false)
			if err != nil {
				return config, localize.Errorf("net: %w", err)
			}
		}
		if config.Host, err = userAddress(p, "host", config.Network, 2); err != nil {
			return config, err
		}
		if config.DNS, err = userAddress(p, "dns", config.Network, 3); err != nil {
			return config, err
		}
		if config.DHCPStart, err = userAddress(p, "dhcpstart", config.Network, 15); err != nil {
			return config, err
		}
		dhcpEnd := config.DHCPStart
		for range 15 {
			dhcpEnd = dhcpEnd.Next()
		}
		if !config.Network.Contains(dhcpEnd.Next()) {
			return config, localize.New("the 16-address DHCP pool must fit inside the usable user IPv4 subnet")
		}
		inPool := func(ip netip.Addr) bool {
			return ip.Compare(config.DHCPStart) >= 0 && ip.Compare(dhcpEnd) <= 0
		}
		if config.Host == config.DNS || inPool(config.Host) || inPool(config.DNS) {
			return config, localize.New("user host and dns must be distinct and outside the DHCP pool")
		}
	}
	if p["ipv6"] == "off" {
		if p["ipv6-net"] != "" || p["ipv6-host"] != "" || p["ipv6-dns"] != "" {
			return config, localize.New("user ipv6-net, ipv6-host and ipv6-dns require IPv6")
		}
		config.Network6 = netip.Prefix{}
	} else {
		if p["ipv6-net"] != "" {
			config.Network6, err = userPrefix(p["ipv6-net"], true)
			if err != nil {
				return config, localize.Errorf("ipv6-net: %w", err)
			}
		}
		if config.Host6, err = userAddress(p, "ipv6-host", config.Network6, 2); err != nil {
			return config, err
		}
		if config.DNS6, err = userAddress(p, "ipv6-dns", config.Network6, 3); err != nil {
			return config, err
		}
		if config.Host6 == config.DNS6 {
			return config, localize.New("user ipv6-host and ipv6-dns must be distinct")
		}
	}
	config.Restrict = p["restrict"] == "on"
	config.Hostname, config.Domain, config.DNSSearch = p["hostname"], p["domainname"], search
	config.TFTP, config.TFTPName, config.Bootfile = p["tftp"], p["tftp-server-name"], p["bootfile"]
	for _, value := range forwards {
		rule, err := userForward(value, config.DHCPStart)
		if err != nil {
			return config, err
		}
		config.HostForwards = append(config.HostForwards, rule)
	}
	return config, nil
}

func userPrefix(value string, ipv6 bool) (netip.Prefix, error) {
	addr, mask, hasMask := strings.Cut(value, "/")
	ip, err := netip.ParseAddr(addr)
	if err != nil || ip.Is6() != ipv6 || ip.Is4In6() || ip.Zone() != "" {
		return netip.Prefix{}, localize.Errorf("invalid network %q", value)
	}
	bits := 64
	if ip.Is4() {
		bits, _ = net.IP(ip.AsSlice()).DefaultMask().Size()
		if bits == 0 {
			bits = 24
		}
	}
	if hasMask {
		if dotted := net.ParseIP(mask).To4(); !ipv6 && dotted != nil {
			var width int
			bits, width = net.IPMask(dotted).Size()
			if width == 0 {
				return netip.Prefix{}, localize.Errorf("invalid netmask %q", mask)
			}
		} else if bits, err = strconv.Atoi(mask); err != nil {
			return netip.Prefix{}, localize.Errorf("invalid netmask %q", mask)
		}
	}
	prefix := netip.PrefixFrom(ip, bits)
	if !prefix.IsValid() {
		return prefix, localize.Errorf("invalid network %q", value)
	}
	return prefix.Masked(), nil
}

func userAddress(p map[string]string, key string, network netip.Prefix, offset int) (netip.Addr, error) {
	addr := network.Addr()
	if value := p[key]; value != "" {
		var err error
		addr, err = netip.ParseAddr(value)
		if err != nil {
			return addr, localize.Errorf("invalid user %s address %q", key, value)
		}
	} else {
		for range offset {
			addr = addr.Next()
		}
	}
	if !network.Contains(addr) || addr == network.Addr() ||
		addr.Is4() && !network.Contains(addr.Next()) {
		return addr, localize.Errorf("user %s address must be inside %s and usable by a host", key, network)
	}
	return addr, nil
}

func userForward(value string, defaultGuest netip.Addr) (ethernet.HostForward, error) {
	kind, endpoints, ok := strings.Cut(value, ":")
	host, guest, pair := strings.Cut(endpoints, "-")
	errInvalid := localize.Errorf("invalid hostfwd %q; use [tcp|udp]:[HOST]:PORT-[GUEST]:PORT", value)
	if !ok || !pair || kind != "" && kind != "tcp" && kind != "udp" {
		return ethernet.HostForward{}, errInvalid
	}
	parse := func(endpoint string, fallback netip.Addr) (netip.AddrPort, error) {
		if strings.HasPrefix(endpoint, ":") {
			endpoint = fallback.String() + endpoint
		}
		addr, err := netip.ParseAddrPort(endpoint)
		if err != nil || !addr.Addr().Is4() || addr.Port() == 0 {
			return netip.AddrPort{}, errInvalid
		}
		return addr, nil
	}
	hostAddr, err := parse(host, netip.IPv4Unspecified())
	if err != nil {
		return ethernet.HostForward{}, err
	}
	guestAddr, err := parse(guest, defaultGuest)
	return ethernet.HostForward{UDP: kind == "udp", Host: hostAddr, Guest: guestAddr}, err
}

func (opts options) validateEthernet() error {
	if opts.ethernet.kind == "" {
		if len(opts.netdevs) != 0 {
			return localize.New("-netdev requires an Ethernet device with netdev=ID")
		}
		return nil
	}
	if _, ok := opts.netdevs[opts.ethernet.netdev]; !ok {
		return localize.Errorf("%s refers to an undefined netdev %q", opts.ethernet.kind, opts.ethernet.netdev)
	}
	if len(opts.netdevs) > 1 {
		return localize.New("only one -netdev can be used with the single Ethernet slot")
	}
	if opts.ethernet.kind != "virtual" && opts.roms == "" {
		return localize.Errorf("%s requires -roms path=DIRECTORY", opts.ethernet.kind)
	}
	return nil
}
