// Package fv1 connects the Roth FV1SDK to the emulator's audio graph.
package fv1

import "errors"

const (
	ProgramBytes = 512
	SampleRate   = 32768
)

var errNoProgram = errors.New("FV-1 has no loaded program")
