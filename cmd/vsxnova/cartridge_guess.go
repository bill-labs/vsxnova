package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"

	msxcore "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

// guessCartridgeBoard names the ROM-only board a banked image most likely
// has, from how its code switches banks (APP-MSX-052): every `LD (nn),A` to
// an address one of the boards decodes as a bank register is a vote for each
// board that decodes it. The board with the most votes wins; ASCII16 wins a
// tie with ASCII8, whose registers it shares, and Konami SCC one with Konami.
// A Konami or SCC board needs writes to its upper windows to be counted at
// all. It reports false when the code writes no bank register at all.
func guessCartridgeBoard(data []byte) (msxcore.CartridgeMapper, bool) {
	const ldNNA = 0x32
	var votes struct{ ascii8, ascii16, konami, scc int }
	// A Konami board's upper windows switch at 8000/A000 and an SCC board's
	// at 9000/B000; code that never writes those has neither board.
	var konamiUpper, sccUpper bool
	for i := 0; i+2 < len(data); i++ {
		if data[i] != ldNNA {
			continue
		}
		switch uint16(data[i+1]) | uint16(data[i+2])<<8 {
		case 0x9000, 0xb000:
			votes.scc++
			sccUpper = true
		case 0x5000:
			votes.scc++
		case 0x8000, 0xa000:
			votes.konami++
			konamiUpper = true
		case 0x4000:
			votes.konami++
		case 0x6800, 0x7800:
			votes.ascii8++
		case 0x6000:
			votes.konami++
			votes.ascii8++
			votes.ascii16++
		case 0x7000:
			votes.scc++
			votes.ascii8++
			votes.ascii16++
		case 0x77ff:
			votes.ascii16++
		}
	}
	if !sccUpper {
		votes.scc = 0
	}
	if !konamiUpper {
		votes.konami = 0
	}
	best, most := msxcore.CartridgeMapper(""), 0
	// Ties keep the earlier board: ASCII16 before ASCII8, SCC before Konami.
	for _, board := range []struct {
		mapper msxcore.CartridgeMapper
		votes  int
	}{
		{msxcore.CartridgeKonamiSCC, votes.scc},
		{msxcore.CartridgeKonami, votes.konami},
		{msxcore.CartridgeASCII16, votes.ascii16},
		{msxcore.CartridgeASCII8, votes.ascii8},
	} {
		if board.votes > most {
			best, most = board.mapper, board.votes
		}
	}
	return best, most > 0
}

func automaticMapper(data []byte) (msxcore.CartridgeMapper, error) {
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	for _, record := range cartridgeCatalogue {
		if digest == record.SHA256 {
			return record.Mapper, nil
		}
	}
	if msxcore.CartridgeSizeSupported(msxcore.CartridgePlain, uint64(len(data))) {
		return msxcore.CartridgePlain, nil
	}
	if mapper, ok := guessCartridgeBoard(data); ok {
		return mapper, nil
	}
	return "", localize.Errorf("unrecognized banked cartridge %s; specify mapper explicitly", digest)
}

//go:embed cartridge_catalogue.json
var cartridgeCatalogueData []byte

type cartridgeRecord struct {
	SHA256 string                  `json:"sha256"`
	Mapper msxcore.CartridgeMapper `json:"mapper"`
}

var cartridgeCatalogue = func() []cartridgeRecord {
	var records []cartridgeRecord
	if err := json.Unmarshal(cartridgeCatalogueData, &records); err != nil {
		panic(err)
	}
	return records
}()
