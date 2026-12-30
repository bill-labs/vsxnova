// Package serialhost connects guest serial adapters to raw host byte streams.
package serialhost

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.one-one.info/clock/mono"
	"go.one-one.info/emulation/byteport"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.bug.st/serial"
)

type transmitter struct{ queue chan byte }

// The machine never waits for a client, a modem query or a host write.
// Each live connection owns a fresh output queue. Bytes sent while the
// cable is disconnected cannot leak to a future client.
type Port struct {
	input   chan byteport.Word
	ready   chan struct{}
	tx      atomic.Pointer[transmitter]
	lines   atomic.Uint32
	outputs atomic.Uint32
	changed chan struct{}
	loop    bool
	cancel  context.CancelFunc
	done    chan struct{}
}

const queueSize = 4096
const connected = msx.SerialCTS | msx.SerialDSR | msx.SerialDCD

func Open(ctx context.Context, cfg Config) (*Port, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Backend == "" {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	p := &Port{
		input:   make(chan byteport.Word, queueSize),
		ready:   make(chan struct{}, 1),
		changed: make(chan struct{}, 1),
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	var serve func()
	switch cfg.Backend {
	case "loopback":
		p.loop = true
		p.lines.Store(uint32(connected))
		serve = func() { <-ctx.Done() }
	case "serial":
		mode, _ := cfg.mode() // validated above
		dev, err := serial.Open(cfg.Device, &mode)
		if err != nil {
			cancel()
			return nil, localize.Errorf("open serial port %s: %w", cfg.Device, err)
		}
		serve = func() { p.transfer(ctx, dev) }
	case "tcp-listen", "unix-listen":
		network := strings.TrimSuffix(cfg.Backend, "-listen")
		listener, err := (&net.ListenConfig{}).Listen(ctx, network, cfg.Address)
		if err != nil {
			cancel()
			return nil, err
		}
		serve = func() {
			defer listener.Close()
			stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
			defer stop()
			for ctx.Err() == nil {
				c, err := listener.Accept()
				if err != nil {
					return
				}
				p.transfer(ctx, c)
			}
		}
	default:
		serve = func() {
			dialer := net.Dialer{Timeout: 3 * time.Second}
			for ctx.Err() == nil {
				c, err := dialer.DialContext(ctx, cfg.Backend, cfg.Address)
				if err == nil {
					p.transfer(ctx, c)
				}
				select {
				case <-ctx.Done():
					return
				case <-mono.After(2 * time.Second):
				}
			}
		}
	}
	go func() {
		defer close(p.done)
		defer p.lines.Store(0)
		defer cancel()
		serve()
	}()
	return p, nil
}

func (p *Port) Close() error {
	p.cancel()
	<-p.done
	return nil
}

func (p *Port) InputLines() msx.SerialInputLines { return msx.SerialInputLines(p.lines.Load()) }

func (p *Port) SetOutputLines(lines msx.SerialOutputLines) {
	if p.outputs.Swap(uint32(lines)) != uint32(lines) {
		select {
		case p.changed <- struct{}{}:
		default:
		}
	}
}

// Arm before checking the receive queue. The scheduler uses InputWake so
// its outer wait cannot clear an edge from a byte that just arrived.
func (p *Port) InputReady() <-chan struct{} {
	select {
	case <-p.ready:
	default:
	}
	return p.ready
}

func (p *Port) InputWake() <-chan struct{} { return p.ready }

// InputPending reports queued words without consuming the wake or the data.
func (p *Port) InputPending() bool { return p.PendingInputWords() != 0 }

// PendingInputWords snapshots the available prefix for a classroom CPU budget.
func (p *Port) PendingInputWords() int { return len(p.input) }

func (p *Port) notify() {
	select {
	case p.ready <- struct{}{}:
	default:
	}
}

func (p *Port) Send(w byteport.Word) bool {
	if p.loop {
		if p.lines.Load() == 0 {
			return false
		}
		select {
		case p.input <- w:
			p.notify()
			return true
		default:
			return false
		}
	}
	tx := p.tx.Load()
	if tx == nil || !w.Valid {
		return false
	}
	select {
	case tx.queue <- w.Data:
		return true
	default:
		return false
	}
}

func (p *Port) Receive() (byteport.Word, bool) {
	select {
	case w := <-p.input:
		return w, true
	default:
		return byteport.Word{}, false
	}
}

func (p *Port) transfer(ctx context.Context, conn io.ReadWriteCloser) {
	ctx, cancel := context.WithCancel(ctx)
	writer := &transmitter{queue: make(chan byte, queueSize)}
	tx := writer.queue
	var workers sync.WaitGroup
	p.tx.Store(writer)
	if device, ok := conn.(serial.Port); ok {
		workers.Go(func() { p.modem(ctx, device) })
	} else {
		p.lines.Store(uint32(connected))
	}
	workers.Go(func() {
		defer cancel()
		var data [1024]byte
		for ctx.Err() == nil {
			n, err := conn.Read(data[:])
			for _, b := range data[:n] {
				select {
				case p.input <- byteport.Word{Valid: true, Data: b}:
					p.notify()
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	})
	workers.Go(func() {
		defer cancel()
		var data [256]byte
		for {
			select {
			case <-ctx.Done():
				return
			case data[0] = <-tx:
				n := min(len(data), len(tx)+1)
				for i := 1; i < n; i++ {
					data[i] = <-tx
				}
				for buf := data[:n]; len(buf) > 0; {
					count, err := conn.Write(buf)
					if err != nil || count == 0 {
						return
					}
					buf = buf[count:]
				}
			}
		}
	})
	<-ctx.Done()
	p.tx.Store(nil)
	_ = conn.Close()
	workers.Wait()
	p.lines.Store(0)
}

func (p *Port) modem(ctx context.Context, dev serial.Port) {
	poll := mono.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	var previous msx.SerialOutputLines
	initial := true
	for ctx.Err() == nil {
		out := msx.SerialOutputLines(p.outputs.Load())
		if initial || (out^previous)&msx.SerialDTR != 0 {
			_ = dev.SetDTR(out&msx.SerialDTR != 0)
		}
		if initial || (out^previous)&msx.SerialRTS != 0 {
			_ = dev.SetRTS(out&msx.SerialRTS != 0)
		}
		previous, initial = out, false
		lines := connected
		if bits, err := dev.GetModemStatusBits(); err == nil {
			lines = 0
			if bits.CTS {
				lines |= msx.SerialCTS
			}
			if bits.DSR {
				lines |= msx.SerialDSR
			}
			if bits.DCD {
				lines |= msx.SerialDCD
			}
			if bits.RI {
				lines |= msx.SerialRI
			}
		}
		p.lines.Store(uint32(lines))
		select {
		case <-ctx.Done():
			return
		case <-p.changed:
		case <-poll.C:
		}
	}
}
