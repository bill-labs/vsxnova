//go:build msxqt

package main

import (
	"go.one-one.info/emulation/byteport"
	"go.one-one.info/emulation/serialstream"
)

// qtMIDIKeyboardPort is owned by the machine lane under qtGuest.mu.
// The guest's serial device clocks the bytes provided by Receive.
type qtMIDIKeyboardPort struct {
	output     *midiAudio
	queue      [768]byte
	head, size int
	held       map[uint16]struct{}
}

func (p *qtMIDIKeyboardPort) note(channel, note, velocity byte) bool {
	key := uint16(channel)<<8 | uint16(note)
	_, held := p.held[key]
	if velocity == 0 {
		if held {
			p.enqueue(0x80|channel, note, 0)
			delete(p.held, key)
		}
		return true
	}
	if held {
		return true
	}
	// Reserve room for every accepted note's release, even if the guest
	// temporarily stops reading MIDI IN.
	if p.size+3+3*(len(p.held)+1) > len(p.queue) {
		return false
	}
	p.enqueue(0x90|channel, note, velocity)
	if p.held == nil {
		p.held = make(map[uint16]struct{})
	}
	p.held[key] = struct{}{}
	return true
}

func (p *qtMIDIKeyboardPort) release() {
	for key := range p.held {
		p.enqueue(0x80|byte(key>>8), byte(key), 0)
	}
	clear(p.held)
}

func (p *qtMIDIKeyboardPort) enqueue(message ...byte) {
	for _, value := range message {
		p.queue[(p.head+p.size)%len(p.queue)] = value
		p.size++
	}
}

func (p *qtMIDIKeyboardPort) Receive() (byteport.Word, bool) {
	if p.size == 0 {
		return byteport.Word{}, false
	}
	word := byteport.Word{Valid: true, Data: p.queue[p.head]}
	p.head = (p.head + 1) % len(p.queue)
	p.size--
	return word, true
}

func (p *qtMIDIKeyboardPort) Send(word byteport.Word) bool {
	return p.output != nil && p.output.Send(word)
}

func (p *qtMIDIKeyboardPort) SendAt(word byteport.Word, end, duration uint64) bool {
	return p.output != nil && p.output.SendAt(word, end, duration)
}

func (p *qtMIDIKeyboardPort) ResetOutput() {
	if p.output != nil {
		p.output.ResetOutput()
	}
}

func (*qtMIDIKeyboardPort) ReceiveFrame() (serialstream.Frame, bool) {
	return serialstream.Frame{}, false
}
