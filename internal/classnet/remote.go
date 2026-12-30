package classnet

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.one-one.info/clock/mono"
	"github.com/coder/websocket"
	"go.one-one.info/emulation/serialstream"
	"go.one-one.info/vsxnova/internal/localize"
)

const (
	DefaultPort = 7350
	Path        = "/msx/net"
	Subprotocol = "msx-net.3"
	// statusRefused closes a connection the server does not accept.
	statusRefused websocket.StatusCode = 4000
	// helloTimeout bounds the hub's wait for initial messages.
	helloTimeout      = 10 * time.Second
	heartbeatInterval = 15 * time.Second
	heartbeatTimeout  = 5 * time.Second
	// batchBytes bounds one outgoing binary message.
	batchBytes = 32 << 10
)

var errHubClosed = localize.New("net: hub closed")

// hello is a station's first message.
type hello struct {
	Role    string  `json:"role"`
	Key     string  `json:"key,omitempty"`
	Station int     `json:"station"`
	Mode    HubMode `json:"mode"`
	Resume  string  `json:"resume,omitempty"`
}

// welcome is the server's answer to an accepted station.
type welcome struct {
	Hub     string  `json:"hub"`
	Mode    HubMode `json:"mode"`
	Station int     `json:"station"`
	Resume  string  `json:"resume,omitempty"`
}

// remote is one connection's worker, or a station's reconnecting client.
type remote struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (e *remote) stop() {
	e.cancel()
	<-e.done
}

// listener is a hub's WebSocket server.
type listener struct {
	address string
	err     error
	server  *http.Server
	cancel  context.CancelFunc
	done    chan struct{}
	conns   sync.WaitGroup
	mu      sync.Mutex
	closing bool
}

func (l *listener) stop() {
	l.cancel()
	<-l.done
}

// ListenAddress is the TCP address a value of --listen names: a port alone
// listens on every interface, and an empty value on the default port.
func ListenAddress(value string) (string, error) {
	if value == "" {
		return ":" + strconv.Itoa(DefaultPort), nil
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		host, port = "", value
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return "", localize.Errorf("net: listen address must be [HOST:]PORT")
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

// RemoteAddress is the URL a hub address names: ws:// when
// it gives no scheme and the path /msx/net when it gives none.
func RemoteAddress(value string) (string, error) {
	if !strings.Contains(value, "://") {
		value = "ws://" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "ws" && u.Scheme != "wss" || u.Hostname() == "" || u.Port() == "" {
		return "", localize.Errorf("net: hub address must be HOST:PORT, ws://HOST:PORT or wss://HOST:PORT")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = Path
	}
	return u.String(), nil
}

// ReadTeacherKey keeps the secret out of profiles and command lines.
func ReadTeacherKey(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(data))
	if key == "" || len(key) > 1024 {
		return "", localize.New("net: teacher key must contain 1..1024 bytes")
	}
	return key, nil
}

// ServeHub runs an independent classroom until cancellation or a server error.
// The ready callback receives the actual bound TCP address.
func ServeHub(ctx context.Context, name string, mode HubMode, value, teacherKey string, ready func(string)) error {
	r := NewRegistry()
	h, err := r.createHub(name, mode)
	if err != nil {
		return err
	}
	h.teacherKey = teacherKey
	l, err := r.listen(ctx, h, value)
	if err != nil {
		return err
	}
	if ready != nil {
		ready(l.address)
	}
	<-l.done
	return l.err
}

// Listen opens the built-in hub owned by this teacher.
func (m *Member) Listen(ctx context.Context, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r := m.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if m.closed || m.hub == nil || m.hub.owner != m {
		return localize.Errorf("net: this station owns no hub")
	}
	if m.hub.listener != nil {
		return localize.Errorf("net: hub %s already listens on %s", m.hub.name, m.hub.listener.address)
	}
	l, err := r.listen(m.ctx, m.hub, value)
	if err == nil {
		m.hub.listener = l
	}
	return err
}

func (r *Registry) listen(ctx context.Context, h *hub, value string) (*listener, error) {
	address, err := ListenAddress(value)
	if err != nil {
		return nil, err
	}
	socket, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return nil, localize.Errorf("net: listen on %s: %w", address, err)
	}
	life, cancel := context.WithCancel(ctx)
	l := &listener{address: socket.Addr().String(), cancel: cancel, done: make(chan struct{})}
	mux := http.NewServeMux()
	track := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			l.mu.Lock()
			if l.closing {
				l.mu.Unlock()
				http.Error(w, "closed", http.StatusServiceUnavailable)
				return
			}
			l.conns.Add(1)
			l.mu.Unlock()
			defer l.conns.Done()
			next.ServeHTTP(w, req)
		})
	}
	mux.Handle(Path, track(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.accept(life, h, w, req)
	})))
	l.server = &http.Server{Handler: mux, ReadHeaderTimeout: helloTimeout, BaseContext: func(net.Listener) context.Context { return life }}
	go func() {
		defer close(l.done)
		stop := context.AfterFunc(life, func() { _ = l.server.Close() })
		err := l.server.Serve(socket)
		stop()
		cancel()
		if !errors.Is(err, http.ErrServerClosed) {
			l.err = err
		}
		l.mu.Lock()
		l.closing = true
		l.mu.Unlock()
		l.conns.Wait()
	}()
	return l, nil
}

