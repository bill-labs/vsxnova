//go:build msxqt

package main

import (
	"encoding/json"
	"fmt"
	"go.one-one.info/vsxnova/internal/localize"
	"net"
	"net/netip"
	"strings"
)

type qtNetdevField struct {
	name, label, picker, placeholder string
	toggle                           bool
	choices                          []string
}

func (p qtProfile) netdevFieldKey(name string) string {
	return "ethernet-" + p.value("ethernet-connection") + "-" + name
}

func (p qtProfile) netdevFields() []qtNetdevField {
	v := func(name string) string { return p.value(p.netdevFieldKey(name)) }
	switch p.value("ethernet-connection") {
	case "tap":
		fields := []qtNetdevField{{
			name: "attachment", label: "TAP connection",
			choices: []string{"interface", "TAP interface", "bridge", "Network bridge", "descriptor", "Inherited descriptor"},
		}}
		switch v("attachment") {
		case "bridge":
			return append(fields,
				qtNetdevField{name: "br", label: "Bridge name", placeholder: "br0"},
				qtNetdevField{name: "helper", label: "Bridge helper", picker: "file", placeholder: "qemu-bridge-helper"})
		case "descriptor":
			return append(fields, qtNetdevField{name: "fd", label: "TAP descriptor (3 or higher)"})
		}
		fields = append(fields, qtNetdevField{name: "ifname", label: "TAP interface name", placeholder: "Automatic"})
		fields = append(fields, qtNetdevField{name: "run-up", label: "Run setup script", toggle: true})
		if v("run-up") == "on" {
			fields = append(fields, qtNetdevField{name: "script", label: "Setup script", picker: "file", placeholder: "/etc/qemu-ifup"})
		}
		fields = append(fields, qtNetdevField{name: "run-down", label: "Run cleanup script", toggle: true})
		if v("run-down") == "on" {
			fields = append(fields, qtNetdevField{name: "downscript", label: "Cleanup script", picker: "file", placeholder: "/etc/qemu-ifdown"})
		}
		return fields
	case "vde":
		return []qtNetdevField{
			{name: "sock", label: "VDE socket path", placeholder: "Default switch"},
			{name: "port", label: "Switch port", placeholder: "0"},
			{name: "group", label: "Socket group"},
			{name: "mode", label: "Socket permissions (octal)", placeholder: "0700"},
		}
	case "user":
		fields := []qtNetdevField{
			{name: "ipv4", label: "IPv4", toggle: true},
		}
		if v("ipv4") == "on" {
			fields = append(fields,
				qtNetdevField{name: "net", label: "IPv4 subnet", placeholder: "10.0.2.0/24"},
				qtNetdevField{name: "host", label: "IPv4 gateway"},
				qtNetdevField{name: "dhcpstart", label: "First DHCP address"},
				qtNetdevField{name: "dns", label: "IPv4 DNS server"})
		}
		fields = append(fields, qtNetdevField{name: "ipv6", label: "IPv6", toggle: true})
		if v("ipv6") == "on" {
			fields = append(fields,
				qtNetdevField{name: "ipv6-net", label: "IPv6 subnet", placeholder: "fec0::/64"},
				qtNetdevField{name: "ipv6-host", label: "IPv6 gateway"},
				qtNetdevField{name: "ipv6-dns", label: "IPv6 DNS server"})
		}
		return append(fields,
			qtNetdevField{name: "restrict", label: "Isolate guest from external networks", toggle: true},
			qtNetdevField{name: "hostname", label: "DHCP hostname"},
			qtNetdevField{name: "domainname", label: "DHCP domain"},
			qtNetdevField{name: "dnssearch", label: "DNS search domains", placeholder: "example.test lab.test"},
			qtNetdevField{name: "tftp", label: "TFTP directory (read-only)", picker: "folder"},
			qtNetdevField{name: "tftp-server-name", label: "TFTP server name"},
			qtNetdevField{name: "bootfile", label: "Network boot file"})
	}
	return nil
}

func (p qtProfile) netdevArgument() string {
	kind := p.value("ethernet-connection")
	args := []string{kind, "id=lan"}
	add := func(name, value string) {
		args = append(args, name+"="+strings.ReplaceAll(value, ",", ",,"))
	}
	for _, spec := range p.netdevFields() {
		key := p.netdevFieldKey(spec.name)
		value := p.value(key)
		if qtNetdevPath(key) {
			value = p.resolvePath(value)
		} else {
			value = strings.TrimSpace(value)
		}
		switch spec.name {
		case "attachment":
			continue
		case "run-up":
			if value == "off" {
				add("script", "")
			}
			continue
		case "run-down":
			if value == "off" {
				add("downscript", "")
			}
			continue
		case "br":
			if value == "" {
				value = spec.placeholder
			}
		case "fd":
			add("fd", value)
			continue
		case "dnssearch":
			for _, domain := range strings.Fields(value) {
				add(spec.name, domain)
			}
			continue
		}
		if value != "" {
			add(spec.name, value)
		}
	}
	if p.editablePortForwards() {
		for _, rule := range p.EthernetForwards {
			add("hostfwd", rule.argument())
		}
	}
	return strings.Join(args, ",")
}

func qtNetdevPath(key string) bool {
	switch key {
	case "ethernet-tap-script", "ethernet-tap-downscript", "ethernet-tap-helper", "ethernet-vde-sock", "ethernet-user-tftp":
		return true
	}
	return false
}

func qtDefaultMAC() string {
	mac := defaultEthernetMAC()
	return net.HardwareAddr(mac[:]).String()
}

type qtEthernetForward struct {
	Protocol  string `json:"protocol"`
	Host      string `json:"host,omitempty"`
	HostPort  uint16 `json:"hostPort"`
	Guest     string `json:"guest,omitempty"`
	GuestPort uint16 `json:"guestPort"`
}

func (r qtEthernetForward) argument() string {
	return fmt.Sprintf("%s:%s:%d-%s:%d", r.Protocol, r.Host, r.HostPort, r.Guest, r.GuestPort)
}

func (p qtProfile) editablePortForwards() bool {
	return p.value("ethernet") != "off" && p.value("ethernet-connection") == "user" &&
		p.value("ethernet-user-ipv4") == "on"
}

func (p *qtProfile) setEthernetForwards(value string) error {
	var rules []qtEthernetForward
	if err := json.Unmarshal([]byte(value), &rules); err != nil {
		return err
	}
	for i, rule := range rules {
		if _, err := userForward(rule.argument(), netip.IPv4Unspecified()); err != nil {
			return localize.Errorf("port forwarding rule %d: enter IPv4 addresses or leave them blank", i+1)
		}
	}
	p.EthernetForwards = rules
	return nil
}
