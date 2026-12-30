package firmware

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"

	msx "go.one-one.info/vsxnova/core"
	msxtext "go.one-one.info/vsxnova/text"
)

//go:embed cbios/*.rom cbios/*.bin cbios/models.json cbios/NOTICE.txt
var cbiosFiles embed.FS

type cbiosModel struct {
	msx.CBIOS
	ROM                                     string
	LanguageInit, Translate, TranslateTable uint16
	Toggle, SpecialPublish, SpecialReturn   uint16
	SpecialTarget, WaitEntry                uint16
}

var cbiosModels = func() map[string]cbiosModel {
	data, err := cbiosFiles.ReadFile("cbios/models.json")
	if err != nil {
		panic(err)
	}
	var manifest struct {
		Models map[string]cbiosModel
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		panic(err)
	}
	return manifest.Models
}()

// Builtin selects the matching embedded C-BIOS images and their ROM entry points.
func Builtin(model string, roms msx.ROMSet) (msx.ROMSet, error) {
	base := model
	if model == "turbor" {
		base = "msx2plus"
	}
	profile, ok := cbiosModels[base]
	if !ok {
		return roms, fmt.Errorf("msx: unsupported builtin firmware model %q", model)
	}
	main, err := cbiosFiles.ReadFile("cbios/" + profile.ROM)
	if err != nil {
		return roms, err
	}
	if len(main) != 2*msx.PageSize {
		return roms, fmt.Errorf("msx: invalid builtin MAIN ROM size")
	}
	wait := "chget-wait.bin"
	profile.DOSBoot = 0x0e46 // fallback after cartridge initialization and H.STKE/H.INIF
	profile.RAMInitCall = 0x0d8b
	profile.TriggerStore = 0x1982
	ramInit := uint16(0x0f53)
	if base == "msx1" {
		wait = "chget-wait-msx1.bin"
		profile.DOSBoot = 0x0e0a
		profile.TriggerStore = 0x18ce
		ramInit = 0x0f17
	} else {
		roms.XBIOS, err = cbiosFiles.ReadFile("cbios/cbios_sub.rom")
		if err != nil {
			return roms, err
		}
	}
	if !bytes.Equal(main[profile.DOSBoot-3:profile.DOSBoot], []byte{0xcd, 0xcb, 0xfe}) ||
		main[profile.DOSBoot] != 0x21 {
		return roms, fmt.Errorf("msx: unsupported C-BIOS boot ABI")
	}
	if !bytes.Equal(main[profile.TriggerStore:profile.TriggerStore+3], []byte{0x32, 0xe8, 0xf3}) {
		return roms, fmt.Errorf("msx: unsupported C-BIOS trigger scan ABI")
	}
	if !bytes.Equal(main[profile.RAMInitCall-4:profile.RAMInitCall+3],
		[]byte{0x21, 0x00, 0xf3, 0xf9, 0xcd, byte(ramInit), byte(ramInit >> 8)}) {
		return roms, fmt.Errorf("msx: unsupported C-BIOS RAM init ABI")
	}
	code, err := cbiosFiles.ReadFile("cbios/" + wait)
	if err != nil {
		return roms, err
	}
	if err := installCHGETWait(main, profile.WaitEntry, code); err != nil {
		return roms, err
	}
	if err := installTextBoot(main, base == "msx1"); err != nil {
		return roms, err
	}
	if model == "turbor" {
		if err := installTurboRVectors(main, &profile.CBIOS); err != nil {
			return roms, err
		}
		roms.FMMIDI, err = cbiosFiles.ReadFile("cbios/cbios_music.rom")
		if err != nil {
			return roms, err
		}
		if len(roms.FMMIDI) != msx.PageSize || !bytes.Equal(roms.FMMIDI[0x18:0x20], []byte("APRLOPLL")) {
			return roms, fmt.Errorf("msx: invalid C-BIOS MSX-MUSIC ROM")
		}
	}
	roms.BIOS, roms.BASIC = main[:msx.PageSize:msx.PageSize], main[msx.PageSize:]
	roms.CBIOS = &profile.CBIOS
	return roms, nil
}