// accept runs one station's connection to the hub h.
func (r *Registry) accept(ctx context.Context, h *hub, w http.ResponseWriter, req *http.Request) {
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	if c.Subprotocol() != Subprotocol {
		_ = c.Close(statusRefused, "subprotocol "+Subprotocol+" required")
		return
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(life, func() { _ = c.CloseNow() })
	defer stop()
	c.SetReadLimit(4096)
	greeting, err := readHello(life, c)
	if err != nil {
		_ = c.Close(statusRefused, err.Error())
		return
	}
	e := &remote{cancel: cancel, done: make(chan struct{})}
	defer close(e.done)
	p := newPeer()
	p.remote, p.endpoint, p.state = e, "ws:"+req.RemoteAddr, "connected"
	answer, err := r.occupy(h, p, greeting)
	if err != nil {
		status := statusRefused
		if errors.Is(err, errHubClosed) {
			status = websocket.StatusGoingAway
		}
		_ = c.Close(status, err.Error())
		return
	}
	defer r.release(h, answer.Station, p)
	data, _ := json.Marshal(answer)
	handshake, finish := context.WithTimeout(life, helloTimeout)
	err = c.Write(handshake, websocket.MessageText, data)
	finish()
	if err != nil {
		return
	}
	port := byte(answer.Station)
	r.run(life, c, p, nil, func(f serialstream.Frame) {
		if h.ports[port] == p {
			conductor := f.Source & yamahaP7Bit
			f.Source = port
			if h.mode == HubYamaha {
				f.Source |= conductor
			}
			h.broadcastFrame(p, f)
		}
	})
}

func readHello(ctx context.Context, c *websocket.Conn) (hello, error) {
	ctx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()
	kind, data, err := c.Read(ctx)
	var greeting hello
	if err == nil && kind != websocket.MessageText {
		err = localize.New("the first message must be text")
	}
	if err == nil {
		err = json.Unmarshal(data, &greeting)
	}
	if err != nil {
		return hello{}, localize.New("net: invalid station hello")
	}
	return greeting, nil
}

// occupy reserves the port before the welcome, including teacher handover.
func (r *Registry) occupy(h *hub, p *peer, greeting hello) (welcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	station := greeting.Station
	switch {
	case r.hubs[h.name] != h:
		return welcome{}, errHubClosed
	case greeting.Mode != h.mode:
		return welcome{}, localize.Errorf("net: hub %s is %s, the station requires %s", h.name, h.mode, greeting.Mode)
	case greeting.Role == "teacher":
		if station != 0 || h.owner != nil {
			return welcome{}, localize.New("net: teacher port reserved")
		}
		if h.teacherKey != "" && subtle.ConstantTimeCompare([]byte(h.teacherKey), []byte(greeting.Key)) != 1 {
			return welcome{}, localize.New("net: invalid teacher key")
		}
	case greeting.Role != "student" || station < 0 || station > 15:
		return welcome{}, localize.New("net: expected teacher 0 or student 1..15 (0 for automatic)")
	case station == 0:
		for i := 1; i < len(h.ports); i++ {
			if h.ports[i] == nil {
				station = i
				break
			}
		}
		if station == 0 {
			return welcome{}, localize.New("net: all pupil stations are occupied")
		}
	}
	if previous := h.ports[station]; previous != nil {
		if previous.resume == "" || subtle.ConstantTimeCompare([]byte(previous.resume), []byte(greeting.Resume)) != 1 {
			return welcome{}, localize.Errorf("net: station %d already occupied", station)
		}
		p.resume = previous.resume
		previous.remote.cancel()
	} else {
		p.resume = rand.Text()
	}
	h.ports[station] = p
	h.notifyStations()
	return welcome{Hub: h.name, Mode: h.mode, Station: station, Resume: p.resume}, nil
}

func (r *Registry) release(h *hub, port int, p *peer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h.ports[port] == p {
		h.ports[port] = nil
		h.notifyStations()
	}
}

// presence is coalesced separately from serial data, even when a queue is full.
type presence struct {
	Teacher bool `json:"teacher"`
	Pupils  int  `json:"pupils"`
}

func (h *hub) notifyStations() {
	state := presence{Teacher: h.ports[0] != nil}
	for _, p := range h.ports[1:] {
		if p != nil {
			state.Pupils++
		}
	}
	for _, p := range h.ports {
		if p != nil && p.remote != nil {
			p.status, p.statusPending = state, true
			select {
			case p.wake <- struct{}{}:
			default:
			}
		}
	}
}

// run carries records both ways until the connection ends; deliver is called
// with the registry locked for each received frame.
func (r *Registry) run(ctx context.Context, c *websocket.Conn, p *peer, status func(presence), deliver func(serialstream.Frame)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.SetReadLimit(1 << 20)
	done := make(chan error, 2)
	go func() { defer cancel(); done <- r.send(ctx, c, p) }()
	go func() { defer cancel(); done <- heartbeat(ctx, c, heartbeatInterval, heartbeatTimeout) }()
	err := r.receive(ctx, c, status, deliver)
	cancel()
	workerErr := errors.Join(<-done, <-done)
	if errors.Is(err, context.Canceled) && workerErr != nil {
		return workerErr
	}
	return errors.Join(err, workerErr)
}

func heartbeat(ctx context.Context, c *websocket.Conn, interval, timeout time.Duration) error {
	pings := mono.NewTicker(interval)
	defer pings.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-pings.C:
			ping, cancel := context.WithTimeout(ctx, timeout)
			err := c.Ping(ping)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return localize.Errorf("net: heartbeat: %w", err)
			}
		}
	}
}

