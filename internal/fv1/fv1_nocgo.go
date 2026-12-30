//go:build !cgo

package fv1

import "errors"

const Available = false

var errUnavailable = errors.New("FV-1 requires a build with CGO enabled")

type Engine struct{}

func New() (*Engine, error)                      { return nil, errUnavailable }
func (e *Engine) Close()                         {}
func (e *Engine) Load(*[ProgramBytes]byte) error { return errUnavailable }
func (e *Engine) SetPots([3]float32) error       { return errUnavailable }
func (e *Engine) AdvancePots(int) error          { return errUnavailable }
func (e *Engine) Process([][2]float32) error     { return errUnavailable }
