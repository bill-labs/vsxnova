package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"go.one-one.info/emulation/ay"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/guestenv"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
	"go.one-one.info/vsxnova/internal/midihost/receiver"
	"go.one-one.info/vsxnova/internal/serialhost"
	msxtext "go.one-one.info/vsxnova/text"
	sn "go.one-one.info/sn-go"
)

type vsxImageSpec struct {
	path       string
	partition  uint32
	writable   bool
	controller string
	bus        string
	port       int
	hasPort    bool
}

const (
	firmwareNative  = "native"
	firmwareBuiltin = "builtin"
)

const cbiosNextorMinRAM = 128 // KiB

type options struct {
	debugOptions
	roms, model, cartridge, mapper, tape, locale  string
	psg                                           ay.Model
	soundCartridge                                msx.SoundCartridgeProfile
	firmware, nvram                               string
	rtcZone                                       string
	keyboard                                      msx.KeyboardLayout
	qtKeyboardMode                                string
	qtKeyboardShortcut                            string
	storage, disk, diskHardware, compat           string
	driveRoots                                    [8]string
	emptyFileDrives                               [8]bool
	vsx                                           bool
	vsxImages                                     [8]vsxImageSpec
	images                                        [imageSlots]imageSpec
	ram, fields, mouse                            int
	mute, v9990, darky, moonsound, mp3msx, serial bool
	v9990SquarePixels                             bool
	darkyJunior                                   bool
	serialReceive                                 msx.SerialReceiveConfig
	schedulerWindowOverride                       *time.Duration
	playback                                      playbackOptions
	mmm                                           bool
	moonsoundROM                                  string
	moonsoundRAMKiB                               int
	opna                                          bool
	opnaROM                                       string
	msxAudio                                      bool
	msxAudioROM                                   string
	msxAudioStereo                                bool
	msxAudioExpandedRAM                           bool
	fsCA1, fsCA1BootSynth                         bool
	sfg, sfgROM                                   string
	soundFonts                                    []soundFontSpec
	classnet                                      string
	serialLink                                    serialhost.Config
	muntROMs                                      receiver.MuntROMs
	midiGainDB                                    float64
	midiMuted                                     bool
	midiEffectsOff                                midihost.Effects
	midiReverb                                    *midihost.ReverbSettings
	midiChorus                                    *midihost.ChorusSettings
	midiQuality                                   *midihost.QualitySettings
	midiBankSelect                                midihost.BankSelectMode
	midiBankSelectOverride                        bool
	classListen, classConnect, classHub           string
	classKeyFile                                  string
	station                                       byte
	teacher                                       bool
	ethernet                                      ethernetDevice
	netdevs                                       map[string]netdevOpen

	tapeDeck, removableCartridge, cartridgeConfigured bool
	expandCartridgeSlot, emptyCartridgeSlot           bool
	cartridgeAddons                                   [msx.SubslotCount - 1]msx.CartridgeAddon
	soundCartridges                                   []msx.SoundCartridgeProfile
	slotPlan                                          *msx.SlotPlan
}

const (
	maxSerialGraceMS   = 10_000
	maxSerialQueueSize = 3 << 20
)

func serialGraceDefault(backend string) int64 {
	switch backend {
	case "tcp", "tcp-listen", "unix", "unix-listen", "websocket":
		return 2000
	}
	return 0
}

// Size for the fastest programmable input, even if the guest later changes
// the clock or framing. One queue entry holds one payload byte.
func serialQueueSize(graceMS int64, adapter string) int {
	if graceMS <= 0 || graceMS > maxSerialGraceMS {
		return 0
	}
	// The 8251 can use the 1.8432 MHz timer at divisor one, x1, 5N1.
	baud, bits := int64(1843200), int64(7)
	if adapter == "ym3802" {
		// 500 kHz / 16, 7N1.
		baud, bits = 31250, 9
	}
	return int((baud*graceMS + bits*1000 - 1) / (bits * 1000))
}

const japaneseGuestLocaleAvailable = false

func guestLocaleAvailable(locale msxtext.Locale) bool {
	_, known := locale.Profile()
	return known && (locale != msxtext.Japanese || japaneseGuestLocaleAvailable)
}

