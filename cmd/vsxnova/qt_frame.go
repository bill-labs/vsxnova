//go:build msxqt

package main

import (
	"image"

	"go.one-one.info/framebuffer"
)

type qtFrameRevision struct {
	instance, generation uint64
}

type qtVideoTiming struct {
	revision   qtFrameRevision
	update     uint64
	lateFields uint64
}

// Static fields do not generate a video update that the renderer can miss.
func (v *qtVideoTiming) observe(frame framebuffer.FrameView) uint64 {
	revision := qtFrameRevision{frame.SourceID, frame.Generation}
	if frame.Width != 0 && frame.Height != 0 && v.revision != revision {
		v.revision = revision
		v.update++
	}
	return v.update
}

// The scene graph can hold the latest QImage while Qt fills its other buffer.
// Retain the last accepted transition so either buffer can catch up.
type qtFrameHistory struct {
	prior, current qtFrameRevision
	bounds, damage image.Rectangle
}

func (h qtFrameHistory) regions(frame framebuffer.FrameView, previous, buffer qtFrameRevision) (damage, copyRect image.Rectangle) {
	bounds := frame.Bounds()
	damage = frame.Damage.Intersect(bounds)
	if h.current != previous || h.bounds != bounds || previous.instance != frame.SourceID || damage.Empty() {
		return bounds, bounds
	}
	switch {
	case buffer == previous:
		return damage, damage
	case buffer.instance == previous.instance && buffer == h.prior:
		// The texture already contains the last accepted frame. Only the
		// CPU buffer needs the preceding damage as well.
		return damage, damage.Union(h.damage)
	}
	return damage, bounds
}

func (h qtFrameHistory) copy(dst []byte, frame framebuffer.FrameView, previous, buffer qtFrameRevision) (image.Rectangle, error) {
	damage, copyRect := h.regions(frame, previous, buffer)
	stride := frame.Width * 4
	if copyRect.Dx() == frame.Width {
		rows := dst[copyRect.Min.Y*stride : copyRect.Max.Y*stride]
		return damage, framebuffer.CopyRGBA(rows, frame, copyRect)
	}
	for y := copyRect.Min.Y; y < copyRect.Max.Y; y++ {
		row := y * stride
		pixels := dst[row+copyRect.Min.X*4 : row+copyRect.Max.X*4]
		if err := framebuffer.CopyRGBA(pixels, frame, image.Rect(copyRect.Min.X, y, copyRect.Max.X, y+1)); err != nil {
			return image.Rectangle{}, err
		}
	}
	return damage, nil
}
