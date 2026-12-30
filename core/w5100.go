package msx

import (
	"bytes"
	"encoding/binary"
	"net/netip"
)

// EthernetFramePort exchanges frames without a preamble or FCS. Its methods
// must not wait on host I/O. SendFrame may retain the frame.
type EthernetFramePort interface {
	ReceiveFrame() []byte
	SendFrame([]byte) bool
	LinkUp() bool
}

// W5100NetworkConfig is the interface state programmed by the guest.
type W5100NetworkConfig struct {
	MAC               [6]byte
	IP, Mask, Gateway [4]byte
	PingBlocked       bool
}

// W5100SocketConfig captures the registers sampled by OPEN. Multicast is
// valid only for UDP with Sn_MR.MULTI set.
type W5100SocketConfig struct {
	Mode, Protocol byte
	Port           uint16
	RXCapacity     int
	Multicast      netip.AddrPort
}

// W5100SocketPort backs the chip's transport offload on the same Ethernet
// attachment as MACRAW. Calls run on the emulation lane and must not wait
// for traffic on the wire.
type W5100SocketPort interface {
	Configure(W5100NetworkConfig)
	SetMACRAW(bool)
	OpenSocket(W5100SocketConfig) W5100Socket
}

// W5100Socket preserves stream and datagram boundaries at the chip interface.
// Send may take ownership of accepted bytes. A successful zero-byte read
// represents an empty datagram, while ok=false means no data was delivered.
type W5100Socket interface {
	Connect(netip.AddrPort) bool
	Listen() bool
	Disconnect()
	Close()
	State() byte
	Peer() netip.AddrPort
	Send([]byte, netip.AddrPort, byte, byte) (accepted int, ok bool)
	SendComplete() bool
	Receive([]byte) (n int, from netip.AddrPort, ok bool)
}

const (
	wizRXSize   = 0x001a
	wizTXSize   = 0x001b
	wizSocket0  = 0x0400
	wizTXBase   = 0x4000
	wizRXBase   = 0x6000
	wizMemSize  = 0x2000
	wizUDP      = 0x22
	wizMACRAW   = 0x42
	wizMaxFrame = 1514
	wizDHAR     = 0x06

	wizIRConn    = 0x01
	wizIRDiscon  = 0x02
	wizIRRecv    = 0x04
	wizIRTimeout = 0x08
	wizIRSend    = 0x10
)

type wizRing struct {
	base, size uint16
}

type wizSocket struct {
	registers       uint16
	rx, tx          wizRing
	rxRead, rxWrite uint16
	txRead          uint16
	sourcePort      uint16
	offload         W5100Socket
	pending         []byte
	submitted       bool
	sendEnd         uint16
	nextSend        uint16
	sendQueued      bool
	sendTo          netip.AddrPort
}

// w5100 owns the direct register bus and TX/RX memory. The Z80 lane alone
// mutates chip state. Backend progress is observed at socket register reads
// and commands. See the WIZnet W5100 datasheet v1.2.8.
type w5100 struct {
	mem         [0x8000]byte
	sockets     [4]wizSocket
	port        EthernetFramePort
	offload     W5100SocketPort
	configDirty bool
	datagram    [wizMemSize]byte
}

func (w *w5100) reset() {
	for i := range w.sockets {
		w.closeSocket(i)
		w.sockets[i] = wizSocket{registers: uint16(wizSocket0 + i*0x100)}
	}
	clear(w.mem[:wizTXBase])
	w.mem[wizRXSize], w.mem[wizTXSize] = 0x55, 0x55
	w.mem[0x17], w.mem[0x18], w.mem[0x19] = 0x07, 0xd0, 8
	for i := range w.sockets {
		z := w.sockets[i].registers
		for j := range 6 {
			w.mem[z+wizDHAR+uint16(j)] = 0xff
		}
		w.mem[z+0x16] = 0x80
	}
	w.configDirty = true
	w.mapRings()
	w.configure()
}