const commandHelp = `Usage: vsxnova [options]

Machine
  -machine msx1|msx2|msx2plus|turbor   Default msx2plus
  -psg ym2149|ay-3-8910               Built-in PSG model; default ym2149
  -firmware builtin|native           Default builtin, using embedded C-BIOS.
  -roms path=DIRECTORY               Required for native firmware and external device ROMs.
  -m SIZE                            Mapper RAM in KiB, or use K and M suffixes
  -locale %-28s Default: Qt interface or host language
  -keyboard auto|international|uk|yamaha|fr|de|jis|50on
  -nvram-store PATH                  Directory for battery data and VSX settings
  -rtc-zone ZONE                     SYSTEM, an IANA zone, a UTC offset or POSIX TZ rules
  -mute                              Disable host audio synthesis and playback
  -audio-buffer-ms N                 Playback queue limit in ms (0 uses the backend default)
  -audio-prefill-ms N                Audio to queue before playback starts, in ms (0 uses the default)
  -audio-stats                       Report playback queue and timing statistics to stderr
  -serial-rx-grace-ms N              Overrun grace 0..10000 ms (TCP/Unix/hub 2000, otherwise 0)
  -serial-rx-queue N                 Waiting bytes 1..3145728 (automatic from grace and UART)
  -scheduler-window-ms N            Maximum scheduler window (0: follow field and serial deadlines; default 4 with classroom networking, otherwise 0)

Storage
  -vsx enabled=yes|no[,compat=dos1|dos2|cpm22]
                                     Standalone VSX, enabled by default with builtin. DOS1 by default.
  -storage files[,compat=dos1|dos2]  Disk BASIC with file-backed drives and CALL SYSTEM fallback.
                                     CALL SHELL[(0|1|2)] opens VSX Shell directly.
                                     DOS1 fallback by default.
  -storage images|none              Raw images or no drives.
  -disk dos1|nextor|sunrise          Default: dos1. C-BIOS supports nextor with -roms.
                                     Sunrise uses its original BIOS in slot 1 and reserves that slot.
  -drive port=N,path=PATH[,if=floppy|ide][,hw=virt|sunrise][,readonly=on|off]
                                     Raw sector drives with -storage images.
                                     Ports use 0–1 per bus, readonly defaults to off.
                                     DOS1 defaults to floppy, Nextor and Sunrise to IDE.
  -drive slot=N,path=PATH[,type=folder|image][,partition=N][,readonly=on|off]
             [,hw=virt|sunrise][,if=floppy|ide][,port=N]
                                     Standalone VSX or -storage files. Slots 0–7 (A:–H:).
                                     Images default to the whole image (partition=0) and writable.
                                     hw=virt|sunrise exposes the whole image to the guest;
                                     if=floppy|ide selects its bus (default ide).
                                     With -storage files, controller ports are available in the fallback shell.
  -cartridge path=PATH[,mapper=auto|plain|ascii8|ascii16|konami|konami-scc|fmpac]
                                     Battery boards also accept ascii16-sram2,
                                     ascii8-sram8 and its bit7 variants.
  -cartridge model=megaram|none|empty|snatcher|sd-snatcher|expanded
                                     MegaRAM (default), no board, empty removable slot, or Konami SCC+.
  -device scc,model=snatcher|sd-snatcher|expanded
                                     Install a Konami SCC+ sound board in a free subslot.
  -expand-slot1                      Expand the external slot. The main cartridge uses 1-0.
  -slot-addon subslot=1|2|3,model=megaram|snatcher|sd-snatcher|expanded
                                     Add a board to an expanded slot 1 position.
  -tape empty|path=PATH              Empty deck or read-only CAS cassette

Devices
  -device v9990[,square-pixels=on|off]
  -device mp3msx
  -device rs232[,backend=TYPE]       Standard serial cartridge
                                     Raw links for rs232 and classnet:
                                     backend=loopback
                                     backend=tcp|tcp-listen,address=HOST:PORT
                                     backend=unix|unix-listen,address=PATH
                                     backend=serial,device=PATH[,baud=N,format=8N1]
  -device darky[,model=original|jr]    Two AY8930s (default) or two AY-3-8910s
  -device mmm                        Musical Memory Mapper with SN76489AN
  -device moonsound[,rom=PATH][,ram=128k|512k|2m]  Optional 2 MiB YRW801 wave ROM
  -device opna[,rom=PATH]             Makoto-compatible YM2608, optional 8 KiB rhythm ROM
  -device msx-audio[,model=nms1205|fs-ca1][,rom=PATH][,stereo=on][,ram=32k|256k]
                                     Y8950 with Philips Music-BOX or Panasonic FS-CA1 firmware
                                     FS-CA1: boot=basic|synth
  -device sfg-01|sfg-05[,rom=PATH]   Yamaha FM Sound Synthesizer Unit with MBIOS
  -device mouse[,port=1|2]
  -device msx-midi,soundfont=PATH[,gain-db=DB][,mute=on|off]  MIDI output from Turbo R or Yamaha SFG
                                     Repeat soundfont=PATH in priority order, optionally followed by bank-offset=N
                                     Optional: bank-select=gs|gm|xg|mma
  -device msx-midi,engine=munt,control-rom=PATH,pcm-rom=PATH[,gain-db=DB][,mute=on|off]
  -device classnet,hw=ym3802|rs232,role=teacher|student[,station=N]
                                     Built-in teacher hub: listen=HOST:PORT[,hub=NAME]
                                     Remote teacher: connect=HOST:PORT[,teacher-key-file=PATH]
                                     Student: connect=HOST:PORT, station defaults to automatic
                                     Use a raw backend instead of connect or listen for a direct cable.

Ethernet
  -device denyonet,netdev=ID[,firmware=tcp|eth][,mac=MAC]
  -device virtual,netdev=ID[,mode=tcp|eth][,mac=MAC]
  -netdev tap,id=ID[,ifname=IFACE][,script=PATH][,downscript=PATH]
  -netdev tap,id=ID,fd=FD             Use an inherited TAP descriptor
  -netdev tap,id=ID,br=BRIDGE[,helper=PATH]
  -netdev vde,id=ID[,sock=PATH][,port=N][,group=GROUP][,mode=OCTAL]
  -netdev user,id=ID[,net=CIDR][,host=ADDR][,dhcpstart=ADDR][,dns=ADDR]
                                     Slirp NAT. See README for the full list and hostfwd.

Double commas inside a path, for example path=Games,,part2/game.rom.
`

