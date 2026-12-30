package classnet

import "go.one-one.info/vsxnova/internal/localize"

type HubMode string

const (
	HubDuplex HubMode = "duplex" // Every pupil has a link to the teacher.
	HubYamaha HubMode = "yamaha" // The XC466 exposes two shared conductors.
)

// AdapterMode selects the wiring shared by the daemon and the guest adapter.
func AdapterMode(hw string) (HubMode, error) {
	switch hw {
	case "ym3802":
		return HubYamaha, nil
	case "rs232":
		return HubDuplex, nil
	default:
		return "", localize.Errorf("classnet hw must be ym3802 or rs232")
	}
}
