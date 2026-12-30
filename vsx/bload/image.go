// Package bload reads disk BSAVE/BLOAD images independently of a filesystem
// or machine. Cassette containers, ROM cartridges and DOS executables differ.
package bload

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
)

type Image struct {
	Start, End, Entry uint16
	Data              []byte
}

// Relocated adds a 16-bit address offset without modifying embedded machine
// code or the original header length. It borrows the same immutable payload.
func (image Image) Relocated(offset uint16) Image {
	image.Start += offset
	image.End += offset
	image.Entry += offset
	return image
}

// Read accepts the FE + three little-endian words disk header. End is
// inclusive. Like Disk BASIC, load at most the declared length, permit EOF
// before End without zero-filling, and ignore any trailing bytes. The complete
// header is required; reversed/wrapping ranges are not accepted.
func Read(ctx context.Context, reader io.Reader) (Image, error) {
	reader = contextReader{ctx, reader}
	var header [7]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return Image{}, fmt.Errorf("incomplete BLOAD header: %w", err)
	}
	if header[0] != 0xfe {
		return Image{}, fmt.Errorf("not a disk BLOAD image (expected FE header)")
	}
	image := Image{Start: binary.LittleEndian.Uint16(header[1:]), End: binary.LittleEndian.Uint16(header[3:]), Entry: binary.LittleEndian.Uint16(header[5:])}
	if image.End < image.Start {
		return Image{}, fmt.Errorf("wrapped BLOAD range %04X-%04X is not supported", image.Start, image.End)
	}
	data, err := io.ReadAll(io.LimitReader(reader, int64(image.End)-int64(image.Start)+1))
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return Image{}, err
	}
	image.Data = data
	return image, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