func parseOptions(args []string, output io.Writer) (options, error) {
	opts := options{diskHardware: "virt"}
	flags := flag.NewFlagSet("vsxnova", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.Usage = func() {
		locales := "en|ru|uk|be|it|de|fr"
		if japaneseGuestLocaleAvailable {
			locales += "|" + string(msxtext.Japanese)
		}
		fmt.Fprint(output, localize.Format(hostMessageLanguage(), commandHelp, locales))
	}
	var drives, devices []string
	flags.Func("drive", "", func(value string) error {
		drives = append(drives, value)
		return nil
	})
	flags.Func("device", "", func(value string) error {
		devices = append(devices, value)
		return nil
	})
	flags.Func("netdev", "", opts.addNetdev)
	flags.Func("roms", "", func(value string) error {
		return parsePath(value, &opts.roms)
	})
	flags.Func("tape", "", opts.parseTape)
	flags.Func("cartridge", "", opts.parseCartridge)
	flags.BoolVar(&opts.expandCartridgeSlot, "expand-slot1", false, "")
	flags.Func("slot-addon", "", opts.parseCartridgeAddon)
	flags.Func("m", "", func(value string) error {
		ram, err := parseRAM(value)
		opts.ram = ram
		return err
	})
	flags.StringVar(&opts.model, "machine", "msx2plus", "")
	flags.Func("psg", "", func(value string) error {
		switch value {
		case "ym2149":
			opts.psg = ay.YM2149
		case "ay-3-8910":
			opts.psg = ay.AY38910
		default:
			return localize.New("PSG model must be ym2149 or ay-3-8910")
		}
		return nil
	})
	flags.StringVar(&opts.firmware, "firmware", firmwareBuiltin, "")
	flags.StringVar(&opts.nvram, "nvram-store", "", "")
	flags.Func("rtc-zone", "", func(value string) error {
		value = strings.TrimSpace(value)
		if value == "" {
			return localize.Errorf("specify an RTC time zone or SYSTEM")
		}
		if err := guestenv.Validate(guestenv.TimeZone, value); err != nil {
			return err
		}
		opts.rtcZone = value
		return nil
	})
	flags.StringVar(&opts.locale, "locale", "", "")
	flags.Func("keyboard", "", func(value string) error {
		if value == "auto" {
			opts.keyboard = ""
			return nil
		}
		layout := msx.KeyboardLayout(value)
		if !layout.Valid() {
			return localize.Errorf("unknown MSX keyboard %q", value)
		}
		opts.keyboard = layout
		return nil
	})
	flags.StringVar(&opts.storage, "storage", "", "")
	flags.StringVar(&opts.disk, "disk", "", "")
	flags.Func("vsx", "", opts.parseVSX)
	flags.BoolVar(&opts.mute, "mute", false, "")
	flags.IntVar(&opts.playback.bufferMS, "audio-buffer-ms", 0, "")
	flags.IntVar(&opts.playback.prefillMS, "audio-prefill-ms", 0, "")
	var serialGraceMS int64
	var graceSet, queueSet bool
	flags.Int64Var(&serialGraceMS, "serial-rx-grace-ms", 0, "")
	flags.IntVar(&opts.serialReceive.Capacity, "serial-rx-queue", 0, "")
	flags.Func("scheduler-window-ms", "", func(value string) error {
		window, err := parseSchedulerWindow(value)
		if err != nil {
			return err
		}
		opts.schedulerWindowOverride = &window
		return nil
	})
	flags.BoolVar(&opts.playback.stats, "audio-stats", false, "")
	addDebugFlags(flags, &opts)
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	switch {
	case flags.NArg() != 0:
		return opts, localize.Errorf("unexpected argument %q", flags.Arg(0))
	case opts.fields < 0:
		return opts, localize.New("-fields cannot be negative")
	}
	for _, device := range devices {
		if err := opts.addDevice(device); err != nil {
			return opts, err
		}
	}
	var nativeFlag string
	var vsxExplicit bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "serial-rx-grace-ms":
			graceSet = true
		case "serial-rx-queue":
			queueSet = true
		case "storage", "disk":
			nativeFlag = "-" + f.Name
		case "vsx":
			vsxExplicit = true
		}
	})
	if !graceSet {
		backend := opts.serialLink.Backend
		if opts.classnet != "" && backend == "" {
			backend = "websocket"
		}
		serialGraceMS = serialGraceDefault(backend)
	}
	if serialGraceMS < 0 || serialGraceMS > maxSerialGraceMS {
		return opts, localize.Errorf("-serial-rx-grace-ms must be between 0 and %d", maxSerialGraceMS)
	}
	if !queueSet {
		opts.serialReceive.Capacity = serialQueueSize(serialGraceMS, opts.classnet)
	} else if opts.serialReceive.Capacity < 1 || opts.serialReceive.Capacity > maxSerialQueueSize {
		return opts, localize.Errorf("-serial-rx-queue must be between 1 and %d bytes", maxSerialQueueSize)
	}
	opts.serialReceive.Grace = time.Duration(serialGraceMS) * time.Millisecond
	if err := opts.playback.validate(); err != nil {
		return opts, err
	}
	switch opts.firmware {
	case firmwareBuiltin:
		if opts.classnet != "" {
			return opts, localize.New("classnet requires -firmware native")
		}
		if opts.serial && opts.roms == "" {
			return opts, localize.New("standard RS-232 requires -roms path=DIRECTORY")
		}
	case firmwareNative:
		if opts.roms == "" {
			return opts, localize.New("-roms path=DIRECTORY is required with -firmware native")
		}
	default:
		return opts, localize.Errorf("unsupported -firmware %q; use builtin or native", opts.firmware)
	}
	switch opts.model {
	case "msx1", "msx2", "msx2plus", "turbor":
	default:
		return opts, localize.Errorf("unsupported -machine %q", opts.model)
	}
	if opts.locale != "" && !guestLocaleAvailable(msxtext.Locale(opts.locale)) {
		return opts, localize.Errorf("unsupported -locale %q", opts.locale)
	}
	if opts.hasMIDI() && opts.model != "turbor" && opts.sfg == "" {
		return opts, localize.New("-device msx-midi requires Turbo R or a Yamaha SFG module")
	}
	if opts.sfg != "" && (opts.classnet != "" || opts.serial) {
		return opts, localize.New("Yamaha SFG cannot be combined with classnet or standard RS-232")
	}
	if opts.classnet != "" && opts.serial {
		return opts, localize.New("classnet and standard RS-232 cannot be used together")
	}
	if opts.mmm && opts.ethernet.kind == "denyonet" {
		return opts, localize.New("DenYoNet and Musical Memory Mapper require slot 2-0")
	}
	if err := opts.validateCartridgeSlot(); err != nil {
		return opts, err
	}
	if err := opts.validateEthernet(); err != nil {
		return opts, err
	}
	if opts.firmware == firmwareBuiltin && !vsxExplicit && nativeFlag == "" {
		opts.vsx = true
	}
	if opts.vsx {
		if nativeFlag != "" {
			return opts, localize.Errorf("%s requires -vsx enabled=no", nativeFlag)
		}
		if opts.classnet != "" {
			return opts, localize.New("the built-in disk subsystem requires original Disk BASIC with the classroom network")
		}
		err := opts.configureFileDrives(drives, true)
		return opts, err
	}
	if err := opts.configureStorage(drives); err != nil {
		return opts, err
	}
	if opts.firmware == firmwareBuiltin {
		if opts.disk == "nextor" {
			if opts.roms == "" {
				return opts, localize.New("Nextor requires -roms path=DIRECTORY")
			}
			if opts.mapperRAM() < cbiosNextorMinRAM {
				if opts.ram != 0 {
					return opts, localize.Errorf("Nextor with C-BIOS requires at least %d KiB of mapper RAM", cbiosNextorMinRAM)
				}
				opts.ram = cbiosNextorMinRAM
			}
		} else if opts.storage != "none" || opts.disk != "dos1" {
			return opts, localize.New("C-BIOS disk images require -disk nextor or -vsx enabled=yes")
		}
	}
	return opts, nil
}