func (w *w5100) mapRings() {
	rxBase, txBase := uint16(wizRXBase), uint16(wizTXBase)
	for i := range w.sockets {
		s := &w.sockets[i]
		rxSize := uint16(1024) << (w.mem[wizRXSize] >> (2 * i) & 3)
		txSize := uint16(1024) << (w.mem[wizTXSize] >> (2 * i) & 3)
		s.rx, s.tx = wizRing{}, wizRing{}
		if rxBase+rxSize <= wizRXBase+wizMemSize {
			s.rx = wizRing{rxBase, rxSize}
		}
		if txBase+txSize <= wizTXBase+wizMemSize {
			s.tx = wizRing{txBase, txSize}
		}
		rxBase, txBase = rxBase+rxSize, txBase+txSize
		w.updateSizes(s)
	}
}

func (w *w5100) word(reg uint16) uint16 { return binary.BigEndian.Uint16(w.mem[reg:]) }

func (w *w5100) putWord(reg, value uint16) { binary.BigEndian.PutUint16(w.mem[reg:], value) }

func (w *w5100) updateSizes(s *wizSocket) {
	z := s.registers
	w.putWord(z+0x22, s.txRead)
	free := s.tx.size
	if used := w.word(z+0x24) - s.txRead; used <= free {
		free -= used
	} else {
		free = 0
	}
	w.putWord(z+0x20, free)
	w.putWord(z+0x26, s.rxWrite-s.rxRead)
	w.putWord(z+0x2a, s.rxWrite)
}

func (w *w5100) read(addr uint16) byte {
	if addr == 0x0015 {
		flags := w.mem[addr] & 0xf0
		for i := range w.sockets {
			w.poll(i)
			if w.mem[w.sockets[i].registers+2] != 0 {
				flags |= 1 << i
			}
		}
		return flags
	}
	if addr >= wizSocket0 && addr < wizSocket0+0x400 {
		switch addr & 0xff {
		case 0x02, 0x03, 0x20, 0x22, 0x26, 0x27:
			w.poll(int((addr - wizSocket0) >> 8))
		}
	}
	return w.mem[addr]
}

func (w *w5100) write(addr uint16, value byte) {
	switch {
	case addr == 0:
		if value&0x80 != 0 {
			w.reset()
		} else {
			pingChanged := (w.mem[addr]^value)&0x10 != 0
			w.mem[addr] = value & 0x1f
			if pingChanged {
				w.configDirty = true
				w.configure()
			}
		}
	case addr >= 1 && addr <= 0x12:
		if w.mem[addr] != value {
			w.mem[addr], w.configDirty = value, true
		}
		switch addr {
		case 4, 8, 14, 18:
			w.configure()
		}
	case addr == 0x0015:
		w.mem[addr] &^= value
	case addr == wizRXSize || addr == wizTXSize:
		w.mem[addr] = value
		w.mapRings()
	case addr >= wizTXBase || addr < 0x30:
		w.mem[addr] = value
	case addr >= wizSocket0 && addr < wizSocket0+0x400:
		s := &w.sockets[(addr-wizSocket0)>>8]
		switch addr & 0xff {
		case 0x01:
			w.command(int((addr-wizSocket0)>>8), value)
		case 0x02:
			w.mem[addr] &^= value
		case 0x03, 0x20, 0x21, 0x22, 0x23, 0x26, 0x27, 0x2a, 0x2b:
			// Hardware-owned status and pointer registers.
		case 0x24, 0x25:
			w.mem[addr] = value
			w.updateSizes(s)
		default:
			if addr&0xff < 0x2c {
				w.mem[addr] = value
			}
		}
	}
}

func (w *w5100) configure() {
	if !w.configDirty || w.offload == nil {
		return
	}
	w.configDirty = false
	w.offload.Configure(W5100NetworkConfig{
		MAC: [6]byte(w.mem[9:15]), IP: [4]byte(w.mem[15:19]),
		Mask: [4]byte(w.mem[5:9]), Gateway: [4]byte(w.mem[1:5]),
		PingBlocked: w.mem[0]&0x10 != 0,
	})
}

func (w *w5100) closeSocket(i int) {
	s := &w.sockets[i]
	if s.offload != nil {
		s.offload.Close()
		s.offload = nil
	}
	if i == 0 && w.offload != nil {
		w.offload.SetMACRAW(false)
	}
	s.pending = nil
	s.submitted, s.sendQueued = false, false
}

