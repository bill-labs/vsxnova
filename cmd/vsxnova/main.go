package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"go.one-one.info/vsxnova/audio"
	"go.one-one.info/vsxnova/cassette"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/firmware"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/vsxnova/vsx"
)

func loadROMs(opts options) (msx.ROMSet, error) {
	roms, err := readROMs(opts)
	if err != nil {
		return roms, err
	}
	if opts.slotPlan != nil {
		if err := roms.ValidateSlots(*opts.slotPlan); err != nil {
			return roms, localize.Errorf("%w. Open machine settings to configure its slots", err)
		}
		roms.SlotPlan = opts.slotPlan
		return roms, nil
	}
	plan, err := roms.PlanSlots()
	if err != nil {
		if !roms.ExpandCartridgeSlot && len(roms.SunriseCartridge) == 0 {
			expanded := roms
			expanded.ExpandCartridgeSlot = true
			if _, expandedErr := expanded.PlanSlots(); expandedErr == nil {
				err = localize.Errorf("%w. Use -expand-slot1 to open subslots 1-1 through 1-3", err)
			}
		}
		return roms, err
	}
	roms.SlotPlan = &plan
	return roms, nil
}

var errFSCA1ROM = localize.New("Panasonic FS-CA1 requires a 128 KiB ROM (set rom=PATH or select a ROM collection)")

