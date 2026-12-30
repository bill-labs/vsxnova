// SPDX-License-Identifier: GPL-3.0-or-later
package cassette

import (
	"bytes"
	"errors"
	"sort"

	"go.one-one.info/emulation/masterclock"
)

// CAS images retain bytes and block boundaries. Play them at the standard
// 1200 baud rate. The tape clock counts half-periods of its 2400 Hz mark tone.
const (
	casMarker      = "\x1f\xa6\xde\xba\xcc\x13\x7d\x74"
	casHalfWaves   = 4800
	casLongLeader  = 32000
	casShortLeader = 8000
	casLongGap     = 2 * casHalfWaves
	casByteTime    = 11 * 4

	// MaxCASSize bounds the memory committed to the selected host file.
	MaxCASSize = 16 << 20
)

type casBlock struct {
	data            []byte
	leader, payload uint64
	end             uint64
}

// CAS is an immutable MSX cassette image that generates a playback waveform.
type CAS struct {
	blocks []casBlock
}

// NewCAS copies the file bytes. A marker is recognized only at an offset
// divisible by eight. Bytes between markers are played as stored.
func NewCAS(data []byte) (*CAS, error) {
	if len(data) > MaxCASSize || !bytes.HasPrefix(data, []byte(casMarker)) {
		return nil, errors.New("invalid CAS image size or header")
	}
	data = bytes.Clone(data)
	tape := &CAS{}
	var end uint64
	addBlock := func(data []byte) error {
		if len(data) == 0 {
			return errors.New("empty CAS block")
		}
		leader, duration := end, uint64(casShortLeader)
		if len(tape.blocks) == 0 || casFileHeader(data) {
			leader += casLongGap
			duration = casLongLeader
		}
		payload := leader + duration
		end = payload + uint64(len(data))*casByteTime
		tape.blocks = append(tape.blocks, casBlock{data: data, leader: leader, payload: payload, end: end})
		return nil
	}
	start := len(casMarker)
	for at := start; at+len(casMarker) <= len(data); at += len(casMarker) {
		if !bytes.HasPrefix(data[at:], []byte(casMarker)) {
			continue
		}
		if err := addBlock(data[start:at]); err != nil {
			return nil, err
		}
		start = at + len(casMarker)
	}
	if err := addBlock(data[start:]); err != nil {
		return nil, err
	}
	return tape, nil
}

func casFileHeader(data []byte) bool {
	if len(data) < 16 || (data[0] != 0xd0 && data[0] != 0xd3 && data[0] != 0xea) {
		return false
	}
	for _, value := range data[1:10] {
		if value != data[0] {
			return false
		}
	}
	return true
}

// HighAt implements the cassette input in MSX master ticks.
func (t *CAS) HighAt(position uint64) bool {
	const scale = masterclock.Denominator * casHalfWaves
	phase := position/masterclock.Numerator*scale + (position%masterclock.Numerator)*scale/masterclock.Numerator
	index := sort.Search(len(t.blocks), func(i int) bool { return phase < t.blocks[i].end })
	if index == len(t.blocks) || phase < t.blocks[index].leader {
		return true
	}
	block := t.blocks[index]
	if phase < block.payload {
		return (phase-block.leader)&1 != 0
	}
	phase -= block.payload
	bit := phase / 4 % 11
	value := block.data[phase/casByteTime]
	mark := bit >= 9 || bit > 0 && value&(1<<(bit-1)) != 0
	if mark {
		return phase&1 != 0
	}
	return phase&2 != 0
}