func (r *Registry) receive(ctx context.Context, c *websocket.Conn, status func(presence), deliver func(serialstream.Frame)) error {
	var decoder serialstream.Decoder
	for {
		kind, data, err := c.Read(ctx)
		if err != nil {
			return err
		}
		if kind == websocket.MessageText && status != nil {
			var state presence
			if err := json.Unmarshal(data, &state); err != nil {
				return err
			}
			r.mu.Lock()
			status(state)
			r.mu.Unlock()
			continue
		}
		if kind != websocket.MessageBinary {
			_ = c.Close(websocket.StatusUnsupportedData, "records travel in binary messages")
			return localize.New("net: text message after hello")
		}
		r.mu.Lock()
		if ctx.Err() != nil {
			r.mu.Unlock()
			return ctx.Err()
		}
		err = decoder.Feed(data, deliver)
		r.mu.Unlock()
		if err != nil {
			_ = c.Close(websocket.StatusUnsupportedData, err.Error())
			return err
		}
	}
}

func (r *Registry) send(ctx context.Context, c *websocket.Conn, p *peer) error {
	var encoder serialstream.Encoder
	var batch []byte
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-p.wake:
		}
		for {
			batch = batch[:0]
			r.mu.Lock()
			if p.statusPending {
				state := p.status
				p.statusPending = false
				r.mu.Unlock()
				data, _ := json.Marshal(state)
				if err := c.Write(ctx, websocket.MessageText, data); err != nil {
					return err
				}
				continue
			}
			for len(batch) < batchBytes {
				f, ok := p.popFrame()
				if !ok {
					break
				}
				batch = encoder.Append(batch, f)
			}
			r.mu.Unlock()
			if len(batch) == 0 {
				break
			}
			if err := c.Write(ctx, websocket.MessageBinary, batch); err != nil {
				return err
			}
		}
	}
}
