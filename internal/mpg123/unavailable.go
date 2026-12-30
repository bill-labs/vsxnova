//go:build !cgo || !(linux || darwin || windows)

package mpg123

import (
	"errors"

	"go.one-one.info/vsxnova/audio"
)

func Available() bool { return false }

func New() (audio.MP3Decoder, error) {
	return nil, errors.New("libmpg123 is unavailable in this build")
}
