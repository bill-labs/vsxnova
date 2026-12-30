//go:build !linux || android

package ethernet

import "go.one-one.info/vsxnova/internal/localize"

func openTap(TapOptions) (frameLink, error) {
	return nil, localize.New("TAP requires a Linux desktop build")
}