func readROMs(opts options) (msx.ROMSet, error) {
	var folder string
	switch opts.model {
	case "msx1", "msx2", "turbor":
		folder = opts.model
	case "msx2plus":
		folder = "msx2p"
	default:
		return msx.ROMSet{}, localize.Errorf("unsupported model %q", opts.model)
	}
	root := opts.roms
	roms := msx.ROMSet{
		PSGModel:          opts.psg,
		IntegratedPSG:     folder == "msx2" || folder == "msx2p",
		SerialReceive:     opts.serialReceive,
		R800Compatibility: folder == "turbor",
		MapperPages:       opts.mapperRAM() * 1024 / msx.PageSize,
		FlatRAM:           folder == "msx1" && opts.ram == 0,
		GFX9000:           opts.v9990, Darky: opts.darky, MoonSound: opts.moonsound,
		DarkyJunior:         opts.darkyJunior,
		MusicalMemoryMapper: opts.mmm,
		MoonSoundRAMKiB:     opts.moonsoundRAMKiB,
		OPNA:                opts.opna,
		MSXAudio:            opts.msxAudio, MSXAudioStereo: opts.msxAudioStereo,
		MSXAudioExpandedRAM: opts.msxAudioExpandedRAM,
		FSCA1BootSynth:      opts.fsCA1BootSynth,
	}
	modelPath := filepath.Join(root, folder)
	type romFile struct {
		dest *[]byte
		path string
		size int
	}
	var images []romFile
	if opts.firmware == firmwareBuiltin {
		var err error
		roms, err = firmware.Builtin(opts.model, roms)
		if err != nil {
			return roms, err
		}
	} else {
		images = []romFile{
			{&roms.BIOS, filepath.Join(modelPath, "bios.rom"), msx.PageSize},
			{&roms.BASIC, filepath.Join(modelPath, "basic.rom"), msx.PageSize},
		}
		if folder != "msx1" {
			images = append(images, romFile{&roms.XBIOS, filepath.Join(modelPath, "xbios.rom"), msx.PageSize})
		}
		if roms.R800Compatibility {
			images = append(images, romFile{&roms.FMMIDI, filepath.Join(modelPath, "fm-midi.rom"), msx.PageSize})
		}
	}
	switch {
	case opts.vsx:
		if opts.hasFileDrives() {
			roms.SunriseIDE = opts.diskHardware == "sunrise"
			roms.VSX = vsx.StandaloneROM()
		}
	case opts.disk == "sunrise":
		roms.NativeBlockDisk = true
		images = append(images, romFile{&roms.SunriseCartridge, filepath.Join(root, "disk", "sunrise250.rom"), msx.SunriseROMSize})
		if opts.slotPlan != nil && opts.slotPlan.HasDiskROM() ||
			slices.ContainsFunc(opts.images[floppyBase:], func(image imageSpec) bool { return image.configured }) {
			images = append(images, romFile{&roms.Disk, filepath.Join(root, "disk", "disk.rom"), msx.PageSize})
		}
	case opts.disk == "nextor":
		name := "nextor3.rom"
		if opts.diskHardware == "sunrise" {
			name = "nextor3-sunrise.rom"
		}
		roms.NativeBlockDisk = true
		images = append(images, romFile{&roms.Nextor, filepath.Join(root, "Nextor-3.0", name), 8 * msx.PageSize})
	case opts.storage == "files" || opts.hasHostDrives() || opts.storage == "images":
		roms.NativeBlockDisk = opts.storage != "files" && !opts.hasHostDrives()
		images = append(images, romFile{&roms.Disk, filepath.Join(root, "disk", "disk.rom"), msx.PageSize})
	}
	if opts.teacher {
		roms.Layout = msx.YIS805
	}
	switch opts.classnet {
	case "ym3802":
		images = append(images, romFile{&roms.Network, filepath.Join(root, "net", "midinet.rom"), 2 * msx.PageSize})
	case "rs232":
		images = append(images, romFile{&roms.Serial, filepath.Join(root, "net", "rs232.rom"), 8192})
	}
	if opts.serial {
		images = append(images, romFile{&roms.StandardSerial, filepath.Join(root, "net", "svi757-rs232.rom"), 8192})
	}
	if opts.fsCA1 {
		path := opts.msxAudioROM
		if path == "" {
			path = soundROMPath(opts.roms, fsCA1FirmwareROM)
		}
		if path == "" {
			return roms, errFSCA1ROM
		}
		images = append(images, romFile{&roms.FSCA1ROM, path, msx.FSCA1ROMSize})
	} else if opts.msxAudioROM != "" {
		images = append(images, romFile{&roms.MSXAudioROM, opts.msxAudioROM, 2 * msx.PageSize})
	}
	if opts.sfg != "" {
		path := opts.sfgROM
		if path == "" {
			path = soundROMPath(opts.roms, opts.sfg+".rom")
		}
		if path == "" {
			return roms, localize.Errorf("Yamaha %s requires a ROM (set rom=PATH or select a ROM collection)", opts.sfg)
		}
		images = append(images, romFile{&roms.SFGROM, path, sfgROMSize(opts.sfg)})
	}
	for _, image := range images {
		data, err := readFixedROM(image.path, image.size)
		if err != nil {
			return roms, err
		}
		*image.dest = data
	}
	if opts.roms != "" {
		optionalImages := []romFile{
			{&roms.Kanji, filepath.Join(root, "kanji", "kanji.rom"), msx.KanjiDevices * msx.KanjiDeviceROMBytes},
			{&roms.KNJDRV, filepath.Join(root, "kanji", "knjdrv.rom"), 2 * msx.PageSize},
		}
		if roms.R800Compatibility && roms.CBIOS == nil {
			optionalImages = append(optionalImages, romFile{&roms.TurboROpening, filepath.Join(modelPath, "opening.rom"), msx.PageSize})
		}
		for _, image := range optionalImages {
			data, err := readFixedROM(image.path, image.size)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return roms, err
			}
			*image.dest = data
		}
		if opts.darky {
			path := soundROMPath(root, filepath.Join("fv1", "rom-bank.bin"))
			data, err := readFixedROM(path, audio.DarkyFactoryROMSize)
			if err == nil {
				roms.DarkyFactoryROM = (*audio.DarkyFactoryROM)(data)
			} else if !errors.Is(err, os.ErrNotExist) {
				return roms, err
			}
		}
	}
	if opts.moonsound {
		var err error
		roms.MoonSoundROM, err = loadMoonSoundROM(opts)
		if err != nil {
			return roms, err
		}
	}
	if opts.opna {
		var err error
		roms.OPNARhythmROM, err = loadOPNARhythmROM(opts)
		if err != nil {
			return roms, err
		}
	}
	if roms.CBIOS == nil {
		var err error
		roms, err = firmware.NativeStartup(opts.model, roms)
		if err != nil {
			return roms, err
		}
	}
	if len(roms.Disk) != 0 && !msx.SupportsOriginalFloppyROM(roms.Disk) {
		return roms, localize.New("unsupported Disk ROM revision")
	}
	if len(roms.Nextor) != 0 {
		if !supportsNextor(roms.Nextor, opts.diskHardware == "sunrise") {
			return roms, localize.New("unsupported Nextor ROM revision for the selected controller")
		}
		if roms.CBIOS != nil {
			firmware.PrepareCBIOSNextor(&roms)
		}
	}
	if len(roms.SunriseCartridge) != 0 {
		if fmt.Sprintf("%x", sha256.Sum256(roms.SunriseCartridge)) !=
			"0c5a1c9c7cd1d45fad3468a7eebcfa6d77b9f8231d48d99dc5bd13beedd1c07c" {
			return roms, localize.New("unsupported Sunrise ROM revision; expected Sunrise BIOS 2.50")
		}
		if roms.R800Compatibility {
			// Sunrise relies on the internal DOS2 ROM on a Turbo R. Our
			// profile needs the DOS2 kernel in the cartridge, so skip the
			// conditional jump at 7F72h that bypasses its installation.
			clear(roms.SunriseCartridge[0x3f72:0x3f74])
		}
	}
	if opts.classnet == "ym3802" && !opts.teacher && !opts.vsx && opts.storage == "none" {
		image, err := readOptionalNetshell(opts.roms)
		if err != nil {
			return roms, err
		}
		firmware.PatchNetshellRAMDisk(image)
		roms.CPM = image
	}
	if roms.CBIOS == nil && len(roms.CPM) == 0 &&
		(opts.storage == "none" || (opts.vsx || opts.storage == "files") && !opts.hasFileDrives()) {
		roms.Console = vsx.ServiceConsoleROM()
	}
	roms.ExpandCartridgeSlot = opts.expandCartridgeSlot
	roms.EmptyCartridgeSlot = opts.emptyCartridgeSlot
	roms.CartridgeAddons = opts.cartridgeAddons
	roms.SoundCartridges = opts.soundCartridges
	if opts.soundCartridge != "" {
		var err error
		roms.Cartridge, err = msx.NewSoundCartridge(opts.soundCartridge)
		if err != nil {
			return roms, err
		}
	} else if opts.cartridge != "" {
		var err error
		roms.Cartridge, err = loadCartridge(opts.cartridge, opts.mapper)
		if err != nil {
			return roms, err
		}
	}
	if err := opts.ethernet.loadROM(root, &roms); err != nil {
		return roms, err
	}
	locale := msxtext.Locale(opts.locale)
	if locale == "" {
		locale = hostLocale()
	}
	roms.KeyboardLayout = opts.keyboard
	return firmware.Localize(roms, locale)
}

