// SPDX-License-Identifier: GPL-3.0-or-later

package xsa

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"go.one-one.info/vsxnova/internal/localize"
	"io"
)

// The PCK08 decoder follows the original XSD source by Alex Wulms/XelaSoft
// (unlz77.c and lz77huf.c, copyright 1995 XelaSoft).
const (
	maxImageBytes  = 16 << 20
	maxPackedBytes = 2 * maxImageBytes
	maxHeaderName  = 4096
	endMarker      = 255
)

var (
	errUnsupported = localize.New("unsupported XSA image")
	errCorrupt     = localize.New("corrupt XSA image")
)

var offsetWidths = [...]int{0, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}

var offsets = func() (base [len(offsetWidths)]int) {
	next := 1
	for i, width := range offsetWidths {
		base[i] = next
		next += 1 << width
	}
	return base
}()

type offsetNode struct{ zero, one int }

type decoder struct {
	source *bufio.Reader
	flags  byte
	left   int
	err    error

	frequency    [len(offsetWidths)]int
	tree         [2*len(offsetWidths) - 1]offsetNode
	untilRebuild int
}

// Decode expands a PCK08 image into its original bytes without taking
// ownership of the input. The header limits output to 16 MiB.
func Decode(ctx context.Context, input io.ReaderAt, size int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if size < 4 {
		return nil, errUnsupported
	}
	r := &decoder{source: bufio.NewReader(io.NewSectionReader(input, 0, size))}
	var signature [4]byte
	if _, err := io.ReadFull(r.source, signature[:]); err != nil {
		return nil, decodeError(err)
	}
	if string(signature[:]) != "PCK\x08" {
		return nil, errUnsupported
	}
	if size > maxPackedBytes {
		return nil, errUnsupported
	}
	var lengths [8]byte
	if _, err := io.ReadFull(r.source, lengths[:]); err != nil {
		return nil, decodeError(err)
	}
	original := binary.LittleEndian.Uint32(lengths[:4])
	packed := int64(binary.LittleEndian.Uint32(lengths[4:]))
	if err := checkPackedLength(input, packed, size); err != nil {
		return nil, err
	}
	r.source.Reset(io.NewSectionReader(input, 12, packed-12))
	if original > maxImageBytes {
		return nil, errUnsupported
	}
	if err := r.skipName(); err != nil {
		return nil, err
	}
	r.rebuild()
	return r.expand(ctx, int(original))
}

// MSX tools can leave a partial 128-byte record zero-padded on disk.
func checkPackedLength(input io.ReaderAt, packed, size int64) error {
	const record = 128
	if packed < 13 || packed > size {
		return errCorrupt
	}
	if packed == size {
		return nil
	}
	if size != (packed+record-1)&^(record-1) {
		return errCorrupt
	}
	var padding [record]byte
	tail := padding[:size-packed]
	if _, err := io.ReadFull(io.NewSectionReader(input, packed, size-packed), tail); err != nil {
		return decodeError(err)
	}
	for _, b := range tail {
		if b != 0 {
			return errCorrupt
		}
	}
	return nil
}

func decodeError(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.Join(errCorrupt, err)
	}
	return err
}

func (r *decoder) skipName() error {
	for range maxHeaderName {
		b, err := r.source.ReadByte()
		if err != nil {
			return decodeError(err)
		}
		if b == 0 {
			return nil
		}
	}
	return errUnsupported
}

func (r *decoder) byte() byte {
	if r.err != nil {
		return 0
	}
	b, err := r.source.ReadByte()
	r.err = decodeError(err)
	return b
}

// The flag bytes and raw bytes are interleaved. Fetching a raw byte leaves
// unused flag bits intact.
func (r *decoder) bit() int {
	if r.left == 0 {
		r.flags = r.byte()
		r.left = 8
	}
	bit := int(r.flags & 1)
	r.flags >>= 1
	r.left--
	return bit
}

func (r *decoder) bits(count int) int {
	value := 0
	for range count {
		value = value<<1 | r.bit()
	}
	return value
}

func (r *decoder) length() int {
	for length := 2; length <= 4; length++ {
		if r.bit() == 0 {
			return length
		}
	}
	width := 2
	for width < 7 && r.bit() != 0 {
		width++
	}
	return 1 + (1 << width) + r.bits(width)
}

func (r *decoder) rebuild() {
	var weight [len(r.tree)]int
	for i := range r.frequency {
		r.frequency[i] /= 2
		weight[i] = 1 + r.frequency[i]
	}
	for i := len(r.frequency); i < len(r.tree); i++ {
		first := lightest(weight[:i])
		weight[i] = weight[first]
		weight[first] = 0
		second := lightest(weight[:i])
		weight[i] += weight[second]
		weight[second] = 0
		r.tree[i] = offsetNode{zero: first, one: second}
	}
	r.untilRebuild = 128
}

// Ties favor the earlier node, including when leaves and branches coexist.
func lightest(weights []int) int {
	best := -1
	for i, value := range weights {
		if value != 0 && (best == -1 || value < weights[best]) {
			best = i
		}
	}
	return best
}

func (r *decoder) distance() int {
	index := len(r.tree) - 1
	for index >= len(r.frequency) {
		node := r.tree[index]
		if r.bit() == 0 {
			index = node.zero
		} else {
			index = node.one
		}
	}
	width := offsetWidths[index]
	value := 0
	if width >= 8 {
		value = int(r.byte())
		value |= r.bits(width-8) << 8
	} else {
		value = r.bits(width)
	}
	r.frequency[index]++
	r.untilRebuild--
	if r.untilRebuild == 0 {
		r.rebuild()
	}
	return offsets[index] + value
}

func (r *decoder) expand(ctx context.Context, size int) ([]byte, error) {
	data := make([]byte, size)
	written, nextCheck := 0, 0
	for r.err == nil {
		if written >= nextCheck {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			nextCheck = written + 4096
		}
		if r.bit() == 0 {
			if written == size {
				break
			}
			data[written] = r.byte()
			written++
			continue
		}
		length := r.length()
		if length == endMarker {
			if r.err == nil && written == size {
				return data, nil
			}
			break
		}
		if length > endMarker {
			break
		}
		distance := r.distance()
		if distance > written || length > size-written {
			break
		}
		for range length {
			data[written] = data[written-distance]
			written++
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return nil, errCorrupt
}
