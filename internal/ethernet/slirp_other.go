//go:build !cgo || (!linux && !darwin) || android || ios

package ethernet

import "go.one-one.info/vsxnova/internal/localize"

const UserNetworkingAvailable = false

func openSlirp(UserOptions) (frameLink, error) {
	return nil, localize.New("User Ethernet is available on Linux and macOS desktop builds with cgo")
}
