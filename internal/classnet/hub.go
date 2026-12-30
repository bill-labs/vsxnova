// Package classnet carries Yamaha serial records over the VSXNova classroom
// WebSocket protocol. Each station consumes its own bounded receive queue.
package classnet

import (
	"context"
	"sync"

	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/serialstream"
	"go.one-one.info/vsxnova/internal/localize"
)

const QueueSize = 4096

// AutomaticStation defers a pupil's station number until its first dial.
const AutomaticStation = -1

// Registry is scoped to one running application, never a package singleton.
// All queue and topology operations share a short lock; transport I/O never
// holds it. Port 0 is reserved for the teacher, even when the hub runs separately.
type Registry struct {
	mu   sync.Mutex
	hubs map[string]*hub
}
type hub struct {
	mode       HubMode
	name       string
	owner      *Member // nil for a standalone hub
	teacherKey string
	ports      [16]*peer
	listener   *listener
}
type peer struct {
	member          *Member
	remote          *remote
	resume          string // identifies the remote station allowed to replace this peer
	hub             string // remote hub name
	queue           []serialstream.Frame
	offset          int
	head, count     int
	admitted        int
	used            int
	overflow        bool
	overflowSource  byte
	beforeOverflow  int
	dropped         uint64
	wake            chan struct{}
	endpoint, state string
	status          presence
	statusPending   bool
}
type Member struct {
	producer serialstream.Producer
	input    chan struct{}
	registry *Registry
	station  int
	mode     HubMode
	p7       bool // XC466 transmitter selects one conductor, receiver the other
	ctx      context.Context
	cancel   context.CancelFunc
	closed   bool
	hub      *hub
	peer     *peer
	uplink   *peer // bounded transmit queue for a remote hub
}

// NewRegistry is the hub directory of one application.
func NewRegistry() *Registry {
	return &Registry{hubs: make(map[string]*hub)}
}
func (r *Registry) Register(ctx context.Context, station int, mode HubMode) (*Member, error) {
	if station < AutomaticStation || station > 15 {
		return nil, localize.Errorf("net: station must be automatic or 0..15")
	}
	if mode != HubDuplex && mode != HubYamaha {
		return nil, localize.Errorf("net: unknown hub mode %q", mode)
	}
	ctx, cancel := context.WithCancel(ctx)
	return &Member{producer: serialstream.Producer{Source: byte(max(0, station))}, input: make(chan struct{}, 1),
		registry: r, station: station, mode: mode, ctx: ctx, cancel: cancel}, nil
}

func newPeer() *peer {
	return &peer{queue: make([]serialstream.Frame, QueueSize), wake: make(chan struct{}, 1), state: "attached"}
}

// clear forgets everything queued.
func (p *peer) clear() {
	p.head, p.count, p.used, p.offset = 0, 0, 0, 0
	p.admitted = 0
	p.overflow, p.beforeOverflow = false, 0
}