func parseSchedulerWindow(value string) (time.Duration, error) {
	ms, err := strconv.ParseInt(value, 10, 64)
	if err != nil || ms < 0 || ms > sn.MaxInt64/int64(time.Millisecond) {
		return 0, localize.New("scheduler window must be a nonnegative number of milliseconds")
	}
	return time.Duration(ms) * time.Millisecond, nil
}

func defaultSchedulerWindow(classroom bool) time.Duration {
	if classroom {
		return 4 * time.Millisecond
	}
	return 0
}

func (opts options) schedulerWindow() time.Duration {
	if opts.schedulerWindowOverride != nil {
		return *opts.schedulerWindowOverride
	}
	return defaultSchedulerWindow(opts.classnet != "" || opts.serialLink.Backend != "")
}

func (opts *options) configureStorage(drives []string) error {
	if mode, extra, ok := strings.Cut(opts.storage, ","); ok {
		if mode != "files" {
			return localize.New("storage properties require -storage files")
		}
		properties, err := parseProperties(extra, "compat")
		if err != nil {
			return err
		}
		opts.storage, opts.compat = mode, properties["compat"]
		if opts.compat != "dos1" && opts.compat != "dos2" {
			return localize.New("storage files compat must be dos1 or dos2")
		}
	}
	explicitFiles := opts.storage == "files"
	if opts.storage == "" {
		switch {
		case opts.disk == "nextor" || opts.disk == "sunrise":
			opts.storage = "images"
		case len(drives) != 0:
			opts.storage = "files"
		default:
			opts.storage = "none"
		}
	}
	if opts.disk == "" {
		opts.disk = "dos1"
	}
	switch opts.disk {
	case "dos1":
	case "nextor", "sunrise":
		if opts.storage != "images" {
			return localize.Errorf("-disk %s requires -storage images", opts.disk)
		}
	default:
		return localize.Errorf("unsupported -disk %q", opts.disk)
	}
	if opts.classnet != "" && opts.disk == "nextor" {
		return localize.New("Nextor and the Yamaha classroom ROMs share DOS workspace")
	}
	if opts.disk == "sunrise" {
		switch {
		case opts.firmware != firmwareNative:
			return localize.New("-disk sunrise requires -firmware native")
		case opts.expandCartridgeSlot || opts.removableCartridge || opts.cartridgeConfigured && !opts.emptyCartridgeSlot:
			return localize.New("-disk sunrise reserves slot 1 for the Sunrise cartridge")
		}
		opts.diskHardware = "sunrise"
	}
	switch opts.storage {
	case "none":
		if len(drives) != 0 {
			return localize.New("-storage none has no drive attachments")
		}
	case "files":
		if opts.compat == "" {
			opts.compat = "dos2"
		}
		return opts.configureFileDrives(drives, explicitFiles)
	case "images":
	default:
		return localize.Errorf("unsupported -storage %q", opts.storage)
	}
	var selectedHardware string
	for _, drive := range drives {
		properties, err := parseProperties(drive, "port", "path", "if", "hw", "readonly")
		if err != nil {
			return localize.Errorf("-drive: %w", err)
		}
		hasIDE := opts.disk == "nextor" || opts.disk == "sunrise"
		bus := properties["if"]
		if bus == "" {
			bus = "floppy"
			if hasIDE {
				bus = "ide"
			}
		}
		var base int
		switch bus {
		case "ide":
			if !hasIDE {
				return localize.New("IDE images require -disk nextor or -disk sunrise")
			}
		case "floppy":
			base = floppyBase
		default:
			return localize.Errorf("unsupported image bus %q; use floppy or ide", bus)
		}
		port, err := driveIndex(properties, "port", 2, func(i int) bool { return opts.images[base+i].configured })
		if err != nil {
			return err
		}
		image := imageSpec{path: properties["path"], configured: true}
		switch properties["readonly"] {
		case "on":
		case "", "off":
			image.writable = true
		default:
			return localize.New("drive readonly must be on or off")
		}
		if hw := properties["hw"]; hw != "" && opts.disk == "nextor" {
			if hw != "virt" && hw != "sunrise" {
				return localize.Errorf("unsupported Nextor hardware %q", hw)
			}
			if selectedHardware != "" && selectedHardware != hw {
				return localize.New("all Nextor drives share one controller; conflicting hw properties")
			}
			selectedHardware, opts.diskHardware = hw, hw
		}
		if hw := properties["hw"]; opts.disk == "sunrise" && hw != "" && (bus == "ide" && hw != "sunrise" || bus == "floppy" && hw != "virt") {
			return localize.Errorf("unsupported %s hardware %q with -disk sunrise", bus, hw)
		}
		opts.images[base+port] = image
	}
	return nil
}

