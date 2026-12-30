package vsx

import (
	"context"
	"encoding/binary"
	"net/netip"
	"strings"
	"sync"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/ethernet"
	"go.one-one.info/vsxnova/internal/localize"
)

const (
	networkInit  = 0x4010
	networkExt   = 0x4011
	networkEntry = 0x4012
	networkWait  = 0x4013
	networkName  = 0x4020
	networkFetch = 0x190
	networkARG   = 0xf847
	slotWork     = 0xfd09
)

func NetworkServiceROM() []byte {
	rom := make([]byte, msx.PageSize)
	copy(rom, []byte{'A', 'B', byte(networkInit & 255), networkInit >> 8})
	copy(rom[networkInit&0x3fff:], []byte{0xc9, 0xc9, 0xc9})
	copy(rom[networkWait&0x3fff:], []byte{0xfb, 0x76, 0xaf, 0xc9}) // EI; HALT; XOR A; RET
	copy(rom[networkName&0x3fff:], "VSXNova Virtual")
	return rom
}

type NetworkService struct {
	machine *msx.Machine
	ctx     context.Context
	cancel  context.CancelFunc
	port    *ethernet.Port
	tcpip   *ethernet.Virtual
	ports   *msx.BufferedIO
	workers sync.WaitGroup

	mode            string
	slot            byte
	chain           uint16
	mac, initialMAC [6]byte

	dns      networkDNS
	tcp, udp [9]networkSocket

	hookRAM                msx.RAMBank
	oldHook, installedHook [5]byte
	oldHookValid           byte

	frame     []byte
	sending   <-chan bool
	outStatus byte
	enabled   bool
	filters   byte
}

type networkSocket struct {
	*ethernet.VirtualSocket
	resident bool
	reason   byte
}

type networkDNS struct {
	cancel       context.CancelFunc
	result       <-chan dnsAnswer
	answer       dnsAnswer
	status, kind byte
}

type dnsAnswer struct {
	addr netip.Addr
	err  byte
}