func loadCartridge(path, mapperName string) (*msx.CartridgeImage, error) {
	data, err := readImage(path, msx.MaxCartridgeSize)
	if err != nil {
		return nil, err
	}
	mapper := msx.CartridgeMapper(mapperName)
	if mapper == "auto" || mapper == "" {
		mapper, err = automaticMapper(data)
		if err != nil {
			return nil, err
		}
	}
	return msx.NewCartridge(data, mapper)
}

func supportsNextor(rom []byte, sunrise bool) bool {
	expected := "0f66c11580cb28176833cd06886e42d530d6fbca85539d1c8b86fb5bd7eaedba"
	if sunrise {
		expected = "bcdbbeea08401a929acb6ce9f8689db67c56fcd56bd16fdffde8e6a9f4af9bd6"
	}
	return fmt.Sprintf("%x", sha256.Sum256(rom)) == expected
}

func readFixedROM(path string, size int) ([]byte, error) {
	data, err := readImage(path, size)
	if err != nil {
		return nil, err
	}
	if len(data) != size {
		return nil, localize.Errorf("%s: expected exactly %d bytes", path, size)
	}
	return data, nil
}

func readImage(path string, limit int) (_ []byte, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if len(data) > limit {
		return nil, localize.Errorf("%s: image exceeds %d bytes", path, limit)
	}
	return data, err
}

