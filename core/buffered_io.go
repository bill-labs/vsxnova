package msx

import "encoding/binary"

const (
	BufferedIOCapacity = 4096 + 8
	bufferedIOVersion  = 1
	bufferedIOChannels = 4
	bufferedHeader     = 4
)

const (
	bufferedIdle byte = iota
	bufferedInput
	bufferedBusy
	bufferedReady
)

const (
	bufferedOpen byte = iota + 1
	bufferedClose
	bufferedBegin
	bufferedSubmit
	bufferedRelease
)

const (
	BufferedOK byte = iota
	BufferedInvalid
	BufferedUnsupported
	BufferedUnavailable
	BufferedNoData
	BufferedNoSpace
	BufferedNotFound
	BufferedIOError
	BufferedProtected
	BufferedBounds
	BufferedMediaChanged
)

// BufferedChannel owns the endpoint resources associated with one I/O channel.
// Requests and replies use private host byte slices. Complete on the machine
// lane, either immediately or through QueueHostIO.
type BufferedChannel interface {
	Request(*Machine, byte, []byte, func(byte, []byte))
	Close()
}

// BufferedIO exposes a versioned, bounded byte stream over switched I/O. Each
// channel has independent request, completion and transfer state.
type BufferedIO struct {
	open     func() BufferedChannel
	selected byte
	channels [bufferedIOChannels + 1]*bufferedTransfer
}

type bufferedTransfer struct {
	channel BufferedChannel
	state   byte
	buffer  []byte
	cursor  int
	invalid bool
	serial  uint64
}

func NewBufferedIO(open func() BufferedChannel) *BufferedIO {
	return &BufferedIO{open: open}
}

func (p *BufferedIO) Close() {
	for id, t := range p.channels {
		if t != nil {
			p.channels[id] = nil
			t.channel.Close()
		}
	}
	p.selected = 0
}

func (p *BufferedIO) ReadSwitched(_ *Machine, port byte) byte {
	t := p.channels[p.selected]
	switch port {
	case 0x41:
		return bufferedIOVersion
	case 0x42:
		if t != nil {
			return t.state
		}
	case 0x43:
		if t != nil && t.state == bufferedReady && t.cursor < len(t.buffer) {
			b := t.buffer[t.cursor]
			t.cursor++
			return b
		}
	case 0x44:
		return p.selected
	case 0x45:
		return BufferedIOCapacity & 0xff
	case 0x46:
		return BufferedIOCapacity >> 8
	}
	return 0xff
}

func (p *BufferedIO) WriteSwitched(m *Machine, port, value byte) {
	switch port {
	case 0x42:
		p.control(m, value)
	case 0x43:
		t := p.channels[p.selected]
		if t != nil && t.state == bufferedInput {
			if len(t.buffer) == bufferedHeader+BufferedIOCapacity {
				t.invalid = true
			} else {
				t.buffer = append(t.buffer, value)
			}
		}
	case 0x44:
		p.selected = 0
		if value <= bufferedIOChannels && p.channels[value] != nil {
			p.selected = value
		}
	}
}

func (p *BufferedIO) control(m *Machine, command byte) {
	if command == bufferedOpen {
		p.selected = 0
		for id := byte(1); id <= bufferedIOChannels; id++ {
			if p.channels[id] == nil {
				p.channels[id] = &bufferedTransfer{
					channel: p.open(),
					buffer:  make([]byte, 0, bufferedHeader+BufferedIOCapacity),
				}
				p.selected = id
				return
			}
		}
		return
	}
	id := p.selected
	t := p.channels[id]
	if t == nil {
		return
	}
	switch command {
	case bufferedClose:
		p.channels[id], p.selected = nil, 0
		t.channel.Close()
	case bufferedBegin:
		if t.state == bufferedIdle {
			t.state, t.buffer, t.cursor, t.invalid = bufferedInput, t.buffer[:0], 0, false
		}
	case bufferedSubmit:
		if t.state != bufferedInput {
			return
		}
		body := t.buffer
		if t.invalid || len(body) < bufferedHeader || body[1] != 0 || int(binary.LittleEndian.Uint16(body[2:])) != len(body)-bufferedHeader {
			t.reply(BufferedInvalid, nil)
			return
		}
		t.state = bufferedBusy
		t.serial++
		serial := t.serial
		t.channel.Request(m, body[0], body[bufferedHeader:], func(result byte, data []byte) {
			if p.channels[id] == t && t.state == bufferedBusy && t.serial == serial {
				t.reply(result, data)
			}
		})
	case bufferedRelease:
		if t.state == bufferedReady || t.state == bufferedInput {
			t.state, t.buffer = bufferedIdle, t.buffer[:0]
		}
	}
}

func (t *bufferedTransfer) reply(result byte, data []byte) {
	if len(data) > BufferedIOCapacity {
		result, data = BufferedIOError, nil
	}
	// Output may use the input backing storage. Move the payload before
	// overwriting the header.
	t.buffer = t.buffer[:bufferedHeader+len(data)]
	copy(t.buffer[bufferedHeader:], data)
	t.buffer[0], t.buffer[1] = result, 0
	binary.LittleEndian.PutUint16(t.buffer[2:], uint16(len(data)))
	t.state, t.cursor = bufferedReady, 0
}
