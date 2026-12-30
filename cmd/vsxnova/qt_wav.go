//go:build msxqt

package main

import (
	"encoding/binary"
	"errors"
	"os"

	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

const qtWAVRecordingEnabled = false

const (
	wavHeaderSize = 44
	wavFrameSize  = 4 // Two signed 16-bit samples.
	wavMaxData    = (sn.MaxUint32 - (wavHeaderSize - 8)) &^ (wavFrameSize - 1)
)

type wavRecording struct {
	file      *os.File
	rate      uint32
	dataBytes uint32
	pcm       [4096]byte
}

func openWAV(path string, rate uint32) (*wavRecording, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
	if err != nil {
		return nil, err
	}
	r := &wavRecording{file: file, rate: rate}
	header := r.header()
	if _, err := file.Write(header[:]); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return r, nil
}

func (r *wavRecording) header() [wavHeaderSize]byte {
	var header [wavHeaderSize]byte
	le := binary.LittleEndian
	copy(header[:], "RIFF")
	le.PutUint32(header[4:], r.dataBytes+wavHeaderSize-8)
	copy(header[8:], "WAVEfmt ")
	le.PutUint32(header[16:], 16)
	le.PutUint16(header[20:], 1) // PCM
	le.PutUint16(header[22:], 2)
	le.PutUint32(header[24:], r.rate)
	le.PutUint32(header[28:], r.rate*wavFrameSize)
	le.PutUint16(header[32:], wavFrameSize)
	le.PutUint16(header[34:], 16)
	copy(header[36:], "data")
	le.PutUint32(header[40:], r.dataBytes)
	return header
}

func (r *wavRecording) writeStereo(samples []float32) error {
	for len(samples) != 0 {
		n := min(len(samples), len(r.pcm)/2)
		if uint32(n*2) > wavMaxData-r.dataBytes {
			return localize.New("the WAV file reached the RIFF size limit")
		}
		for i, sample := range samples[:n] {
			binary.LittleEndian.PutUint16(r.pcm[i*2:], uint16(stereoSampleS16(sample)))
		}
		written, err := r.file.Write(r.pcm[:n*2])
		r.dataBytes += uint32(written)
		if err != nil {
			return err
		}
		samples = samples[n:]
	}
	return nil
}

func (r *wavRecording) close() error {
	var truncateErr error
	if r.dataBytes%wavFrameSize != 0 {
		// Keep the complete frames if a disk error interrupted a write.
		r.dataBytes &^= wavFrameSize - 1
		truncateErr = r.file.Truncate(int64(wavHeaderSize) + int64(r.dataBytes))
	}
	header := r.header()
	_, err := r.file.WriteAt(header[:], 0)
	return errors.Join(truncateErr, err, r.file.Close())
}
