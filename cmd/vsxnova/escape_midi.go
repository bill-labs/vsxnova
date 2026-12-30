package main

import (
	"context"
	"errors"
	"slices"

	"go.one-one.info/vsxnova/internal/hostaudio"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
	"go.one-one.info/vsxnova/internal/midihost/receiver"
	"go.one-one.info/pcm"
)

const escapeMIDIQueueSize = 1024
const escapeMIDITicksPerSecond = 10_000_000

var errEscapeMIDIMessage = localize.New("invalid MIDI message")

// escapeMIDIPort owns a queue and the notes it started on the machine's MIDI
// route. The route lock protects the queue and the shared playback clock.
type escapeMIDIPort struct {
	grant           *escapeAudioGrant
	origin          uint64
	queue           [escapeMIDIQueueSize]escapeMIDIEvent
	head, count     int
	notes           [16][128]bool
	sustain         [16]bool
	release, closed bool
	blocked         bool
	err             error
}

type escapeMIDIEvent struct {
	frame   uint64
	message uint32
	sysex   []byte
}

func (g *escapeAudioGrant) openMIDI(ctx context.Context, rate uint32) (*escapeMIDIPort, error) {
	a := g.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.closed || !a.midiAvailable || rate != 0 && rate != a.rate {
		return nil, hostaudio.ErrUnavailable
	}
	if len(a.midi) >= escapeVoiceLimit {
		return nil, hostaudio.ErrVoiceLimit
	}
	p := &escapeMIDIPort{grant: g, origin: a.rendered}
	a.midi = append(a.midi, p)
	return p, nil
}

func (p *escapeMIDIPort) frame(at uint64) uint64 {
	if at == midihost.Now {
		return p.grant.route.rendered
	}
	rate := uint64(p.grant.route.rate)
	seconds, fraction := at/escapeMIDITicksPerSecond, at%escapeMIDITicksPerSecond
	return p.origin + seconds*rate + (fraction*rate+escapeMIDITicksPerSecond-1)/escapeMIDITicksPerSecond
}

func (p *escapeMIDIPort) enqueueRoom(count int) error {
	if p.grant.route.closed || !p.grant.route.midiAvailable || p.closed {
		return hostaudio.ErrUnavailable
	}
	if count > len(p.queue)-p.count {
		return hostaudio.ErrFull
	}
	return p.err
}

func (p *escapeMIDIPort) enqueue(event escapeMIDIEvent) {
	i := p.count
	for i > 0 {
		prev := p.queue[(p.head+i-1)%len(p.queue)]
		if prev.frame <= event.frame {
			break
		}
		p.queue[(p.head+i)%len(p.queue)] = prev
		i--
	}
	p.queue[(p.head+i)%len(p.queue)] = event
	p.count++
}

func (p *escapeMIDIPort) Send(events []midihost.Event) error {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := p.enqueueRoom(len(events)); err != nil {
		return err
	}
	for _, event := range events {
		status := byte(event.Message)
		singleDataByte := status&0xe0 == 0xc0
		if event.Reserved != 0 || event.Message&0xff808000 != 0 ||
			status < 0x80 || status >= 0xf0 || singleDataByte && event.Message>>16 != 0 {
			return errEscapeMIDIMessage
		}
	}
	for _, event := range events {
		p.enqueue(escapeMIDIEvent{frame: p.frame(event.Time), message: event.Message})
	}
	return nil
}

func (p *escapeMIDIPort) SysEx(at uint64, payload []byte) error {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := p.enqueueRoom(1); err != nil {
		return err
	}
	frame := p.frame(at)
	if len(payload) == 0 || len(payload) > 4096 {
		return errEscapeMIDIMessage
	}
	for _, b := range payload {
		if b >= 0x80 {
			return errEscapeMIDIMessage
		}
	}
	p.enqueue(escapeMIDIEvent{frame: frame, sysex: slices.Clone(payload)})
	return nil
}

func (p *escapeMIDIPort) position() (at uint64, queued uint32, err error) {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.midiAvailable || p.closed {
		return 0, 0, hostaudio.ErrUnavailable
	}
	return midiFrameTime(a.rendered-p.origin, a.rate), uint32(p.count), p.err
}

func (p *escapeMIDIPort) resetLocked() {
	clear(p.queue[:])
	p.head, p.count = 0, 0
	p.release = true
}

func (p *escapeMIDIPort) reset() error {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.midiAvailable || p.closed {
		return hostaudio.ErrUnavailable
	}
	p.resetLocked()
	p.err = nil
	return nil
}

func (p *escapeMIDIPort) Close() error {
	a := p.grant.route
	a.mu.Lock()
	defer a.mu.Unlock()
	p.resetLocked()
	p.closed = true
	return nil
}

func midiFrameTime(frame uint64, rate uint32) uint64 {
	return pcm.MulDiv64(frame, escapeMIDITicksPerSecond, uint64(rate))
}

// Playback calls these methods with the route lock held.
func (a *escapeAudio) prepareMIDI(synth receiver.PacketSynth, frame uint64) {
	for _, p := range a.midi {
		p.blocked = false
		if p.release {
			p.releaseNotes(synth, midiFrameTime(frame, a.rate))
		}
	}
	a.midi = slices.DeleteFunc(a.midi, func(p *escapeMIDIPort) bool { return p.closed && !p.release })
}

func (a *escapeAudio) nextMIDI(until uint64) *escapeMIDIPort {
	var next *escapeMIDIPort
	for _, p := range a.midi {
		if p.count != 0 && !p.blocked && !p.release && p.queue[p.head].frame <= until {
			next, until = p, p.queue[p.head].frame
		}
	}
	return next
}

func (p *escapeMIDIPort) play(synth receiver.PacketSynth, now uint64) {
	event := p.queue[p.head]
	at := midiFrameTime(max(now, event.frame), p.grant.route.rate)
	if event.sysex != nil {
		p.err = synth.SendSysEx(at, event.sysex)
	} else {
		p.err = synth.SendMessage(at, event.message)
		if p.err == nil {
			ch, data := event.message&15, event.message>>8&127
			switch event.message & 0xf0 {
			case 0x80:
				p.notes[ch][data] = false
			case 0x90:
				p.notes[ch][data] = event.message>>16 != 0
			case 0xb0:
				if data == 64 {
					p.sustain[ch] = event.message>>16 >= 64
				}
			}
		}
	}
	if errors.Is(p.err, midihost.StatusTryAgain) {
		p.err = nil
		p.blocked = true
		return
	}
	p.queue[p.head] = escapeMIDIEvent{}
	p.head = (p.head + 1) % len(p.queue)
	p.count--
	if p.err != nil {
		p.resetLocked()
	}
}

func (p *escapeMIDIPort) releaseNotes(synth receiver.PacketSynth, at uint64) {
	for ch := range p.notes {
		if p.sustain[ch] {
			if errors.Is(synth.SendMessage(at, uint32(0xb0|ch)|64<<8), midihost.StatusTryAgain) {
				return
			}
			p.sustain[ch] = false
		}
		for note, active := range p.notes[ch] {
			if active {
				if errors.Is(synth.SendMessage(at, uint32(0x80|ch)|uint32(note)<<8), midihost.StatusTryAgain) {
					return
				}
				p.notes[ch][note] = false
			}
		}
	}
	p.release = false
}
