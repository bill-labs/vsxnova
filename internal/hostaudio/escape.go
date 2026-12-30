package hostaudio

import "go.one-one.info/vsxnova/internal/localize"

var (
	ErrUnavailable = localize.New("audio output unavailable")
	ErrFull        = localize.New("audio queue is full")
	ErrVoiceLimit  = localize.New("audio voice limit reached")
)
