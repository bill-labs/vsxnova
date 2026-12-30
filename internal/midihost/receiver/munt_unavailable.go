//go:build !cgo

package receiver

import (
	"context"
	"go.one-one.info/vsxnova/internal/localize"
)

func CheckMuntAvailable() error {
	return localize.New("MSX-MIDI Munt needs CGO and libmt32emu")
}

func NewMunt(context.Context, uint32, MuntROMs) (Synth, error) {
	return nil, CheckMuntAvailable()
}