// PrepareCBIOSNextor supplies the BASIC entries that Nextor reads during INIT.
func PrepareCBIOSNextor(roms *msx.ROMSet) {
	const basicInitEntries = 0x3d2f
	roms.BASIC = bytes.Clone(roms.BASIC)
	// Use the BIOS INITXT vector for screen setup and return from BASIC sign-on.
	copy(roms.BASIC[basicInitEntries:], []byte{0x6c, 0x00, 0xc9})
}

// The startup splash and cartridge scan both initialize the default screen.
func installTextBoot(main []byte, msx1 bool) error {
	entries := [2]int{0x0dcc, 0x0e21}
	if msx1 {
		entries = [2]int{0x0dc9, 0x0dec}
	}
	for _, entry := range entries {
		if !bytes.Equal(main[entry:entry+3], []byte{0xcd, main[0x0070], main[0x0071]}) {
			return fmt.Errorf("msx: unsupported C-BIOS screen startup ABI")
		}
		copy(main[entry+1:entry+3], main[0x006d:0x006f])
	}
	return nil
}

func installCHGETWait(main []byte, entry uint16, code []byte) error {
	const waitCode = 0x1da0
	if !bytes.Equal(main[entry:entry+4], []byte{0xfb, 0x76, 0x18, 0xf2}) ||
		len(code) == 0 || waitCode+len(code) > 0x1e00 ||
		!bytes.Equal(main[waitCode:waitCode+len(code)], bytes.Repeat([]byte{0xff}, len(code))) {
		return fmt.Errorf("msx: unsupported C-BIOS CHGET ABI")
	}
	copy(main[waitCode:], code)
	copy(main[entry:], []byte{0xc3, byte(waitCode & 0xff), byte(waitCode >> 8), 0})
	return nil
}

func installTurboRVectors(main []byte, abi *msx.CBIOS) error {
	const vectors = 0x0180
	if main[0x002d] != 2 || !bytes.Equal(main[vectors:0x0190], make([]byte, 16)) {
		return fmt.Errorf("msx: unsupported C-BIOS Turbo R vector reserve")
	}
	main[0x002d] = 3
	main[0x002e] |= 1 // Internal MSX-MIDI.
	abi.ChangeCPU, abi.GetCPU = 0x018c, 0x018d
	for i, target := range []uint16{abi.ChangeCPU, abi.GetCPU} {
		copy(main[vectors+3*i:], []byte{0xc3, byte(target), byte(target >> 8)})
	}
	return nil
}

func cbiosLanguage(roms msx.ROMSet, codec *msxtext.Codec) (*msx.LanguageROM, error) {
	model := "msx2plus"
	switch roms.BIOS[0x2d] {
	case 0:
		model = "msx1"
	case 1:
		model = "msx2"
	}
	p := cbiosModels[model]
	bios := roms.BIOS
	target := p.SpecialTarget
	if !bytes.Equal(bios[p.LanguageInit:p.LanguageInit+3], []byte{0xcd, 0xcb, 0xfe}) ||
		!bytes.Equal(bios[p.Translate:p.Translate+3], []byte{0x21, byte(p.TranslateTable), byte(p.TranslateTable >> 8)}) ||
		!bytes.Equal(bios[p.Toggle-5:p.Toggle+7], []byte{0x21, 0xab, 0xfc, 0x18, 3, 0x21, 0xac, 0xfc, 0x7e, 0x2f, 0x77, 0xc9}) ||
		!bytes.Equal(bios[p.SpecialPublish:p.SpecialReturn+2], []byte{0xe5, 0xcd, byte(target), byte(target >> 8), 0xe1, 0xf1, 0xc9}) {
		return nil, fmt.Errorf("msx: unsupported C-BIOS keyboard ABI")
	}
	return &msx.LanguageROM{
		Codec: codec, Init: p.LanguageInit, InitPage: msx.ROMBIOS,
		Translate: p.Translate, Toggle: p.Toggle, IndexInE: true,
		SpecialPublish: p.SpecialPublish, SpecialReturn: p.SpecialReturn,
		CapsPublish: p.Toggle + 6, // RET after C-BIOS changes CAPSST.
	}, nil
}