func (w *w5100) openSocket(i int) {
	s := &w.sockets[i]
	z := s.registers
	w.closeSocket(i)
	w.mem[z+3], w.mem[z+2] = 0, 0
	s.rxRead, s.rxWrite, s.txRead = 0, 0, 0
	w.putWord(z+0x24, 0)
	w.putWord(z+0x28, 0)
	mode := w.mem[z] & 15
	if mode == 4 && i == 0 {
		w.mem[z+3] = wizMACRAW
		if w.offload != nil {
			w.offload.SetMACRAW(true)
		}
	} else if mode >= 1 && mode <= 3 && w.offload != nil {
		w.configure()
		s.sourcePort = w.word(z + 4)
		cfg := W5100SocketConfig{
			Mode: mode, Protocol: w.mem[z+0x14], Port: s.sourcePort, RXCapacity: int(s.rx.size),
		}
		if mode == 2 && w.mem[z]&0x80 != 0 {
			group := w.destination(s)
			if group.Addr().IsMulticast() && group.Port() != 0 {
				cfg.Multicast = group
			}
		}
		s.offload = w.offload.OpenSocket(cfg)
		w.refreshStatus(s)
	}
}

func (w *w5100) command(i int, value byte) {
	s := &w.sockets[i]
	z := s.registers
	switch value {
	case 0x01: // OPEN
		w.openSocket(i)
	case 0x02: // LISTEN
		if s.offload != nil && w.mem[z+3] == 0x13 && !s.offload.Listen() {
			w.failSocket(i)
		}
	case 0x04: // CONNECT
		if s.offload != nil && w.mem[z+3] == 0x13 {
			w.configure()
			if w.port == nil || !w.port.LinkUp() || !s.offload.Connect(w.destination(s)) {
				w.failSocket(i)
			}
		}
	case 0x08: // DISCON
		if s.offload != nil {
			s.offload.Disconnect()
		}
	case 0x10: // CLOSE
		w.closeSocket(i)
		w.mem[z+3], w.mem[z+2] = 0, 0
	case 0x20: // SEND
		if w.mem[z+3] == wizMACRAW {
			w.sendFrame(s)
		} else if s.offload != nil {
			w.configure()
			w.sendSocket(s)
		}
	case 0x21: // SEND_MAC, UDP with a guest-supplied link address.
		if w.mem[z+3] == wizUDP && s.pending == nil {
			w.configure()
			w.sendUDPToMAC(s)
		}
	case 0x40: // RECV
		read := w.word(z + 0x28)
		if read-s.rxRead <= s.rxWrite-s.rxRead {
			s.rxRead = read
			// RECV also signals data left in the ring after acknowledgement.
			if s.rxRead != s.rxWrite {
				w.mem[z+2] |= wizIRRecv
			}
		}
	}
	w.refreshStatus(s)
	w.updateSizes(s)
}

func (w *w5100) destination(s *wizSocket) netip.AddrPort {
	z := s.registers
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte(w.mem[z+0x0c:z+0x10])), w.word(z+0x10))
}

func (w *w5100) failSocket(i int) {
	s := &w.sockets[i]
	w.closeSocket(i)
	w.mem[s.registers+3] = 0
	w.mem[s.registers+2] |= wizIRTimeout
}

func (w *w5100) refreshStatus(s *wizSocket) {
	if s.offload == nil {
		return
	}
	z := s.registers
	status := s.offload.State()
	previous := w.mem[z+3]
	if status == previous {
		return
	}
	w.mem[z+3] = status
	switch {
	case status == 0x17 || status == 0x1c && previous >= 0x13 && previous <= 0x16:
		w.mem[z+2] |= wizIRConn
		if status == 0x1c {
			w.mem[z+2] |= wizIRDiscon
		}
		peer := s.offload.Peer()
		if peer.IsValid() {
			addr := peer.Addr().As4()
			copy(w.mem[z+0x0c:], addr[:])
			w.putWord(z+0x10, peer.Port())
		}
	case status == 0x1c || status == 0 && previous >= 0x17 && previous <= 0x1d:
		w.mem[z+2] |= wizIRDiscon
	case status == 0 && previous >= 0x13 && previous <= 0x16:
		w.mem[z+2] |= wizIRTimeout
	}
}