func (opts *options) parseVSX(value string) error {
	properties, err := parseProperties(value, "enabled", "compat")
	if err != nil {
		return err
	}
	switch properties["enabled"] {
	case "yes":
		opts.vsx = true
	case "no":
		opts.vsx = false
	default:
		return localize.New("enabled must be yes or no")
	}
	opts.compat = properties["compat"]
	if opts.compat != "" && !opts.vsx {
		return localize.New("compat requires enabled=yes")
	}
	switch opts.compat {
	case "", "dos1", "dos2", "cpm22":
		return nil
	default:
		return localize.Errorf("unsupported disk compatibility %q", opts.compat)
	}
}

func (opts *options) configureFileDrives(drives []string, typed bool) error {
	keys := []string{"slot", "path", "if", "hw", "readonly"}
	if typed {
		keys = append(keys, "type", "partition", "port")
	}
	var ideController string
	for _, drive := range drives {
		properties, err := parseProperties(drive, keys...)
		if err != nil {
			return localize.Errorf("-drive: %w", err)
		}
		slot, err := driveIndex(properties, "slot", len(opts.driveRoots), func(i int) bool {
			return opts.driveRoots[i] != "" || opts.vsxImages[i].path != "" || opts.emptyFileDrives[i]
		})
		if err != nil {
			return err
		}
		path := properties["path"]
		kind := properties["type"]
		_, hasPartition := properties["partition"]
		_, hasPort := properties["port"]
		if kind == "" && (hasPartition || hasPort) {
			kind = "image"
		}
		if path == "" && kind != "empty" && !(kind == "image" && properties["hw"] != "") {
			return localize.New("disk drives require a path")
		}
		if kind == "" && !opts.vsx {
			// Legacy folder specifications accepted readonly and hw without
			// using them. Typed folder drives use the shared validation.
			if properties["if"] != "" {
				return localize.New("folder drives cannot select a bus")
			}
			opts.driveRoots[slot] = path
			continue
		}
		switch kind {
		case "empty":
			for name := range properties {
				if name != "type" && name != "slot" {
					return localize.Errorf("drive %s requires type=image", name)
				}
			}
			opts.emptyFileDrives[slot] = true
		case "folder":
			for _, name := range []string{"partition", "port", "if", "hw", "readonly"} {
				if _, exists := properties[name]; exists {
					return localize.Errorf("drive %s requires type=image", name)
				}
			}
			opts.driveRoots[slot] = path
		case "image":
			spec := vsxImageSpec{path: path, controller: properties["hw"], bus: properties["if"], hasPort: hasPort}
			if hasPort {
				var err error
				spec.port, err = parseDriveIndex(properties["port"], "port", 2)
				if err != nil {
					return err
				}
			}
			if value, ok := properties["partition"]; ok {
				partition, err := strconv.ParseUint(value, 10, 32)
				if err != nil {
					return localize.Errorf("invalid partition %q", value)
				}
				spec.partition = uint32(partition)
			}
			switch properties["readonly"] {
			case "on":
			case "", "off":
				spec.writable = true
			default:
				return localize.New("drive readonly must be on or off")
			}
			switch spec.controller {
			case "":
				if spec.bus != "" || spec.hasPort {
					return localize.New("file-backed drive if and port require hw")
				}
			case "virt", "sunrise":
				if spec.bus == "" {
					spec.bus = "ide"
				}
				if spec.bus != "ide" && (spec.bus != "floppy" || spec.controller != "virt") {
					return localize.Errorf("unsupported %s image bus %q", spec.controller, spec.bus)
				}
				if spec.bus == "ide" {
					if ideController != "" && ideController != spec.controller {
						return localize.New("IDE drives share one controller; conflicting hw properties")
					}
					ideController = spec.controller
				}
				if spec.controller == "sunrise" {
					opts.diskHardware = "sunrise"
				}
			default:
				return localize.Errorf("unsupported disk image hardware %q", spec.controller)
			}
			if path == "" {
				spec.writable = false
			}
			opts.vsxImages[slot] = spec
			opts.emptyFileDrives[slot] = path == ""
		default:
			return localize.New("file-backed drives require type=folder or type=image")
		}
	}
	return nil
}

