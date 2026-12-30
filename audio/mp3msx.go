package audio

import (
	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

// MP3Decoder is the stream decoder behind an MP3MSX cartridge. The decoder
// copies input before Feed returns. ReadFrame returns interleaved signed-16
// components and the MPEG header. A zero count asks for more input.
type MP3Decoder interface {
	Feed(encoded []byte)
	ReadFrame(dst []int16) (count int, rate uint32, channels int, header uint32)
	Reset()
	Close() error
}

const (
	mp3FIFOSize     = 3584
	mp3PlaybackRate = 48_000
	mp3AudioFIFO    = 512 // VS1011e audio FIFO, in sample frames.
	mp3RegMode      = 0
	mp3RegStatus    = 1
	mp3RegTime      = 4
	mp3RegRate      = 5
	mp3RegHDAT0     = 8
	mp3RegHDAT1     = 9
	mp3RegVolume    = 11
	mp3SoftReset    = 0x04
	mp3IRQEnable    = 0x4000
	mp3SelectAUX    = 0x8000
	mp3IRQInterval  = masterclock.Numerator / (1000 * masterclock.Denominator)
)

var mp3DecoderGain = func() (gain [256]float64) {
	// SCI_VOL code FFh mutes the corresponding channel.
	for attenuation := range 255 {
		gain[attenuation] = sn.FloatPow(10, -float64(attenuation)/40)
	}
	return
}()

type mp3Frame struct {
	samples       [2304]int16
	end, channels int
	rate, header  uint32
}

// MP3MSX models the Sunrise cartridge's byte stream and control buses. Only
// the decoder consumes compressed data and provides native PCM frames.
type MP3MSX struct {
	decoder                             MP3Decoder
	fifo                                [mp3FIFOSize]byte
	head, queued                        int
	regs                                [32]uint16
	regData                             [256]byte
	regCount, readPointer               int
	booting, registerMode, request, irq bool
	busyUntil                           uint64
	i2c                                 mp3I2C

	masterTick, frames, played uint64
	current, next              *mp3Frame
	at                         int
	phase                      uint32
	needInput                  bool
	decoderGain                [2]float64
	output                     *mp3Output
}

func NewMP3MSX(decoder MP3Decoder) *MP3MSX {
	p := &MP3MSX{decoder: decoder, current: &mp3Frame{}, next: &mp3Frame{}}
	p.reset()
	return p
}

func (p *MP3MSX) Close() error { return p.decoder.Close() }

func (p *MP3MSX) resetStream() {
	p.decoder.Reset()
	p.head, p.queued, p.at = 0, 0, 0
	p.current.end, p.next.end = 0, 0
	p.phase, p.played = 0, 0
	p.needInput = true
	if p.output != nil {
		p.output.reset(p.masterTick)
	}
}

func (p *MP3MSX) reset() {
	p.resetStream()
	p.regCount, p.readPointer = 0, 0
	p.registerMode, p.request, p.irq = false, false, false
	p.booting = true
	p.busyUntil = 0
	p.regs = [32]uint16{0, 0x0020, 0, 0x1800, 0, 44101}
	p.decoderGain = [2]float64{1, 1}
	p.i2c.reset()
	if p.output != nil {
		p.output.tone = mp3Tone{}
	}
}

func (p *MP3MSX) Read(port byte, now uint64) byte {
	p.Advance(now)
	switch port {
	case 0x22:
		ptr := p.readPointer
		p.readPointer = (ptr + 1) & 127
		if ptr >= 64 {
			return 0 // The VS1011 user-code window is separate from SCI registers.
		}
		return byte(p.regs[ptr/2] >> (8 * (1 - ptr%2)))
	case 0x23:
		status := byte(p.readPointer/2) & 15
		if p.request {
			status |= 0x80
		}
		if now < p.busyUntil {
			status |= 0x10
		}
		return status
	case 0x24, 0x25, 0x26, 0x27:
		return p.i2c.read(port)
	default:
		return 0xff
	}
}

func (p *MP3MSX) Write(port, value byte, now uint64) {
	switch port {
	case 0x21:
		p.Advance(now)
		p.reset()
	case 0x22:
		p.irq = false
		if p.booting {
			p.booting = value == 0xaa
			return
		}
		if p.registerMode {
			if p.regCount < len(p.regData) {
				p.regData[p.regCount] = value
				p.regCount++
			}
		} else {
			if p.queued == 0 && p.at == p.current.end {
				p.Advance(now)
			}
			if p.queued < len(p.fifo) {
				p.fifo[(p.head+p.queued)%len(p.fifo)] = value
				p.queued++
				p.updateRequest()
			}
		}
	case 0x23:
		p.Advance(now)
		p.selectRegisters(value, now)
	case 0x25, 0x26:
		p.i2c.write(port, value, false)
	case 0x27:
		p.Advance(now)
		p.i2c.write(port, value, p.regs[mp3RegMode]&mp3SelectAUX != 0)
		if p.output != nil {
			p.output.tone.configure(p.output.rate, &p.i2c.mixers[0])
		}
	}
}

func (p *MP3MSX) selectRegisters(value byte, now uint64) {
	p.registerMode = value&0x40 != 0
	if p.registerMode && value&0x80 != 0 {
		index := value & 31
		for i := 0; i+1 < p.regCount; i += 2 {
			word := uint16(p.regData[i])<<8 | uint16(p.regData[i+1])
			p.writeRegister(index, word)
			if value&0x20 == 0 {
				index = (index + 1) & 31
			}
		}
		p.regCount = 0
		p.busyUntil = now + mp3IRQInterval/4
	} else {
		p.regCount = 0
	}
	if !p.registerMode && value&31 == 31 {
		p.readPointer = 64 // Spectrum read window.
	} else {
		p.readPointer = int(value&31) * 2
	}
}

func (p *MP3MSX) writeRegister(index byte, value uint16) {
	switch index {
	case mp3RegMode:
		wasEnabled := p.IRQEnabled()
		if value&mp3SoftReset != 0 {
			p.resetStream()
			p.irq = false
			p.regs[mp3RegTime], p.regs[mp3RegHDAT0], p.regs[mp3RegHDAT1] = 0, 0, 0
		}
		p.regs[index] = value &^ mp3SoftReset
		if value&mp3IRQEnable == 0 {
			p.irq = false
		}
		p.updateRequest()
		if p.IRQEnabled() && !wasEnabled && p.request {
			p.irq = true
		}
	case mp3RegStatus:
		p.regs[index] = value&^0x70 | p.regs[index]&0x70
		p.updateRequest()
	case mp3RegTime:
		p.played = uint64(value) * mp3PlaybackRate
		p.regs[index] = value
	case mp3RegVolume:
		p.regs[index] = value
		for channel, attenuation := range [2]byte{byte(value >> 8), byte(value)} {
			p.decoderGain[channel] = mp3DecoderGain[attenuation]
		}
	case mp3RegHDAT0, mp3RegHDAT1:
		// MPEG header registers are read-only.
	default:
		p.regs[index] = value
	}
}

func (p *MP3MSX) updateRequest() {
	threshold := int(p.regs[mp3RegStatus]>>8&15) * 256
	previous := p.request
	switch {
	case threshold == 0, p.queued >= threshold+512:
		p.request = false
	case p.queued < threshold:
		p.request = true
	}
	if !previous && p.request && p.IRQEnabled() {
		p.irq = true
	}
}

func (p *MP3MSX) IRQEnabled() bool { return p.regs[mp3RegMode]&mp3IRQEnable != 0 }

func (p *MP3MSX) InterruptPending(now uint64) bool {
	if !p.IRQEnabled() {
		return false
	}
	p.Advance(now)
	return p.irq
}

func (p *MP3MSX) AcknowledgeIRQ() { p.irq = false }

func (p *MP3MSX) NextEvent() uint64 {
	if p.IRQEnabled() && !p.request && p.queued > 0 {
		return p.masterTick + mp3IRQInterval
	}
	return sn.MaxUint64
}

func (p *MP3MSX) decodeNext() bool {
	for {
		if p.needInput {
			if p.queued == 0 {
				return false
			}
			n := min(p.queued, len(p.fifo)-p.head, 512)
			p.decoder.Feed(p.fifo[p.head : p.head+n])
			p.head = (p.head + n) % len(p.fifo)
			p.queued -= n
			p.updateRequest()
		}
		n, rate, channels, header := p.decoder.ReadFrame(p.next.samples[:])
		if n > 0 && (channels == 1 || channels == 2) && n <= len(p.next.samples) &&
			n%channels == 0 && rate > 0 && rate <= mp3PlaybackRate {
			p.next.end, p.next.channels = n, channels
			p.next.rate, p.next.header = rate, header
			p.needInput = false
			return true
		}
		p.needInput = true
	}
}

func (p *MP3MSX) startFrame() bool {
	if p.next.end == 0 && !p.decodeNext() {
		return false
	}
	p.current, p.next = p.next, p.current
	p.at, p.next.end = 0, 0
	f := p.current
	p.regs[mp3RegRate] = uint16(f.rate)&^1 | uint16(f.channels-1)
	p.regs[mp3RegHDAT0], p.regs[mp3RegHDAT1] = uint16(f.header), uint16(f.header>>16)
	return true
}

// Advance clocks both the compressed FIFO and output against emulated time,
// including when no host audio output exists.
func (p *MP3MSX) Advance(now uint64) {
	if now <= p.masterTick {
		return
	}
	p.masterTick = now
	target := pcm.MulDiv64(now, mp3PlaybackRate*masterclock.Denominator, masterclock.Numerator)
	for p.frames < target {
		if p.at == p.current.end && !p.startFrame() {
			if p.output != nil {
				p.output.silence(target-p.frames, p)
			}
			p.frames = target
			break
		}
		// The decoder can take more compressed data while the audio FIFO
		// still holds the tail of the playing frame. Keep at most one frame
		// ready and retry a partial decode only when more bytes arrive.
		if p.next.end == 0 && (!p.needInput || p.queued > 0) &&
			p.current.end-p.at <= mp3AudioFIFO*p.current.channels {
			p.decodeNext()
		}
		p.frames++
		p.played++
		if p.output != nil {
			p.output.play(p)
		}
		p.phase += p.current.rate
		if p.phase >= mp3PlaybackRate {
			p.phase -= mp3PlaybackRate
			p.at += p.current.channels
			if p.output != nil {
				p.output.needsSample = true
			}
		}
	}
	p.regs[mp3RegTime] = uint16(p.played / mp3PlaybackRate)
}

func (p *MP3MSX) attach(now uint64, rate uint32, capacity int) *mp3Output {
	p.Advance(now)
	p.output = newMP3Output(now, rate, capacity)
	p.output.tone.configure(rate, &p.i2c.mixers[0])
	return p.output
}
