// Package ethernet connects an emulated MAC to an existing Ethernet resource.
package ethernet

import (
	"bytes"
	"context"
	"sync"
	"sync/atomic"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

type frameLink interface {
	Recv([]byte) (int, error)
	Send([]byte) (int, error)
	Close() error
}

type frameTransmission struct {
	frame  []byte
	result chan bool
}

// Port owns one link. Only its workers wait on host I/O. A full queue loses
// whole frames, never partial data, as on a congested Ethernet link.
type Port struct {
	link       frameLink
	tcpip      *netstack
	input      chan []byte
	output     chan frameTransmission
	rawMu      sync.Mutex
	macraw     bool
	listeners  map[*FrameReceiver]struct{}
	configured atomic.Bool
	done       chan struct{}
	cancel     context.CancelFunc
	stop       sync.Once
	shutdown   sync.Once
	workers    sync.WaitGroup
	err        error
}

func OpenTap(opts TapOptions) (*Port, error) {
	link, err := openTap(opts)
	return openBackend("tap", link, err)
}

func OpenVDE(opts VDEOptions) (*Port, error) {
	link, err := openVDE(opts)
	return openBackend("vde", link, err)
}

func OpenUser(opts UserOptions) (*Port, error) {
	link, err := openSlirp(opts)
	return openBackend("user", link, err)
}

func openBackend(kind string, link frameLink, err error) (*Port, error) {
	if err != nil {
		return nil, localize.Errorf("msx: open Ethernet %s: %w", kind, err)
	}
	return openPort(link)
}

func openPort(link frameLink) (*Port, error) {
	net, err := newNetstack()
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &Port{link: link, tcpip: net, input: make(chan []byte, 64), output: make(chan frameTransmission, 64),
		macraw: true, done: make(chan struct{}), cancel: cancel}
	p.workers.Go(p.read)
	p.workers.Go(p.write)
	p.workers.Go(func() { net.transmit(ctx, p.SendFrame) })
	return p, nil
}

func (p *Port) Configure(cfg msx.W5100NetworkConfig) {
	p.tcpip.configure(cfg)
	p.configured.Store(true)
}

func (p *Port) SetMACRAW(active bool) {
	p.rawMu.Lock()
	defer p.rawMu.Unlock()
	if p.macraw && !active {
		for len(p.input) != 0 {
			select {
			case <-p.input:
			default:
			}
		}
	}
	p.macraw = active
}

func (p *Port) OpenSocket(cfg msx.W5100SocketConfig) msx.W5100Socket {
	return p.tcpip.open(cfg)
}

func (p *Port) LinkUp() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *Port) ReceiveFrame() []byte {
	select {
	case frame := <-p.input:
		return frame
	default:
		return nil
	}
}

// FrameReceiver receives its own bounded copy of the incoming frame stream.
// The primary MAC input and other subscribers advance independently.
type FrameReceiver struct {
	port   *Port
	frames chan []byte
}

func (p *Port) SubscribeFrames() *FrameReceiver {
	p.rawMu.Lock()
	defer p.rawMu.Unlock()
	r := &FrameReceiver{port: p, frames: make(chan []byte, 64)}
	if p.listeners == nil {
		p.listeners = make(map[*FrameReceiver]struct{})
	}
	p.listeners[r] = struct{}{}
	return r
}

func (r *FrameReceiver) Receive() []byte {
	select {
	case frame := <-r.frames:
		return frame
	default:
		return nil
	}
}

func (r *FrameReceiver) Close() {
	p := r.port
	p.rawMu.Lock()
	delete(p.listeners, r)
	p.rawMu.Unlock()
}

func (p *Port) SendFrame(frame []byte) bool {
	return p.queueFrame(frameTransmission{frame: frame})
}

// SendFrameResult queues a frame and reports when the link has accepted it.
func (p *Port) SendFrameResult(frame []byte) (<-chan bool, bool) {
	result := make(chan bool, 1)
	return result, p.queueFrame(frameTransmission{frame: frame, result: result})
}

func (p *Port) WaitFrame(ctx context.Context, result <-chan bool) bool {
	select {
	case sent := <-result:
		return sent
	case <-p.done:
		select {
		case sent := <-result:
			return sent
		default:
			return false
		}
	case <-ctx.Done():
		return false
	}
}

func (p *Port) queueFrame(frame frameTransmission) bool {
	if !p.LinkUp() {
		return false
	}
	select {
	case p.output <- frame:
		return true
	default:
		return false
	}
}

func (p *Port) read() {
	// One extra byte distinguishes oversize/truncated frames from valid ones.
	var buf [1515]byte
	for p.LinkUp() {
		n, err := p.link.Recv(buf[:])
		if err != nil {
			p.disconnect()
			return
		}
		if n < 14 || n >= len(buf) {
			continue
		}
		if p.configured.Load() {
			p.tcpip.inject(buf[:n])
		}
		p.rawMu.Lock()
		if p.macraw && len(p.input) < cap(p.input) {
			p.input <- bytes.Clone(buf[:n])
		}
		for r := range p.listeners {
			if len(r.frames) < cap(r.frames) {
				r.frames <- bytes.Clone(buf[:n])
			}
		}
		p.rawMu.Unlock()
	}
}

func (p *Port) write() {
	for p.LinkUp() {
		select {
		case <-p.done:
			return
		case frame := <-p.output:
			n, err := p.link.Send(frame.frame)
			ok := err == nil && n == len(frame.frame)
			if frame.result != nil {
				frame.result <- ok
			}
			if !ok {
				p.disconnect()
				return
			}
		}
	}
}

func (p *Port) disconnect() {
	p.stop.Do(func() {
		close(p.done)
		p.cancel()
		p.err = p.link.Close()
	})
}

func (p *Port) Close() error {
	p.disconnect()
	p.workers.Wait()
	p.shutdown.Do(p.tcpip.close)
	return p.err
}