func (p *peer) pushFrame(f serialstream.Frame) bool {
	// A fixed ring drops newest observations, preserving earlier stream order.
	size := max(1, int(f.Count))
	if p.used+size > QueueSize {
		if !p.overflow {
			p.overflow = true
			p.overflowSource = f.Source
			p.beforeOverflow = p.count
		}
		p.dropped += uint64(size)
		return false
	}
	p.queue[(p.head+p.count)%QueueSize] = f
	p.count++
	p.used += size
	if p.member != nil {
		select {
		case p.member.input <- struct{}{}:
		default:
		}
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return true
}
func (p *peer) popFrame() (serialstream.Frame, bool) {
	if p.overflow && p.beforeOverflow == 0 {
		p.overflow = false
		p.admitted = max(0, p.admitted-1)
		return serialstream.Frame{Source: p.overflowSource, Faults: byteport.Overrun}, true
	}
	if p.count == 0 {
		return serialstream.Frame{}, false
	}
	f := p.queue[p.head]
	if p.offset != 0 {
		copy(f.Data[:], f.Data[p.offset:int(f.Count)])
		f.Count -= byte(p.offset)
		p.offset = 0
	}
	p.used -= max(1, int(f.Count))
	p.head = (p.head + 1) % QueueSize
	p.count--
	p.admitted = max(0, p.admitted-1)
	if p.overflow {
		p.beforeOverflow--
	}
	return f, true
}
func (p *peer) pop() (byteport.Word, bool) {
	for {
		if p.overflow && p.beforeOverflow == 0 {
			f, _ := p.popFrame()
			return byteport.Word{Faults: f.Faults}, true
		}
		if p.count == 0 {
			return byteport.Word{}, false
		}
		f := &p.queue[p.head]
		if f.Faults != 0 {
			w := byteport.Word{Data: f.Data[0], Valid: f.Valid, Faults: f.Faults}
			p.popFrame()
			return w, true
		}
		if p.offset < int(f.Count) {
			w := byteport.Word{Data: f.Data[p.offset], Valid: true}
			if p.offset+1 == int(f.Count) {
				p.popFrame()
			} else {
				p.offset++
				p.used--
			}
			return w, true
		}
		p.popFrame() // legacy byte consumers explicitly discard timing metadata
	}
}
func (h *hub) broadcastFrame(source *peer, f serialstream.Frame) bool {
	if h.mode == HubDuplex && source != h.ports[0] {
		return h.ports[0] != nil && h.ports[0].pushFrame(f)
	}
	accepted := false
	for _, p := range h.ports {
		if p != nil && p != source {
			if p.member != nil {
				accepted = p.member.receiveWire(p, f) || accepted
			} else {
				accepted = p.pushFrame(f) || accepted
			}
		}
	}
	return accepted
}

// Bit 4 of a Yamaha stream ID identifies the transmitting board's P7.
// The low four bits are the physical source station, assigned by the hub.
const yamahaP7Bit byte = 0x10

func (m *Member) streamSource() byte {
	source := byte(max(m.station, 0))
	if m.mode == HubYamaha && m.p7 {
		source |= yamahaP7Bit
	}
	return source
}

func (m *Member) receiveWire(p *peer, f serialstream.Frame) bool {
	if m.mode == HubYamaha {
		// 0 drives pin 5 and listens to pin 4. 1 reverses those connections.
		if (f.Source&yamahaP7Bit != 0) == m.p7 {
			return true
		}
		f.Source &^= yamahaP7Bit
	}
	return p.pushFrame(f)
}

// SetYamahaP7 switches the local connector. Characters queued on the
// previous receive conductor cannot reach the UART after the switch.
func (m *Member) SetYamahaP7(high bool) {
	m.registry.mu.Lock()
	defer m.registry.mu.Unlock()
	if m.mode != HubYamaha || m.p7 == high {
		return
	}
	m.p7 = high
	m.producer = serialstream.Producer{Source: m.streamSource()}
	if m.peer != nil {
		m.peer.clear()
	}
}

// ResetOutput starts a new source epoch even if the first completion after
// reboot happens numerically later than the last completion before reboot.
func (m *Member) ResetOutput() {
	m.registry.mu.Lock()
	defer m.registry.mu.Unlock()
	m.producer = serialstream.Producer{Source: m.streamSource()}
}

func (m *Member) SendAt(w byteport.Word, end, period uint64) bool {
	r := m.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if m.closed {
		return false
	}
	return m.producer.Send(w, end, period, func(f serialstream.Frame) bool {
		if m.uplink != nil {
			return m.uplink.pushFrame(f)
		}
		if m.hub == nil {
			return false
		}
		return m.hub.broadcastFrame(m.peer, f)
	})
}
func (m *Member) ReceiveFrame() (serialstream.Frame, bool) {
	r := m.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if m.closed || m.peer == nil {
		return serialstream.Frame{}, false
	}
	return m.peer.popFrame()
}

// AdmitInput snapshots the queue prefix visible in the next guest budget.
// The transport can append to the queue while the machine runs.
func (m *Member) AdmitInput() {
	m.registry.mu.Lock()
	defer m.registry.mu.Unlock()
	if p := m.peer; !m.closed && p != nil {
		p.admitted = p.count
		if p.overflow {
			p.admitted++
		}
	}
}

// ReceiveAdmittedFrame plays only the previously admitted queue prefix.
func (m *Member) ReceiveAdmittedFrame() (serialstream.Frame, bool) {
	m.registry.mu.Lock()
	defer m.registry.mu.Unlock()
	if p := m.peer; !m.closed && p != nil && p.admitted != 0 {
		return p.popFrame()
	}
	return serialstream.Frame{}, false
}
func (m *Member) Send(w byteport.Word) bool {
	r := m.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if m.closed {
		return false
	}
	if m.uplink != nil {
		f := serialstream.Frame{Source: m.streamSource(), Faults: w.Faults, Valid: w.Valid}
		if w.Valid {
			f.Count = 1
			f.Data[0] = w.Data
		}
		return m.uplink.pushFrame(f)
	}
	if m.hub == nil {
		return false
	}
	f := serialstream.Frame{Source: m.streamSource(), Faults: w.Faults, Valid: w.Valid}
	if w.Valid {
		f.Count = 1
		f.Data[0] = w.Data
	}
	return m.hub.broadcastFrame(m.peer, f)
}
func (m *Member) Receive() (byteport.Word, bool) {
	r := m.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if m.closed || m.peer == nil {
		return byteport.Word{}, false
	}
	return m.peer.pop()
}

// InputReady arms a stable member notification before the caller checks its
// receive queue. Reconnection replaces peers, but never this channel.
func (m *Member) InputReady() <-chan struct{} {
	m.registry.mu.Lock()
	defer m.registry.mu.Unlock()
	select {
	case <-m.input:
	default:
	}
	return m.input
}

// InputWake lets the machine lane wait for newly queued input between clock
// budgets. It does not drain an edge that arrived before the lane went idle.
func (m *Member) InputWake() <-chan struct{} { return m.input }

// InputPending reports queued observations even after an input wake was read.
func (m *Member) InputPending() bool {
	m.registry.mu.Lock()
	defer m.registry.mu.Unlock()
	return !m.closed && m.peer != nil && (m.peer.count != 0 || m.peer.overflow)
}

func validName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// CreateHub attaches the local teacher and reserves station zero.
func (m *Member) CreateHub(name string) error {
	r := m.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if m.closed {
		return localize.Errorf("net: station closed")
	}
	if m.station != 0 {
		return localize.Errorf("net: only station 0 can own a hub")
	}
	if m.peer != nil {
		return localize.Errorf("net: station already connected")
	}
	h, err := r.createHub(name, m.mode)
	if err != nil {
		return err
	}
	h.owner = m
	p := newPeer()
	p.member = m
	h.ports[0] = p
	m.hub = h
	m.peer = p
	return nil
}

// createHub runs under the registry lock, or before publishing the registry.
func (r *Registry) createHub(name string, mode HubMode) (*hub, error) {
	if !validName(name) {
		return nil, localize.Errorf("net: hub name must be 1..64 letters, digits, - or _")
	}
	if mode != HubDuplex && mode != HubYamaha {
		return nil, localize.Errorf("net: unknown hub mode %q", mode)
	}
	if r.hubs[name] != nil {
		return nil, localize.Errorf("net: hub %s already exists", name)
	}
	h := &hub{name: name, mode: mode}
	r.hubs[name] = h
	return h, nil
}

func (m *Member) Close() error {
	r := m.registry
	r.mu.Lock()
	var pending []interface{ stop() }
	m.closed = true
	m.cancel()
	if p := m.uplink; p != nil {
		pending = append(pending, p.remote)
		m.uplink, m.peer = nil, nil
	}
	if h := m.hub; h != nil {
		if h.owner == m {
			delete(r.hubs, h.name)
			if h.listener != nil {
				pending = append(pending, h.listener)
				h.listener = nil
			}
			m.hub, m.peer = nil, nil
			for i, p := range h.ports {
				if p == nil {
					continue
				}
				h.ports[i] = nil
				if p.member != nil {
					p.member.hub = nil
					p.member.peer = nil
				}
				if p.remote != nil {
					pending = append(pending, p.remote)
				}
			}
		} else {
			if h.ports[m.station] == m.peer {
				h.ports[m.station] = nil
			}
			m.hub = nil
			m.peer = nil
		}
	}
	r.mu.Unlock()
	for _, e := range pending {
		e.stop()
	}
	return nil
}

// Link describes a station and its current classroom connection.
type Link struct {
	Station        int
	Hub            string
	Teacher        bool
	TeacherPresent bool
	Pupils         int
	Listen         string
	Remote         string
	Connected      bool
	State          string
}

// Link is a detached snapshot of what the member is joined to.
func (m *Member) Link() Link {
	r := m.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	link := Link{Station: m.station}
	if p := m.uplink; p != nil {
		link.Remote, link.Hub, link.State = p.endpoint, p.hub, p.state
		link.Connected = p.state == "connected"
		link.Teacher = m.station == 0
		link.TeacherPresent, link.Pupils = p.status.Teacher, p.status.Pupils
	}
	if h := m.hub; h != nil {
		link.Hub, link.Teacher = h.name, m.station == 0
		link.TeacherPresent = h.ports[0] != nil
		if link.Teacher && h.listener != nil {
			link.Listen = h.listener.address
		}
		for port, p := range h.ports {
			if port != 0 && p != nil {
				link.Pupils++
			}
		}
	}
	return link
}