func (w *w5100) copyTX(s *wizSocket, data []byte) {
	for i := range data {
		data[i] = w.mem[s.tx.base+((s.txRead+uint16(i))&(s.tx.size-1))]
	}
}

func (w *w5100) sendFrame(s *wizSocket) {
	z := s.registers
	end := w.word(z + 0x24)
	n := end - s.txRead
	if n >= 14 && n <= wizMaxFrame && n <= s.tx.size && w.port != nil && w.port.LinkUp() {
		frame := make([]byte, max(60, n))
		w.copyTX(s, frame[:n])
		if w.port.SendFrame(frame) {
			w.mem[z+2] |= wizIRSend
			s.txRead = end
			return
		}
	}
	w.mem[z+2] |= wizIRTimeout
	s.txRead = end
}

// SEND_MAC bypasses ARP for this datagram. The same open socket still receives
// UDP replies through the transport offload.
func (w *w5100) sendUDPToMAC(s *wizSocket) {
	const ethernetHeader, ipHeader, udpHeader = 14, 20, 8
	const protocolUDP = 17
	z := s.registers
	end := w.word(z + 0x24)
	n := end - s.txRead
	length := ethernetHeader + ipHeader + udpHeader + int(n)
	if n > s.tx.size || length > wizMaxFrame {
		w.mem[z+2] |= wizIRTimeout
		return
	}
	if w.port == nil || !w.port.LinkUp() {
		s.txRead = end
		w.mem[z+2] |= wizIRTimeout
		return
	}
	frame := make([]byte, max(60, length))
	copy(frame[:6], w.mem[z+wizDHAR:z+wizDHAR+6])
	copy(frame[6:12], w.mem[9:15])
	binary.BigEndian.PutUint16(frame[12:], 0x0800)
	ip, udp := frame[ethernetHeader:ethernetHeader+ipHeader], frame[ethernetHeader+ipHeader:length]
	ip[0], ip[1], ip[8], ip[9] = 0x45, w.mem[z+0x15], w.mem[z+0x16], protocolUDP
	binary.BigEndian.PutUint16(ip[2:], uint16(ipHeader+len(udp)))
	ip[6] = 0x40 // Don't Fragment. The W5100 does not support IP fragmentation.
	copy(ip[12:16], w.mem[15:19])
	copy(ip[16:20], w.mem[z+0x0c:z+0x10])
	binary.BigEndian.PutUint16(ip[10:], wizChecksum(ip, 0))
	binary.BigEndian.PutUint16(udp, s.sourcePort)
	binary.BigEndian.PutUint16(udp[2:], w.word(z+0x10))
	binary.BigEndian.PutUint16(udp[4:], uint16(len(udp)))
	w.copyTX(s, udp[udpHeader:])
	sum := protocolUDP + uint32(len(udp))
	for i := 12; i < 20; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(ip[i:]))
	}
	checksum := wizChecksum(udp, sum)
	if checksum == 0 {
		checksum = 0xffff
	}
	binary.BigEndian.PutUint16(udp[6:], checksum)
	s.txRead = end
	if w.port.SendFrame(frame) {
		w.mem[z+2] |= wizIRSend
	} else {
		w.mem[z+2] |= wizIRTimeout
	}
}