func readCassette(path string) (*cassette.CAS, error) {
	if path == "" {
		return nil, nil
	}
	data, err := readImage(path, cassette.MaxCASSize)
	if err != nil {
		return nil, err
	}
	tape, err := cassette.NewCAS(data)
	if err != nil {
		return nil, localize.Errorf("%s: %w", path, err)
	}
	return tape, nil
}

func runWithFrontend(ctx context.Context, opts options, frontend machineFrontend) (err error) {
	roms, err := loadROMs(opts)
	if err != nil {
		return err
	}
	tape, err := readCassette(opts.tape)
	if err != nil {
		return err
	}
	disks, err := openImageDisks(ctx, opts.images, opts.diskHardware == "sunrise")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, disks.close()) }()
	codepage := roms.Language.Codec.OEMCodepage()
	var storage *vsxStorage
	if opts.vsx || opts.storage == "files" {
		storage, err = openVSXStorage(ctx, opts, codepage, disks)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, storage.close()) }()
	}
	files, closeFiles, err := openDirectoryDrives(opts, codepage, storage)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeFiles()) }()
	cpmROM, err := loadNetshell(opts)
	if err != nil {
		return err
	}
	store, err := openNVRAM(opts, roms)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.close()) }()
	return frontend(ctx, opts, roms, tape, disks, files, cpmROM, storage, store)
}

func loadNetshell(opts options) ([]byte, error) {
	if opts.vsx || opts.storage != "files" || !opts.hasFileDrives() {
		return nil, nil
	}
	return readOptionalNetshell(opts.roms)
}

const (
	moonSoundWaveROM = "yrw801.rom"
	opnaRhythmROM    = "ym2608_adpcm_rom.bin"
	fsCA1FirmwareROM = "fs-ca1.rom"
)

func soundROMPath(root, name string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, "sound", name)
}

func sfgROMSize(model string) int {
	if model == "sfg-05" {
		return msx.SFG05ROMSize
	}
	return msx.SFG01ROMSize
}

func loadMoonSoundROM(opts options) (*audio.MoonSoundROM, error) {
	path := opts.moonsoundROM
	if path == "" {
		path = soundROMPath(opts.roms, moonSoundWaveROM)
		if path == "" {
			return nil, nil
		}
	}
	data, err := readImage(path, audio.MoonSoundROMSize)
	if opts.moonsoundROM == "" && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rom, err := audio.NewMoonSoundROM(data)
	if err != nil {
		return nil, localize.Errorf("%s: %w", path, err)
	}
	return rom, nil
}

func loadOPNARhythmROM(opts options) (*audio.OPNARhythmROM, error) {
	path := opts.opnaROM
	if path == "" {
		path = soundROMPath(opts.roms, opnaRhythmROM)
		if path == "" {
			return nil, nil
		}
	}
	data, err := readImage(path, audio.OPNARhythmROMSize)
	if opts.opnaROM == "" && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rom, err := audio.NewOPNARhythmROM(data)
	if err != nil {
		return nil, localize.Errorf("%s: %w", path, err)
	}
	return rom, nil
}

func readOptionalNetshell(root string) ([]byte, error) {
	image, err := readImage(filepath.Join(root, "net", "cpm-netshell.rom"), msx.PageSize)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err == nil && len(image) != msx.PageSize {
		return nil, localize.Errorf("cpm-netshell.rom: expected exactly %d bytes", msx.PageSize)
	}
	return image, err
}
