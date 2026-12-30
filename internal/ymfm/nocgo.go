//go:build !cgo

package ymfm

const Available = false

func NewOPM(bool) OPM { panic("Yamaha SFG requires a build with CGO enabled") }

func NewOPNA([]byte) OPNAClocked { panic("YM2608 OPNA requires a build with CGO enabled") }