func wizChecksum(data []byte, sum uint32) uint16 {
	for len(data) >= 2 {
		sum += uint32(binary.BigEndian.Uint16(data))
		data = data[2:]
	}
	if len(data) != 0 {
		sum += uint32(data[0]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + sum>>16
	}
	return ^uint16(sum)
}

func (w *w5100) sendSocket(s *wizSocket) {
	z := s.registers
	end := w.word(z + 0x24)
	if s.pending != nil {
		// A following TCP SEND extends the stream up to this TX_WR.
		if w.mem[z]&15 == 1 {
			s.nextSend, s.sendQueued = end, true
		}
		return
	}
	w.startSocketSend(s, end)
	w.flushSocket(s)
}

func (w *w5100) startSocketSend(s *wizSocket, end uint16) {
	z := s.registers
	n := end - s.txRead
	status := w.mem[z+3]
	if n > s.tx.size || status != 0x17 && status != 0x1c && status != wizUDP && status != 0x32 {
		w.mem[z+2] |= wizIRTimeout
		return
	}
	s.pending = make([]byte, n)
	w.copyTX(s, s.pending)
	s.sendEnd, s.sendTo = end, w.destination(s)
	s.submitted = false
}

func (w *w5100) flushSocket(s *wizSocket) {
	if s.pending == nil {
		return
	}
	z := s.registers
	if w.port == nil || !w.port.LinkUp() {
		w.mem[z+2] |= wizIRTimeout
		s.pending, s.txRead, s.sendQueued = nil, s.sendEnd, false
		return
	}
	if !s.submitted {
		n, ok := s.offload.Send(s.pending, s.sendTo, w.mem[z+0x15], w.mem[z+0x16])
		if !ok {
			w.mem[z+2] |= wizIRTimeout
			s.pending, s.txRead, s.sendQueued = nil, s.sendEnd, false
			return
		}
		s.pending = s.pending[n:]
		s.submitted = len(s.pending) == 0
	}
	if !s.submitted {
		return
	}
	if s.offload.SendComplete() {
		w.mem[z+2] |= wizIRSend
	} else if w.mem[z+3] == 0 {
		w.mem[z+2] |= wizIRTimeout
		s.sendQueued = false
	} else {
		return
	}
	s.pending = nil
	s.txRead = s.sendEnd
	if s.sendQueued {
		s.sendQueued = false
		w.startSocketSend(s, s.nextSend)
	}
}

func (w *w5100) poll(i int) {
	s := &w.sockets[i]
	status := w.mem[s.registers+3]
	if status == wizMACRAW {
		w.receiveFrames(s)
	} else if s.offload != nil {
		w.configure()
		w.refreshStatus(s)
		if s.pending != nil {
			w.flushSocket(s)
		}
		w.receiveSocket(s)
	}
}

func (w *w5100) receiveFrames(s *wizSocket) {
	if w.port == nil {
		return
	}
	for range 16 {
		frame := w.port.ReceiveFrame()
		if frame == nil {
			break
		}
		if len(frame) < 14 || len(frame) > wizMaxFrame {
			continue
		}
		if w.mem[s.registers]&0x40 != 0 && !bytes.Equal(frame[:6], w.mem[9:15]) &&
			!bytes.Equal(frame[:6], []byte{255, 255, 255, 255, 255, 255}) {
			continue
		}
		n := uint16(len(frame) + 2)
		if n <= s.rxFree() {
			w.pushRX(s, []byte{byte(n >> 8), byte(n)})
			w.pushRX(s, frame)
		}
	}
	w.updateSizes(s)
}

func (w *w5100) receiveSocket(s *wizSocket) {
	z := s.registers
	status := w.mem[z+3]
	headerSize := 0
	switch status {
	case 0x17, 0x1c, 0x18, 0x19:
	case wizUDP:
		headerSize = 8
	case 0x32:
		headerSize = 6
	default:
		w.updateSizes(s)
		return
	}
	for range 4 {
		free := int(s.rxFree())
		if free == 0 || free < headerSize {
			break
		}
		limit := free
		if headerSize != 0 {
			limit = len(w.datagram)
		}
		n, from, ok := s.offload.Receive(w.datagram[:limit])
		if !ok {
			break
		}
		if n+headerSize > free {
			continue
		}
		if headerSize != 0 {
			if !from.Addr().Is4() {
				continue
			}
			addr := from.Addr().As4()
			w.pushRX(s, addr[:])
			if headerSize == 8 {
				w.pushRX(s, []byte{byte(from.Port() >> 8), byte(from.Port())})
			}
			w.pushRX(s, []byte{byte(n >> 8), byte(n)})
		}
		w.pushRX(s, w.datagram[:n])
	}
	w.updateSizes(s)
}

func (s *wizSocket) rxFree() uint16 {
	used := s.rxWrite - s.rxRead
	if used >= s.rx.size {
		return 0
	}
	return s.rx.size - used
}

func (w *w5100) pushRX(s *wizSocket, data []byte) {
	for _, value := range data {
		w.mem[s.rx.base+(s.rxWrite&(s.rx.size-1))] = value
		s.rxWrite++
	}
	w.mem[s.registers+2] |= wizIRRecv
}
