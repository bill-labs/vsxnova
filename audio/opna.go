package audio

import (
	"fmt"

	"go.one-one.info/emulation/masterclock"
	"go.one-one.info/vsxnova/internal/ymfm"
	"go.one-one.info/pcm"
	sn "go.one-one.info/sn-go"
)

const (
	OPNAAvailable     = ymfm.Available
	OPNARhythmROMSize = ymfm.OPNARhythmROMSize
	opnaClock         = 8_000_000
)

// OPNARhythmROM holds the YM2608's immutable percussion samples.
type OPNARhythmROM struct{ data [OPNARhythmROMSize]byte }

func NewOPNARhythmROM(data []byte) (*OPNARhythmROM, error) {
	if len(data) != OPNARhythmROMSize {
		return nil, fmt.Errorf("OPNA rhythm ROM must be exactly %d bytes", OPNARhythmROMSize)
	}
	rom := new(OPNARhythmROM)
	copy(rom.data[:], data)
	return rom, nil
}

// OPNA connects a YM2608 to the MSX master clock and stereo expansion mix.
type OPNA struct {
	chip    ymfm.OPNAClocked
	tick    uint64
	pcm     fmPCM
	samples [512][3]int32
}

func (s *Sound) EnableOPNA(rom *OPNARhythmROM) *OPNA {
	var rhythm []byte
	if rom != nil {
		rhythm = rom.data[:]
	}
	s.opna = &OPNA{chip: ymfm.NewOPNA(rhythm), pcm: fmPCM{disabled: s.outputDisabled}}
	return s.opna
}

func opnaCycle(tick uint64) uint64 {
	return pcm.MulDiv64(tick, opnaClock*masterclock.Denominator, masterclock.Numerator)
}

func opnaMasterTick(cycle uint64) uint64 {
	if cycle == sn.MaxUint64 {
		return cycle
	}
	tick := pcm.MulDiv64(cycle, masterclock.Numerator, opnaClock*masterclock.Denominator)
	if opnaCycle(tick) < cycle {
		tick++
	}
	return tick
}

func (o *OPNA) Read(port byte, tick uint64) byte {
	o.advance(tick)
	return o.chip.Read(port)
}

func (o *OPNA) Write(port, value byte, tick uint64) {
	o.advance(tick)
	o.chip.Write(port, value)
}

func (o *OPNA) NextEvent() uint64 { return opnaMasterTick(o.chip.Deadline()) }

func (o *OPNA) IRQ(tick uint64) bool {
	if o.NextEvent() <= tick {
		o.advance(tick)
	}
	return o.chip.IRQ()
}

func (o *OPNA) advance(tick uint64) {
	target := opnaCycle(tick)
	for o.tick < tick {
		first := (opnaCycle(o.tick)/ymfm.OPNASampleClocks + 1) * ymfm.OPNASampleClocks
		endCycle := min(target, first+(uint64(len(o.samples))-1)*ymfm.OPNASampleClocks)
		endTick := tick
		if endCycle < target {
			endTick = opnaMasterTick(endCycle)
		}
		count := o.chip.Advance(endCycle, o.samples[:])
		if o.pcm.output == nil {
			if !o.pcm.disabled {
				for _, sample := range o.samples[:count] {
					o.pcm.pushWide(opnaDACSample(sample))
				}
			}
			o.tick = endTick
			continue
		}
		for i, sample := range o.samples[:count] {
			edge := opnaMasterTick(first + uint64(i)*ymfm.OPNASampleClocks)
			o.pcm.advance(o.tick, edge)
			o.tick = edge
			o.pcm.pushWide(opnaDACSample(sample))
		}
		o.pcm.advance(o.tick, endTick)
		o.tick = endTick
	}
}

var opnaPCMClock = newNativePCMClock(opnaClock*masterclock.Denominator, ymfm.OPNASampleClocks*masterclock.Numerator)

func (o *OPNA) attach(tick uint64, rate uint32, capacity int) *nativePCMOutput {
	o.advance(tick)
	return o.pcm.attach(opnaPCMClock, rate, capacity, false)
}

// YM3016 converts the digital stereo stream before the board mixes its
// separate analog SSG output. Keep the sum wide through reconstruction.
func opnaDACSample(sample [3]int32) [2]int32 {
	return [2]int32{
		int32(yamahaFloatingDACSample(int(sample[0]))) + sample[2],
		int32(yamahaFloatingDACSample(int(sample[1]))) + sample[2],
	}
}
