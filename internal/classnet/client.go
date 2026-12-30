package classnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"go.one-one.info/clock/mono"
	"github.com/coder/websocket"
	"go.one-one.info/emulation/serialstream"
	"go.one-one.info/vsxnova/internal/localize"
)

const (
	dialTimeout   = 2 * time.Second
	firstRetry    = 5 * time.Second
	maxRetryDelay = 30 * time.Second
)

type refusedLink struct{ reason string }

func (e *refusedLink) Error() string { return e.reason }

// RandomStudentStation selects a local station for a pupil starting offline.
func RandomStudentStation() int { return 1 + rand.IntN(15) }

// Connect starts the station's transport. For an automatic station it waits
// for the first handshake or offline selection.
func (m *Member) Connect(target string) error {
	return m.ConnectToHub(target, "", nil)
}

// ConnectToHub joins a classroom using the station's configured role.
func (m *Member) ConnectToHub(target, teacherKey string, report func(station int, state string)) error {
	address, err := RemoteAddress(target)
	if err != nil {
		return err
	}
	r := m.registry
	r.mu.Lock()
	if m.closed || m.peer != nil {
		r.mu.Unlock()
		return localize.Errorf("net: station closed or already connected")
	}
	if m.station != 0 && teacherKey != "" {
		r.mu.Unlock()
		return localize.Errorf("net: only a teacher can use a teacher key")
	}
	life, cancel := context.WithCancel(m.ctx)
	e := &remote{cancel: cancel, done: make(chan struct{})}
	up := newPeer()
	up.remote, up.endpoint, up.state = e, address, "connecting"
	m.peer, m.uplink = newPeer(), up
	m.peer.member = m
	greeting := hello{Role: "student", Station: max(0, m.station), Mode: m.mode}
	if m.station == 0 {
		greeting.Role, greeting.Key = "teacher", teacherKey
	}
	var ready chan struct{}
	if m.station == AutomaticStation {
		ready = make(chan struct{})
	}
	r.mu.Unlock()
	go func() {
		defer close(e.done)
		m.dial(life, up, greeting, ready, report)
	}()
	if ready != nil {
		<-ready
		return life.Err()
	}
	return nil
}

// dial tries immediately after losing a live connection. Failed handshakes
// increase the retry delay. A refusal from the hub ends the worker.
func (m *Member) dial(ctx context.Context, up *peer, greeting hello, ready chan struct{}, report func(int, string)) {
	r := m.registry
	defer func() {
		if ready != nil {
			close(ready)
		}
	}()
	publish := func(state string, answer welcome) {
		r.mu.Lock()
		if m.station == AutomaticStation {
			m.station = answer.Station
			if m.station == 0 {
				m.station = RandomStudentStation()
			}
			greeting.Station = m.station
		}
		up.status = presence{}
		if answer.Resume != "" {
			greeting.Resume = answer.Resume
			// Start a new serial epoch after discarding output from the outage.
			up.clear()
			m.producer = serialstream.Producer{Source: m.streamSource()}
			up.hub = answer.Hub
		}
		changed := up.state != state
		up.state = state
		r.mu.Unlock()
		if changed && report != nil {
			report(greeting.Station, state)
		}
	}
	var delay time.Duration
	for ctx.Err() == nil {
		c, answer, err := dialHub(ctx, up.endpoint, greeting)
		switch {
		case err == nil:
			publish("connected", answer)
		case ctx.Err() != nil:
			return
		default:
			var refusal *refusedLink
			if errors.As(err, &refusal) {
				publish("refused: "+refusal.reason, welcome{})
				return
			}
			publish("unreachable: "+err.Error(), welcome{})
		}
		if ready != nil {
			close(ready)
			ready = nil
		}
		if err == nil {
			err = r.run(ctx, c, up, func(state presence) { up.status = state }, func(f serialstream.Frame) {
				if m.uplink == up && m.peer != nil {
					m.receiveWire(m.peer, f)
				}
			})
			_ = c.CloseNow()
			if ctx.Err() != nil {
				return
			}
			var closed websocket.CloseError
			if errors.As(err, &closed) && closed.Code == statusRefused {
				publish("refused: "+closed.Reason, welcome{})
				return
			}
			publish(fmt.Sprintf("disconnected: %v", err), welcome{})
			delay = 0
			continue
		}

		delay = min(max(delay*2, firstRetry), maxRetryDelay)
		spread := delay / 5
		wait := delay - spread + time.Duration(rand.Int64N(int64(spread)+1))
		select {
		case <-ctx.Done():
			return
		case <-mono.After(wait):
		}
	}
}

func dialHub(ctx context.Context, address string, greeting hello) (*websocket.Conn, welcome, error) {
	attempt, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	c, _, err := websocket.Dial(attempt, address, &websocket.DialOptions{Subprotocols: []string{Subprotocol}})
	if err != nil {
		return nil, welcome{}, err
	}
	answer, err := exchangeStation(attempt, c, greeting)
	if err != nil {
		_ = c.CloseNow()
		return nil, welcome{}, err
	}
	return c, answer, nil
}

func exchangeStation(ctx context.Context, c *websocket.Conn, greeting hello) (welcome, error) {
	if c.Subprotocol() != Subprotocol {
		return welcome{}, &refusedLink{"hub must speak " + Subprotocol}
	}

	data, _ := json.Marshal(greeting)
	if err := c.Write(ctx, websocket.MessageText, data); err != nil {
		return welcome{}, err
	}
	kind, data, err := c.Read(ctx)
	if err != nil {
		var closed websocket.CloseError
		if errors.As(err, &closed) && closed.Code == statusRefused {
			return welcome{}, &refusedLink{closed.Reason}
		}
		return welcome{}, err
	}
	var answer welcome
	if kind != websocket.MessageText || json.Unmarshal(data, &answer) != nil {
		return welcome{}, &refusedLink{"invalid hub welcome"}
	}
	if answer.Mode != greeting.Mode {
		return welcome{}, &refusedLink{fmt.Sprintf("hub %s is %s, expected %s", answer.Hub, answer.Mode, greeting.Mode)}
	}
	if greeting.Role == "teacher" {
		if answer.Station != 0 {
			return welcome{}, &refusedLink{"hub did not assign teacher station 0"}
		}
	} else if answer.Station < 1 || answer.Station > 15 || greeting.Station != 0 && answer.Station != greeting.Station {
		return welcome{}, &refusedLink{fmt.Sprintf("hub returned invalid station %d", answer.Station)}
	}
	if answer.Resume == "" {
		return welcome{}, &refusedLink{"hub did not return a resume token"}
	}
	return answer, nil
}
