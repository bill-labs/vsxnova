//go:build !linux || !cgo || android

package ethernet

import "go.one-one.info/vsxnova/internal/localize"

func openVDE(VDEOptions) (frameLink, error) {
	return nil, localize.New("VDE requires a Linux desktop build with cgo")
}