func parseDriveIndex(value, key string, count int) (int, error) {
	index, err := strconv.Atoi(value)
	if err != nil || index < 0 || index >= count {
		return 0, localize.Errorf("-drive %s must be 0–%d", key, count-1)
	}
	return index, nil
}

func driveIndex(properties map[string]string, key string, count int, occupied func(int) bool) (int, error) {
	if value, ok := properties[key]; ok {
		index, err := parseDriveIndex(value, key, count)
		if err != nil {
			return 0, err
		}
		if occupied(index) {
			return 0, localize.Errorf("-drive %s %d is already configured", key, index)
		}
		return index, nil
	}
	for i := range count {
		if !occupied(i) {
			return i, nil
		}
	}
	return 0, localize.Errorf("no free drive %ss", key)
}

// mapperRAM returns the effective RAM in KiB for the selected machine model.
func (opts options) mapperRAM() int {
	if opts.ram != 0 {
		return opts.ram
	}
	if opts.model == "msx1" {
		return 64
	}
	return msx.RAMPages * msx.PageSize / 1024
}

func parseRAM(value string) (int, error) {
	digits, factor := value, 1
	if strings.HasSuffix(strings.ToLower(value), "k") {
		digits = value[:len(value)-1]
	} else if strings.HasSuffix(strings.ToLower(value), "m") {
		digits, factor = value[:len(value)-1], 1024
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 64/factor || n > 4096/factor || n == 0 || n&(n-1) != 0 {
		return 0, localize.New("RAM must be a power of two between 64 KiB and 4 MiB")
	}
	return n * factor, nil
}

func (opts *options) parseTape(value string) error {
	if opts.tapeDeck {
		return localize.New("only one cassette deck is available")
	}
	if value != "empty" {
		if err := parsePath(value, &opts.tape); err != nil {
			return err
		}
	}
	opts.tapeDeck = true
	return nil
}

func (opts *options) parseCartridge(value string) error {
	if opts.cartridgeConfigured {
		return localize.New("configure the main cartridge position only once")
	}
	properties, err := parseProperties(value, "path", "mapper", "model")
	if err != nil {
		return err
	}
	model := properties["model"]
	if model != "" && model != "empty" {
		if len(properties) != 1 {
			return localize.New("a fixed cartridge board cannot specify a ROM path or mapper")
		}
		switch model {
		case "megaram":
		case "none":
			opts.emptyCartridgeSlot = true
		default:
			profile := msx.SoundCartridgeProfile(model)
			if !msx.SoundCartridgeSupported(profile) {
				return localize.Errorf("unknown cartridge model %q", model)
			}
			opts.soundCartridge = profile
		}
		opts.cartridgeConfigured = true
		return nil
	}
	path, mapper := properties["path"], properties["mapper"]
	if model == "empty" && path != "" || model == "" && path == "" {
		return localize.New("choose a ROM path or model=empty for an empty removable cartridge position")
	}
	if mapper == "" {
		mapper = "auto"
	}
	if mapper != "auto" && !msx.CartridgeMapperSupported(msx.CartridgeMapper(mapper)) {
		return localize.Errorf("unsupported cartridge mapper %q", mapper)
	}
	opts.cartridge, opts.mapper = path, mapper
	opts.cartridgeConfigured, opts.removableCartridge, opts.emptyCartridgeSlot = true, true, true
	return nil
}

func (opts *options) parseCartridgeAddon(value string) error {
	properties, err := parseProperties(value, "subslot", "model")
	if err != nil {
		return err
	}
	position, err := strconv.Atoi(properties["subslot"])
	if err != nil || position < 1 || position >= msx.SubslotCount {
		return localize.New("use subslot 1, 2 or 3 for an add-on board")
	}
	addon := msx.CartridgeAddon(properties["model"])
	if addon == "" || !addon.Valid() {
		return localize.Errorf("unknown slot add-on %q", addon)
	}
	if opts.cartridgeAddons[position-1] != "" {
		return localize.Errorf("subslot 1-%d is already occupied", position)
	}
	opts.cartridgeAddons[position-1] = addon
	return nil
}

func (opts options) validateCartridgeSlot() error {
	megaRAM := !opts.emptyCartridgeSlot && opts.soundCartridge == "" && opts.cartridge == ""
	for _, addon := range opts.cartridgeAddons {
		if addon == "" {
			continue
		}
		if !opts.expandCartridgeSlot {
			return localize.New("slot add-ons require -expand-slot1")
		}
		if addon == msx.CartridgeAddonMegaRAM {
			if megaRAM {
				return localize.New("only one MegaRAM can use I/O port 8Eh")
			}
			megaRAM = true
		}
	}
	return nil
}

func parsePath(value string, destination *string) error {
	properties, err := parseProperties(value, "path")
	if err != nil {
		return err
	}
	if properties["path"] == "" || *destination != "" {
		return localize.New("one nonempty path is required")
	}
	*destination = properties["path"]
	return nil
}

// Like QEMU, a doubled comma is a literal comma in a property value.
func propertyFields(value string) []string {
	var item strings.Builder
	var fields []string
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b == ',' {
			if i+1 == len(value) || value[i+1] != ',' {
				fields = append(fields, item.String())
				item.Reset()
				continue
			}
			i++
		}
		item.WriteByte(b)
	}
	return append(fields, item.String())
}