func AttachNetwork(ctx context.Context, m *msx.Machine, port *ethernet.Port, mac [6]byte, frames bool) (*NetworkService, error) {
	if m == nil || port == nil || m.MasterTicks() != 0 {
		return nil, localize.Errorf("Virtual Ethernet requires a fresh machine and an Ethernet port")
	}
	for _, address := range []uint16{networkInit, networkExt, networkEntry} {
		if code, present := m.Memory.ROMTrap(msx.ROMNetworkService, address&0x3fff); !present || code != 0 {
			return nil, localize.Errorf("Virtual Ethernet ROM entry %04X is unavailable", address)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &NetworkService{machine: m, ctx: ctx, cancel: cancel, port: port, mac: mac, initialMAC: mac,
		mode: "TCP/IP", enabled: true, filters: 6}
	if frames {
		s.mode = "ETHERNET"
	} else {
		var err error
		s.tcpip, err = ethernet.OpenVirtual(port, mac)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	s.ports = msx.NewBufferedIO(func() msx.BufferedChannel {
		channel := &networkChannel{service: s}
		if frames {
			channel.frames = port.SubscribeFrames()
		}
		return channel
	})
	if !m.SetSwitchedIO(virtualNetworkPortID, s.ports) {
		cancel()
		if s.tcpip != nil {
			_ = s.tcpip.Close()
		}
		return nil, localize.Errorf("Virtual Ethernet switched I/O is already in use")
	}
	m.Traps.RegisterFetch(networkFetch, s.trap)
	for _, address := range []uint16{networkInit, networkExt, networkEntry} {
		m.Memory.ArmROMTrap(msx.ROMNetworkService, address&0x3fff, networkFetch)
	}
	return s, nil
}

func (s *NetworkService) Close() error {
	s.cancel()
	s.ports.Close()
	s.machine.SetSwitchedIO(virtualNetworkPortID, nil)
	s.workers.Wait()
	s.removeHook()
	for _, address := range []uint16{networkInit, networkExt, networkEntry} {
		offset := address & 0x3fff
		if code, _ := s.machine.Memory.ROMTrap(msx.ROMNetworkService, offset); code == networkFetch {
			s.machine.Memory.ClearROMTrap(msx.ROMNetworkService, offset)
		}
	}
	s.machine.Traps.RegisterFetch(networkFetch, nil)
	for i := range s.tcp {
		s.tcp[i].abort(0)
		s.udp[i].abort(0)
	}
	if s.tcpip != nil {
		return s.tcpip.Close()
	}
	return nil
}

func (s *NetworkService) trap(m *msx.Machine, call msx.TrapCall) msx.TrapDisposition {
	switch call.Address&0x3fff | 0x4000 {
	case networkInit:
		s.installHook(m)
	case networkExt:
		return s.discover(m)
	case networkEntry:
		if s.tcpip != nil {
			return s.tcpCall(m)
		}
		return s.ethCall(m)
	}
	return msx.TrapReturn
}

func (s *NetworkService) installHook(m *msx.Machine) {
	if s.chain != 0 {
		return
	}
	s.slot = m.Memory.SelectedSlot(networkInit)
	// Each primary/subslot pair has eight bytes in the BIOS slot work table.
	s.chain = slotWork + uint16(s.slot&3)*32 + uint16(s.slot>>2&3)*8
	bank, ok := m.Memory.MappedRAM(extbioHook)
	if !ok {
		s.chain = 0
		return
	}
	s.hookRAM = bank
	s.oldHookValid = m.Read(hookValid)
	m.Memory.ReadBlock(extbioHook, s.oldHook[:])
	chain := s.oldHook
	if s.oldHookValid&1 == 0 {
		chain = emptyBASICHook
	}
	s.installedHook = [5]byte{0xf7, s.slot, networkExt & 255, networkExt >> 8, 0xc9}
	m.Memory.WriteBlock(s.chain, chain[:])
	m.Memory.WriteBlock(extbioHook, s.installedHook[:])
	m.Write(hookValid, s.oldHookValid|1)
}

func (s *NetworkService) removeHook() {
	if s.chain == 0 {
		return
	}
	mem := s.machine.Memory
	for i, value := range s.installedHook {
		if s.hookRAM.Read(mem, extbioHook+uint16(i)) != value {
			return
		}
	}
	for i, value := range s.oldHook {
		s.hookRAM.Write(mem, extbioHook+uint16(i), value)
	}
	flags := s.hookRAM.Read(mem, hookValid)
	s.hookRAM.Write(mem, hookValid, flags&^1|s.oldHookValid&1)
	s.chain = 0
}

func (s *NetworkService) discover(m *msx.Machine) msx.TrapDisposition {
	c := &m.CPU
	if c.DE() == 0x2222 && c.A != 0xff {
		var id [16]byte
		m.Memory.ReadBlock(networkARG, id[:])
		value, _, terminated := strings.Cut(string(id[:]), "\x00")
		if terminated && strings.EqualFold(value, s.mode) {
			switch c.A {
			case 0:
				c.B++
			case 1:
				c.A, c.B = s.slot, 0xff
				setBasicFilePair(&c.H, &c.L, networkEntry)
				return msx.TrapReturn
			default:
				c.A--
			}
		}
	}
	if s.chain == 0 {
		return msx.TrapReturn
	}
	c.PC = s.chain
	return msx.TrapContinue
}

func networkBlock(m *msx.Machine, addr, size uint16) []byte {
	data := make([]byte, size)
	m.Memory.ReadBlock(addr, data)
	return data
}

func networkWord(data []byte) uint16 { return binary.LittleEndian.Uint16(data) }

func networkAddress(data []byte) netip.Addr { return netip.AddrFrom4([4]byte(data)) }

func networkReturnIP(m *msx.Machine, addr netip.Addr) {
	m.CPU.L, m.CPU.H, m.CPU.E, m.CPU.D = 0, 0, 0, 0
	if addr.Is4() {
		a := addr.As4()
		m.CPU.L, m.CPU.H, m.CPU.E, m.CPU.D = a[0], a[1], a[2], a[3]
	}
}