func parseProperties(value string, allowed ...string) (map[string]string, error) {
	fields := propertyFields(value)
	return namedProperties(fields, allowed...)
}

func namedProperties(fields []string, allowed ...string) (map[string]string, error) {
	properties := make(map[string]string, len(fields))
	for _, field := range fields {
		key, value, ok := strings.Cut(field, "=")
		if !ok || value == "" {
			return nil, localize.Errorf("expected a property in name=value form, got %q", field)
		}
		valid := false
		for _, name := range allowed {
			if key == name {
				valid = true
				break
			}
		}
		if !valid {
			return nil, localize.Errorf("unknown property %q", key)
		}
		if _, exists := properties[key]; exists {
			return nil, localize.Errorf("duplicate property %q", key)
		}
		properties[key] = value
	}
	return properties, nil
}

func hostMessageLanguage() string {
	if language := localize.EnvironmentLanguage(); language != "" {
		return language
	}
	return string(hostLocale())
}

func hostLocale() msxtext.Locale {
	for _, variable := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		value := os.Getenv(variable)
		if value == "" {
			continue
		}
		if i := strings.IndexAny(value, "_-.@"); i >= 0 {
			value = value[:i]
		}
		locale := msxtext.Locale(strings.ToLower(value))
		if guestLocaleAvailable(locale) {
			return locale
		}
		return msxtext.English
	}
	for _, language := range systemLanguages() {
		locale := msxtext.Locale(strings.ToLower(language))
		if guestLocaleAvailable(locale) {
			return locale
		}
	}
	return msxtext.English
}
