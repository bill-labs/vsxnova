//go:build msxqt

package main

/*
#include <stdint.h>
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime/cgo"
	"strconv"
	"strings"
	"sync/atomic"
	"unsafe"

	"go.one-one.info/clock/timezone"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/vsxnova/audio"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
	"go.one-one.info/vsxnova/internal/rtczone"
	"go.one-one.info/vsxnova/internal/serialhost"
)

type qtChoice struct{ Value, Label string }
type qtField struct {
	Key, Label, Value, Group, Picker string
	Placeholder                      string `json:",omitempty"`
	Choices                          []qtChoice
	DeviceName                       string `json:",omitempty"`
	BrowseFrom                       string `json:",omitempty"`
	DownloadURL                      string `json:",omitempty"`
	Collection                       bool   `json:",omitempty"`
	ResolvedPath                     string `json:",omitempty"`
	Automatic                        bool   `json:",omitempty"`
	InheritedLabel                   string `json:",omitempty"`
	Effective                        string `json:",omitempty"`
}

var qtMachineModels = []string{"msx1", "MSX1", "msx2", "MSX2", "msx2plus", "MSX2+", "turbor", "MSX turbo R"}

func qtMachineModelName(model string) string {
	for i := 0; i < len(qtMachineModels); i += 2 {
		if qtMachineModels[i] == model {
			return qtMachineModels[i+1]
		}
	}
	return model
}

var qtKeyboardLayouts = []qtChoice{
	{"international", "International QWERTY"},
	{"uk", "British QWERTY"},
	{"yamaha", "Yamaha JCUKEN"},
	{"fr", "French AZERTY"},
	{"de", "German DIN"},
	{"jis", "Japanese JIS"},
	{"50on", "Japanese 50-on"},
}

var qtSCCBoards = []qtChoice{
	{"snatcher", "Konami SCC+ (Snatcher)"},
	{"sd-snatcher", "Konami SCC+ (SD Snatcher)"},
	{"expanded", "Konami SCC+ (128 KiB)"},
}

func (p qtProfile) usesCBIOSNextor() bool {
	return p.value("firmware") == "builtin" && p.value("disks") == "images"
}

func (p qtProfile) flatRAMAvailable() bool {
	return p.value("machine") == "msx1" && p.value("ram") == "64"
}

func (p qtProfile) flatRAM() bool {
	return p.flatRAMAvailable() && p.value("no-mapper") == "on"
}

var qtDefaults = map[string]string{
	"machine": "msx1", "firmware": "builtin", "locale": "host", "keyboard": "auto", "disks": "vsx", "compat": "dos1",
	"psg": "ym2149", "darky-model": "original",
	"controller": "virt",
	"mapper":     "auto", "no-mapper": "on", "ethernet": "off", "ethernet-mode": "tcp", "ethernet-connection": "user", "adapter": "off",
	"serial-backend": "off", "classroom-backend": "websocket", "serial-format": "8N1", "serial-port": "manual",
	"ethernet-user-ipv4": "on", "ethernet-user-ipv6": "on", "ethernet-user-restrict": "off",
	"ethernet-tap-attachment": "interface", "ethernet-tap-run-up": "on", "ethernet-tap-run-down": "on",
	"role": "student", "nvram": "nvram", "midi-engine": "fluidsynth",
	"classroom-hosting": "embedded", "classroom-listen": qtLocalClassroomHub,
	"msx-audio-model":   "nms1205",
	"moonsound-ram":     "2m",
	"sfg":               "off",
	"keyboard-shortcut": defaultInputShortcut,
	"rtc-zone-mode":     "saved", "rtc-zone-name": "UTC", "rtc-zone-offset": "UTC+00",
}

func (p qtProfile) value(key string) string {
	if key == "serial-baud" && p.Values[key] == "" {
		return strconv.Itoa(serialhost.DefaultBaud(p.value("adapter")))
	}
	switch key {
	case "locale", "keyboard", "keyboard-mode", "rtc-zone-mode":
		if p.Values[key] == "" && p.regionDefaults[key] != "" {
			return p.regionDefaults[key]
		}
	case "rtc-zone-name", "rtc-zone-offset":
		if p.Values["rtc-zone-mode"] == "" && p.regionDefaults[key] != "" {
			return p.regionDefaults[key]
		}
	case "keyboard-shortcut":
		if p.Values[key] == "" && p.regionDefaults[key] != "" {
			return p.regionDefaults[key]
		}
	case "scheduler-window-ms":
		if p.Values[key] == "" {
			return strconv.FormatInt(defaultSchedulerWindow(p.classroomAdapter() || p.value("adapter") == "svi" && p.serialBackend() != "off").Milliseconds(), 10)
		}
	case "sunrise-floppy":
		if p.Values[key] == "" {
			// A mounted floppy implies a separate Disk ROM unless explicitly disabled.
			if p.Values["floppy-1"] != "" || p.Values["floppy-2"] != "" {
				return "on"
			}
			return "off"
		}
	case "expand-slot1", "removable-cartridge":
		if p.value("disk") == "sunrise" {
			return "off"
		}
	}

	if key == "compat" && p.Values[key] == "" && p.value("disk-basic") == "on" {
		return "dos2"
	}
	if key == "disk" {
		if p.value("firmware") == "builtin" {
			if p.usesCBIOSNextor() {
				return "nextor"
			}
			return "dos1"
		}
		if v := p.Values[key]; (v == "nextor" || v == "sunrise") && p.value("disks") == "images" {
			return v
		}
		return "dos1"
	}
	if key == "disk-basic" && (p.value("firmware") != "native" || p.Values[key] != "on") {
		return "off"
	}
	if p.Values[key] == "" {
		switch key {
		case "ram":
			return strconv.Itoa(options{model: p.value("machine")}.mapperRAM())
		case "munt-rom-set":
			for _, model := range []string{"mt32", "cm32l"} {
				if regularROM(muntROMPath(p.romRoot, model, "control"), 64<<10) &&
					regularROM(muntROMPath(p.romRoot, model, "pcm"), muntPCMSize(model)) {
					return model
				}
			}
			return "mt32"
		case "nvram", "serial-backend", "classroom-backend", "classroom-hosting", "serial-port", "serial-format":
			return qtDefaults[key]
		}
	}
	if v, ok := p.Values[key]; ok {
		return v
	}
	if key == "classroom-connect" && p.value("role") == "student" {
		return qtLocalClassroomHub
	}
	if drive, ok := strings.CutSuffix(key, "-write"); ok {
		if isQtDriveKey(drive) || drive == "floppy-1" || drive == "floppy-2" || drive == "ide-1" || drive == "ide-2" {
			return "on"
		}
	}
	return qtDefaults[key]
}

func (p qtProfile) guestLocale(interfaceLanguage string) string {
	if language := p.value("locale"); language != "host" {
		return language
	}
	return interfaceLanguage
}

func regularROM(path string, size int64) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == size
}

func muntROMPath(root, model, part string) string {
	return soundROMPath(root, filepath.Join("munt", model+"-"+part+".rom"))
}

func muntPCMSize(model string) int64 {
	if model == "cm32l" {
		return 1 << 20
	}
	return 512 << 10
}

func (p qtProfile) romSource(key string) (browseFrom, found string) {
	root := p.romRoot
	var name string
	var size int64
	switch key {
	case "moonsound-rom":
		name, size = moonSoundWaveROM, audio.MoonSoundROMSize
	case "opna-rom":
		name, size = opnaRhythmROM, audio.OPNARhythmROMSize
	case "msx-audio-rom":
		name, size = "nms1205.rom", 2*msx.PageSize
	case "fs-ca1-rom":
		name, size = fsCA1FirmwareROM, msx.FSCA1ROMSize
	case "sfg-01-rom", "sfg-05-rom":
		model := strings.TrimSuffix(key, "-rom")
		name, size = model+".rom", int64(sfgROMSize(model))
	case "cartridge":
		if _, explicit := p.Values[key]; explicit {
			return root, ""
		}
		if p.value("mapper") != "fmpac" {
			return root, ""
		}
		name, size = "fmpac.rom", 4*msx.PageSize
	case "munt-control-rom", "munt-pcm-rom":
		model := p.value("munt-rom-set")
		if model != "mt32" && model != "cm32l" {
			return soundROMPath(root, "munt"), ""
		}
		part, otherPart, expected := "control", "pcm", int64(64<<10)
		if key == "munt-pcm-rom" {
			part, otherPart, expected = "pcm", "control", muntPCMSize(model)
		}
		candidate := muntROMPath(root, model, part)
		other := filepath.Base(p.value("munt-" + otherPart + "-rom"))
		for _, different := range []string{"mt32", "cm32l"} {
			if different != model && strings.EqualFold(other, different+"-"+otherPart+".rom") {
				return candidate, ""
			}
		}
		if regularROM(candidate, expected) {
			return candidate, candidate
		}
		return candidate, ""
	default:
		return "", ""
	}
	candidate := soundROMPath(root, name)
	if regularROM(candidate, size) {
		return candidate, candidate
	}
	return candidate, ""
}

func (p qtProfile) midiDeviceSpec() string {
	value := p.value
	escape := func(v string) string { return strings.ReplaceAll(v, ",", ",,") }
	romPath := func(key string) string {
		path := p.resolvePath(value(key))
		if path == "" {
			_, path = p.romSource(key)
		}
		return escape(path)
	}
	midiAvailable := value("machine") == "turbor" || value("sfg") != "off"
	midiLevel := func(spec string) string {
		if gain := value("midi-gain-db"); gain != "" {
			spec += ",gain-db=" + escape(gain)
		}
		if value("midi-muted") == "on" {
			spec += ",mute=on"
		}
		return spec
	}
	if midiAvailable && value("midi-engine") == "munt" {
		spec := "msx-midi,engine=munt"
		for _, key := range []string{"control-rom", "pcm-rom"} {
			if rom := romPath("munt-" + key); rom != "" {
				spec += "," + key + "=" + rom
			}
		}
		return midiLevel(spec)
	} else if fonts := p.SoundFonts; len(fonts) != 0 && midiAvailable {
		spec := "msx-midi"
		for _, font := range fonts {
			spec += ",soundfont=" + escape(p.resolvePath(font.Path))
			if font.BankOffset != 0 {
				spec += ",bank-offset=" + strconv.Itoa(font.BankOffset)
			}
		}
		spec = midiLevel(spec)
		for _, effect := range []string{"reverb", "chorus"} {
			if value("midi-"+effect) == "off" {
				spec += "," + effect + "=off"
			}
		}
		for _, key := range []string{"polyphony", "interpolation", "bank-select"} {
			if setting := value("midi-" + key); setting != "" {
				spec += "," + key + "=" + escape(setting)
			}
		}
		for _, keys := range [][]string{midiReverbKeys[:], midiChorusKeys[:]} {
			for _, key := range keys {
				if parameter := value(key); parameter != "" {
					spec += "," + key + "=" + escape(parameter)
				}
			}
		}
		return spec
	}
	return ""
}

func (p qtProfile) arguments(locale string) []string {
	value := p.value
	var args []string
	add := func(flag, v string) {
		if v != "" {
			args = append(args, "-"+flag, v)
		}
	}
	escape := func(v string) string { return strings.ReplaceAll(v, ",", ",,") }
	path := func(key string) string { return escape(p.resolvePath(value(key))) }
	romPath := func(key string) string {
		if explicit := path(key); explicit != "" {
			return explicit
		}
		_, found := p.romSource(key)
		return escape(found)
	}
	add("machine", value("machine"))
	add("psg", value("psg"))
	add("firmware", value("firmware"))
	if roms := p.romRoot; roms != "" {
		add("roms", "path="+escape(roms))
	}
	if !p.flatRAM() {
		add("m", value("ram"))
	}
	add("locale", p.guestLocale(locale))
	if keyboard := p.value("keyboard"); keyboard != "" && keyboard != "auto" {
		add("keyboard", keyboard)
	}
	add("nvram-store", p.nvramPath())
	switch value("rtc-zone-mode") {
	case "system":
		add("rtc-zone", rtczone.System)
	case "iana":
		add("rtc-zone", value("rtc-zone-name"))
	case "offset":
		add("rtc-zone", value("rtc-zone-offset"))
	}
	if value("mute") == "on" {
		args = append(args, "-mute")
	}
	add("audio-buffer-ms", value("audio-buffer-ms"))
	add("audio-prefill-ms", value("audio-prefill-ms"))
	add("scheduler-window-ms", p.Values["scheduler-window-ms"])
	if value("adapter") != "off" {
		add("serial-rx-grace-ms", p.Values["serial-rx-grace-ms"])
		add("serial-rx-queue", p.Values["serial-rx-queue"])
	}
	if value("audio-stats") == "on" {
		args = append(args, "-audio-stats")
	}
	if value("removable-cartridge") == "on" {
		medium := "model=empty"
		if cartridge := romPath("cartridge"); cartridge != "" {
			medium = "path=" + cartridge
		}
		add("cartridge", medium+",mapper="+value("mapper"))
	}
	if value("expand-slot1") == "on" {
		args = append(args, "-expand-slot1")
	}
	if value("cassette-deck") == "on" {
		medium := "empty"
		if tape := path("tape"); tape != "" {
			medium = "path=" + tape
		}
		add("tape", medium)
	}
	switch value("disks") {
	case "vsx":
		if value("disk-basic") == "on" {
			add("vsx", "enabled=no")
			compat := value("compat")
			if compat == "cpm22" {
				compat = "dos1"
			}
			add("storage", "files,compat="+compat)
		} else {
			add("vsx", "enabled=yes,compat="+value("compat"))
		}
		for i, drive := range "abcdefgh" {
			key := "drive-" + string(drive)
			kind := value(key + "-type")
			drivePath := path(key)
			if kind == qtCurrentDirectory {
				drivePath = "."
			}
			if p.driveConfigured(key) {
				spec := fmt.Sprintf("slot=%d", i)
				if drivePath != "" {
					spec += ",path=" + drivePath
				}
				spec += ",type="
				if kind == "image" {
					spec += "image"
					if n := value(key + "-partition"); n != "" {
						spec += ",partition=" + n
					}
					if value(key+"-write") == "off" {
						spec += ",readonly=on"
					}
					if controller := value(key + "-controller"); controller != "" {
						spec += ",hw=" + controller
						if port := value(key + "-port"); port != "" {
							spec += ",port=" + port
						}
						if bus := value(key + "-bus"); controller == "virt" && bus != "" {
							spec += ",if=" + bus
						}
					}
				} else if kind == qtEmptyDrive {
					spec += qtEmptyDrive
				} else {
					spec += "folder"
				}
				add("drive", spec)
			}
		}
	case "images":
		add("storage", "images")
		add("disk", value("disk"))
		for _, bus := range []string{"floppy", "ide"} {
			for i := range 2 {
				key := fmt.Sprintf("%s-%d", bus, i+1)
				if !p.rawDrive(key) {
					continue
				}
				drivePath := path(key)
				// An empty bay still needs to be declared for native floppy ROMs.
				spec := fmt.Sprintf("port=%d,if=%s", i, bus)
				if drivePath != "" {
					spec += ",path=" + drivePath
				} else if bus != "floppy" {
					continue
				}
				if value("disk") == "nextor" {
					spec += ",hw=" + value("controller")
				}
				if value(key+"-write") == "off" {
					spec += ",readonly=on"
				}
				add("drive", spec)
			}
		}
	case "none":
		add("storage", "none")
	}
	for _, board := range qtSCCBoards {
		if value("scc-"+board.Value) == "on" {
			add("device", "scc,model="+board.Value)
		}
	}
	waveROM := path("moonsound-rom")
	for _, name := range []string{"gfx9000", "darky", "mmm", "moonsound", "mp3msx"} {
		if value(name) == "on" {
			if name == "gfx9000" {
				name = "v9990"
				if value("v9990-square-pixels") == "on" {
					name += ",square-pixels=on"
				}
			}
			if name == "moonsound" {
				name += ",ram=" + value("moonsound-ram")
				if waveROM != "" {
					name += ",rom=" + waveROM
				}
			}
			if name == "darky" && value("darky-model") == "jr" {
				name += ",model=jr"
			}
			add("device", name)
		}
	}
	if value("opna") == "on" {
		spec := "opna"
		if rom := romPath("opna-rom"); rom != "" {
			spec += ",rom=" + rom
		}
		add("device", spec)
	}
	if value("msx-audio") == "on" {
		spec := "msx-audio"
		romKey := "msx-audio-rom"
		if value("msx-audio-model") == "fs-ca1" {
			spec += ",model=fs-ca1"
			romKey = "fs-ca1-rom"
			if value("fs-ca1-firmware") == "on" {
				spec += ",boot=synth"
			}
		}
		if rom := romPath(romKey); rom != "" {
			spec += ",rom=" + rom
		}
		if value("msx-audio-stereo") == "on" {
			spec += ",stereo=on"
		}
		if value("msx-audio-ram") == "256k" {
			spec += ",ram=256k"
		}
		add("device", spec)
	}
	sfg := value("sfg")
	if sfg != "off" {
		spec := sfg
		if rom := romPath(sfg + "-rom"); rom != "" {
			spec += ",rom=" + rom
		}
		add("device", spec)
	}
	add("device", p.midiDeviceSpec())
	if value("adapter") != "off" {
		add("device", p.serialSpec(escape, path))
	}
	if v := value("ethernet"); v != "off" {
		spec := v + ",netdev=lan"
		if v == "denyonet" && value("ethernet-firmware") != "" {
			spec += ",firmware=" + value("ethernet-firmware")
		}
		if v == "virtual" {
			spec += ",mode=" + value("ethernet-mode")
		}
		if rom := path("gr8net-rom"); v == "gr8net" && rom != "" {
			spec += ",rom=" + rom
		}
		if mac := value("ethernet-mac"); mac != "" {
			spec += ",mac=" + escape(mac)
		}
		add("device", spec)
		add("netdev", p.netdevArgument())
	}
	return args
}

func (p qtProfile) fields() []qtField {
	v := p.value
	var fields []qtField
	field := func(group, key, label, picker string, choices ...string) {
		f := qtField{Key: key, Label: label, Group: group, Value: v(key), Picker: picker}
		if f.Value == "" && len(choices) > 0 {
			f.Value = choices[0]
		}
		for i := 0; i < len(choices); i += 2 {
			f.Choices = append(f.Choices, qtChoice{choices[i], choices[i+1]})
		}
		fields = append(fields, f)
	}
	toggle := func(group, key, label string) { field(group, key, label, "", "off", "Off", "on", "On") }
	diskPath := func(key, label, picker string) {
		field("storage", key, label, picker)
		f := &fields[len(fields)-1]
		f.ResolvedPath = p.resolvePath(f.Value)
	}
	romField := func(group, key, label string) {
		field(group, key, label, "file")
		f := &fields[len(fields)-1]
		browseFrom, found := p.romSource(key)
		f.BrowseFrom = browseFrom
		f.Collection = qtCollectionField(key) && found == ""
		if f.Value == "" && found != "" {
			f.Value, f.Automatic = found, true
		}
	}
	midiNumber := func(key, label string, defaultValue float64) {
		field("synthesizer", key, label, "")
		if f := &fields[len(fields)-1]; f.Value == "" {
			f.Value = strconv.FormatFloat(defaultValue, 'g', -1, 64)
		}
	}
	field("system", "machine", "Machine type", "", qtMachineModels...)
	field("system", "firmware", "Firmware", "", "builtin", "C-BIOS", "native", "Original ROM")
	ram := []string{"128", "128", "256", "256", "512", "512", "1024", "1024", "2048", "2048", "4096", "4096"}
	if !p.usesCBIOSNextor() {
		ram = append([]string{"64", "64"}, ram...)
	}
	field("system", "ram", "RAM size (KiB)", "", ram...)
	if p.flatRAMAvailable() {
		toggle("system", "no-mapper", "No memory mapper")
	}
	field("system", "nvram", "Battery storage folder", "folder")
	fields = append(fields, p.regionFields(true)...)

	toggle("graphics", "gfx9000", "Graphics9000 (V9990)")
	toggle("graphics", "v9990-square-pixels", "Display square pixels")
	field("storage", "disks", "Drive mode", "", "vsx", "Built-in disk subsystem", "images", "Disk images", "none", "No drives")
	toggle("media", "expand-slot1", "Expanded slot")
	toggle("media", "removable-cartridge", "Removable cartridge")
	if v("removable-cartridge") == "on" {
		romField("media", "cartridge", "Cartridge image")
		field("media", "mapper", "Cartridge mapper", "", "auto", "Automatic", "plain", "Plain", "ascii8", "ASCII8", "ascii16", "ASCII16", "konami", "Konami", "konami-scc", "Konami SCC", "konami-scc-mirrored", "Konami SCC (mirrored)", "fmpac", "FM-PAC", "ascii16-sram2", "ASCII16 SRAM2", "ascii8-sram8", "ASCII8 SRAM8", "ascii8-sram8-bit7", "ASCII8 SRAM8 bit 7", "ascii8-sram8-bit7-upper", "ASCII8 SRAM8 bit 7 upper")
	}
	toggle("media", "cassette-deck", "Cassette deck")
	if v("cassette-deck") == "on" {
		field("media", "tape", "Cassette image (read-only CAS)", "file")
	}
	if v("disks") == "vsx" {
		toggle("storage", "disk-basic", "Use original disk firmware")
		modes := []string{"dos1", "DOS1", "dos2", "DOS2"}
		if v("disk-basic") != "on" {
			modes = append(modes, "cpm22", "CP/M 2.2")
		}
		field("storage", "compat", "Default compatibility", "", modes...)
		for _, drive := range "abcdefgh" {
			key := "drive-" + string(drive)
			picker := "folder"
			field("storage", key+"-type", "Drive type", "", "folder", "Folder", "image", "Image", qtCurrentDirectory, "Current directory", qtEmptyDrive, "Empty")
			fields[len(fields)-1].Value = v(key + "-type")
			if v(key+"-type") == "image" {
				picker = "file"
			}
			diskPath(key, "Path", picker)
			if picker == "file" {
				field("storage", key+"-partition", "Partition (0 = whole image)", "")
				toggle("storage", key+"-write", "Writable image")
				field("storage", key+"-controller", "Guest controller", "", "", "None", "virt", "Virtual", "sunrise", "Sunrise")
				if controller := v(key + "-controller"); controller != "" {
					if controller == "virt" {
						field("storage", key+"-bus", "Image interface", "", "ide", "IDE", "floppy", "Floppy")
					}
					field("storage", key+"-port", "Controller port", "", "", "Automatic", "0", "0", "1", "1")
				}
			}
		}
	}
	if p.usesCBIOSNextor() {
		field("storage", "disk", "Disk firmware", "", "nextor", "Nextor")
	} else if v("firmware") == "native" && v("disks") == "images" {
		field("storage", "disk", "Disk firmware", "", "dos1", "DOS1", "nextor", "Nextor", "sunrise", "Sunrise BIOS 2.50")
	}
	if v("disks") == "images" {
		if v("disk") == "sunrise" {
			toggle("storage", "sunrise-floppy", "Enable Disk ROM for floppy drives")
		}
		if v("disk") == "nextor" {
			field("storage", "controller", "IDE controller", "", "virt", "Virtual", "sunrise", "Sunrise")
		}
		for _, bus := range []string{"floppy", "ide"} {
			for i := 1; i <= 2; i++ {
				key := fmt.Sprintf("%s-%d", bus, i)
				if !p.rawDrive(key) {
					continue
				}
				diskPath(key, "Image file", "file")
				toggle("storage", key+"-write", "Writable image")
			}
		}
	}
	field("sound", "psg", "PSG", "", "ym2149", "YM2149", "ay-3-8910", "AY-3-8910")
	toggle("sound", "darky", "Darky")
	if v("darky") == "on" {
		field("sound-darky", "darky-model", "Darky model", "", "original", "Darky (AY8930)", "jr", "Darky Jr. (AY-3-8910)")
	}
	toggle("sound", "msx-audio", "MSX-AUDIO")
	if v("msx-audio") == "on" {
		field("sound-msx-audio", "msx-audio-model", "MSX-AUDIO model", "", "nms1205", "Philips NMS 1205", "fs-ca1", "Panasonic FS-CA1")
		if v("msx-audio-model") == "fs-ca1" {
			romField("sound-msx-audio", "fs-ca1-rom", "Panasonic FS-CA1 ROM")
			toggle("sound-msx-audio", "fs-ca1-firmware", "Start built-in music program")
		} else {
			romField("sound-msx-audio", "msx-audio-rom", "Philips Music-BOX ROM")
		}
		field("sound-msx-audio", "msx-audio-ram", "Sample RAM", "", "32k", "32 KiB", "256k", "256 KiB")
		toggle("sound-msx-audio", "msx-audio-stereo", "Separate MSX-AUDIO and MSX-MUSIC")
	}
	toggle("sound", "moonsound", "MoonSound")
	if v("moonsound") == "on" {
		field("sound-moonsound", "moonsound-ram", "Sample RAM", "", "128k", "128 KiB", "512k", "512 KiB", "2m", "2 MiB")
		romField("sound-moonsound", "moonsound-rom", "MoonSound wave ROM")
	}
	if audio.OPNAAvailable {
		toggle("sound", "opna", "Makoto (YM2608 OPNA)")
		if v("opna") == "on" {
			romField("sound-opna", "opna-rom", "OPNA rhythm ROM")
		}
	}
	sfg := v("sfg")
	field("sound", "sfg", "Yamaha FM Sound Synthesizer Unit", "", "off", "None", "sfg-01", "SFG-01", "sfg-05", "SFG-05")
	if sfg != "off" {
		romField("sound-sfg", sfg+"-rom", "Yamaha SFG ROM")
	}
	for _, board := range qtSCCBoards {
		toggle("sound", "scc-"+board.Value, board.Label)
	}
	toggle("sound", "mmm", "Musical Memory Mapper (SN76489AN)")
	toggle("sound", "mp3msx", "MP3MSX")
	toggle("sound-output", "mute", "Enable sound")
	field("sound-advanced", "audio-buffer-ms", "Playback buffer (ms)", "")
	fields[len(fields)-1].Placeholder = "Automatic"
	field("sound-advanced", "audio-prefill-ms", "Playback prefill (ms)", "")
	fields[len(fields)-1].Placeholder = "Automatic"
	toggle("sound-advanced", "audio-stats", "Log audio statistics to stderr")
	if v("machine") == "turbor" || sfg != "off" {
		field("synthesizer", "midi-engine", "Engine", "", "fluidsynth", "FluidSynth", "munt", "Munt")
		munt := v("midi-engine") == "munt"
		if munt {
			field("synthesizer", "munt-rom-set", "Roland ROM set", "", "mt32", "MT-32", "cm32l", "CM-32L", "custom", "Choose files")
			romField("synthesizer", "munt-control-rom", "Roland Control ROM")
			romField("synthesizer", "munt-pcm-rom", "Roland PCM ROM")
		}
		if munt || len(p.SoundFonts) != 0 {
			field("synthesizer", "midi-gain-db", "MSX-MIDI gain (dB)", "")
			toggle("synthesizer", "midi-muted", "Mute MIDI")
		}
		if !munt && len(p.SoundFonts) != 0 {
			var banks []string
			for _, mode := range []midihost.BankSelectMode{
				midihost.BankSelectGS, midihost.BankSelectGM, midihost.BankSelectXG, midihost.BankSelectMMA,
			} {
				key := mode.Key()
				banks = append(banks, key, strings.ToUpper(key))
			}
			field("synthesizer", "midi-bank-select", "Bank Select", "", banks...)
			field("synthesizer", "midi-reverb", "Reverb", "", "on", "On", "off", "Off")
			field("synthesizer", "midi-chorus", "Chorus", "", "on", "On", "off", "Off")
			r := midihost.DefaultReverb()
			defaults := [...]float64{r.RoomSize, r.Damping, r.Width, r.Level}
			labels := [...]string{"Room size", "Damping", "Stereo width", "Reverb level"}
			for i, key := range midiReverbKeys {
				midiNumber(key, labels[i], defaults[i])
			}
			c := midihost.DefaultChorus()
			midiNumber("chorus-depth", "Depth (ms)", c.DepthMS)
			midiNumber("chorus-speed", "Speed (Hz)", c.SpeedHz)
			midiNumber("chorus-level", "Effect level", c.Level)
			midiNumber("chorus-voices", "Voices", float64(c.Voices))
			field("synthesizer", "chorus-waveform", "Waveform", "", "sine", "Sine", "triangle", "Triangle")
			midiNumber("midi-polyphony", "Voice limit", float64(midihost.DefaultQuality().Polyphony))
			choices := []string{"fourth-order", "Fourth-order"}
			for _, mode := range qtMIDIInterpolationModes() {
				if mode.Key != "fourth-order" {
					choices = append(choices, mode.Key, mode.Label)
				}
			}
			field("synthesizer", "midi-interpolation", "Interpolation", "", choices...)
		}
	}
	field("network-advanced", "scheduler-window-ms", "Maximum scheduler window (ms)", "")
	grace := serialGraceDefault(p.serialBackend())
	field("network-advanced", "serial-rx-grace-ms", "Serial receive overrun grace (ms)", "")
	fields[len(fields)-1].Placeholder = strconv.FormatInt(grace, 10)
	if v("serial-rx-grace-ms") != "" {
		grace, _ = strconv.ParseInt(v("serial-rx-grace-ms"), 10, 64)
	}
	field("network-advanced", "serial-rx-queue", "Serial receive queue (bytes)", "")
	fields[len(fields)-1].Placeholder = strconv.Itoa(serialQueueSize(grace, v("adapter")))
	p.serialFields(field)
	adapters := []string{"off", "Off", "virtual", "Virtual", "denyonet", "DenYoNet"}
	if gr8netAvailable {
		adapters = append(adapters, "gr8net", "GR8NET")
	}
	field("network", "ethernet", "Ethernet adapter", "", adapters...)
	if v("ethernet") != "off" {
		field("network", "ethernet-mac", "MAC address", "")
		if v("ethernet") == "denyonet" {
			field("network", "ethernet-firmware", "DenYoNet firmware", "", "tcp", "TCP", "eth", "Ethernet")
		} else if v("ethernet") == "virtual" {
			field("network", "ethernet-mode", "Virtual network API", "", "tcp", "TCP/IP UNAPI", "eth", "Ethernet UNAPI")
		} else if gr8netAvailable {
			field("network", "gr8net-rom", "GR8NET firmware", "file")
			fields[len(fields)-1].DownloadURL = gr8netFirmwareURL
		}
		field("network", "ethernet-connection", "Ethernet connection", "", "user", "NAT", "tap", "TAP", "vde", "VDE")
		for _, spec := range p.netdevFields() {
			key := p.netdevFieldKey(spec.name)
			if spec.toggle {
				toggle("network", key, spec.label)
			} else {
				field("network", key, spec.label, spec.picker, spec.choices...)
			}
			fields[len(fields)-1].Placeholder = spec.placeholder
		}
	}
	ports := p.inputPorts()
	for port, key := range qtPortKeys {
		field("input", key, fmt.Sprintf("Port %d", port+1), "", "auto", "Automatic", "off", "No device", "keypad", "Numeric keypad", "mouse", "MSX mouse")
		fields[len(fields)-1].Value = ports[port]
		fields[len(fields)-1].DeviceName = p.Values[key+"-name"]
	}
	return fields
}

func (p qtProfile) describe() map[string]any {
	return map[string]any{
		"ID": p.ID, "Name": p.Name, "Original": p.value("firmware") == "native", "Fields": p.fields(),
		"SoundFonts": p.SoundFonts, "MaxSoundFonts": midihost.MaxSoundFonts, "MaxBankOffset": midihost.MaxBankOffset,
		"EthernetForwards": p.EthernetForwards,
	}
}
func (p *qtProfile) set(key, value string) error {
	if key == "ethernet-user-forwards" && p.editablePortForwards() {
		return p.setEthernetForwards(value)
	}
	if key == "soundfonts" && p.value("machine") == "turbor" {
		var fonts []soundFontSpec
		if err := json.Unmarshal([]byte(value), &fonts); err != nil {
			return localize.New("Invalid SoundFont list.")
		}
		if err := validateSoundFonts(fonts); err != nil {
			return err
		}
		for i := range fonts {
			fonts[i].Path = p.storePath(fonts[i].Path)
		}
		p.SoundFonts = fonts
		return nil
	}
	for _, f := range p.fields() {
		if f.Key != key {
			continue
		}
		if len(f.Choices) > 0 {
			valid := false
			for _, choice := range f.Choices {
				valid = valid || value == choice.Value
			}
			if !valid {
				return localize.New("Invalid setting value.")
			}
		}
		if f.Picker != "" || qtNetdevPath(key) {
			value = p.storePath(value)
		}
		switch key {
		case "ethernet":
			if value != "off" && p.value("ethernet-mac") == "" {
				p.Values["ethernet-mac"] = qtDefaultMAC()
			}
		case "ethernet-mac":
			if value = strings.TrimSpace(value); value == "" {
				value = qtDefaultMAC()
			}
			mac, err := parseEthernetMAC(value)
			if err != nil {
				return err
			}
			value = mac.String()
		case "keyboard-shortcut":
			if _, err := parseInputShortcut(value); err != nil {
				return err
			}
		case "serial-rx-grace-ms", "serial-rx-queue":
			value = strings.TrimSpace(value)
			if value != "" {
				n, err := strconv.Atoi(value)
				low, high := 0, maxSerialGraceMS
				if key == "serial-rx-queue" {
					low, high = 1, maxSerialQueueSize
				}
				if err != nil || n < low || n > high {
					return localize.Errorf("%s must be between %d and %d", f.Label, low, high)
				}
			}
		case "scheduler-window-ms":
			value = strings.TrimSpace(value)
			if value != "" {
				if _, err := parseSchedulerWindow(value); err != nil {
					return err
				}
			}
		case "rtc-zone-name":
			value = strings.TrimSpace(value)
			if _, err := timezone.System().Load(value); value == "" || err != nil {
				return localize.Errorf("Unknown IANA time zone %q.", value)
			}
		case "rtc-zone-offset":
			value = strings.TrimSpace(value)
			if _, ok := rtczone.Fixed(value); !ok {
				return localize.New("Enter an offset such as UTC+05:30 or UTC-03.")
			}
		}
		if isQtDriveKey(key) && p.value(key+"-type") == qtCurrentDirectory {
			delete(p.Values, key+"-type")
		}
		p.setFieldValue(key, value)
		p.shareDriveWriteMode(key, value)
		return nil
	}
	return localize.New("Unknown machine setting.")
}

type qtMIDIInterpolationMode struct {
	Key, Label string
	Value      midihost.Interpolation
}

func qtMIDIInterpolationModes() []qtMIDIInterpolationMode {
	var modes []qtMIDIInterpolationMode
	for _, mode := range midiInterpolationModes {
		if mode.method.Supported() {
			label := mode.label
			if mode.method == midihost.InterpHighest && !midihost.ExtendedInterpolation {
				label = "Seventh-order sinc"
			}
			modes = append(modes, qtMIDIInterpolationMode{mode.key, label, mode.method})
		}
	}
	return modes
}

//export msxMIDIInterpolationModes
func msxMIDIInterpolationModes() *C.char {
	return jsonResponse(map[string]any{"Modes": qtMIDIInterpolationModes()}, nil)
}

func jsonResponse(value map[string]any, err error) *C.char {
	if err != nil {
		value = map[string]any{"Error": qtErrorText(err)}
	}
	if value == nil {
		value = map[string]any{}
	}
	data, _ := json.Marshal(value)
	return C.CString(string(data))
}
func desktopHandle(h C.uintptr_t) *qtDesktop { return cgo.Handle(h).Value().(*qtDesktop) }

var qtInterfaceLanguage atomic.Pointer[string]

func qtErrorText(err error) string {
	language := qtInterfaceLanguage.Load()
	if language == nil {
		return localize.ErrorText("en", err)
	}
	return localize.ErrorText(*language, err)
}

var qtLocalePattern = regexp.MustCompile("^(en|ru|uk|be|it|de|fr)$")

//export msxOpenDesktop
func msxOpenDesktop(settingsPath, machinesPath, romPath, locale *C.char, argc C.int, argv **C.char, failure **C.char) C.uintptr_t {
	d, err := openQtDesktop(C.GoString(settingsPath), C.GoString(machinesPath), C.GoString(romPath))
	if err != nil {
		*failure = C.CString(localize.ErrorText(C.GoString(locale), err))
		return 0
	}
	d.locale = C.GoString(locale)
	if !qtLocalePattern.MatchString(d.locale) {
		d.locale = "en"
	}
	for _, arg := range unsafe.Slice(argv, int(argc)) {
		d.cli = append(d.cli, C.GoString(arg))
	}
	return C.uintptr_t(cgo.NewHandle(d))
}

//export msxSetDesktopLocale
func msxSetDesktopLocale(h C.uintptr_t, language *C.char) {
	if locale := C.GoString(language); qtLocalePattern.MatchString(locale) {
		desktopHandle(h).locale = locale
		qtInterfaceLanguage.Store(&locale)
	}
}

//export msxCloseDesktop
func msxCloseDesktop(h C.uintptr_t) {
	d := desktopHandle(h)
	d.draftMIDI.stop()
	d.cancelROMDownload()
	d.waitForDiskWrite()
	cgo.Handle(h).Delete()
}

//export msxDesktop
func msxDesktop(h C.uintptr_t, action, a, b, c *C.char) *C.char {
	return jsonResponse(desktopHandle(h).action(C.GoString(action), C.GoString(a), C.GoString(b), C.GoString(c)))
}

//export msxStart
func msxStart(h C.uintptr_t, id *C.char, cli C.int, rate, sinkFrames *C.int, failure **C.char) C.uintptr_t {
	d := desktopHandle(h)
	var p qtProfile
	var opts options
	var ports qtPorts
	var saveMedia qtMediaPersistence
	var saveV9990SquarePixels func(bool) error
	var err error
	d.launchROM = nil
	if cli != 0 {
		opts, err = parseOptions(d.cli, io.Discard)
		ports = qtCLIPorts(opts.mouse)
	} else {
		p, err = d.profile(C.GoString(id))
		if err == nil {
			opts, ports, err = p.launchOptions(d.locale)
			if err == nil && p.SlotPlan == nil {
				err = localize.New("The machine has no saved slot configuration. Open machine settings and save it.")
			}
			opts.slotPlan = p.SlotPlan
			saveMedia = qtMediaPersistence{floppy: p.saveFloppy, hardDisk: p.saveHardDisk, removable: p.saveRemovable, logical: p.saveLogicalMedia}
			saveV9990SquarePixels = p.saveV9990SquarePixels
		}
	}
	if err == nil {
		if opts.locale == "" {
			opts.locale = d.locale
		}
		var g *qtGuest
		g, err = newQtGuest(opts, ports, uint32(*rate), saveMedia)
		if err == nil {
			g.saveV9990SquarePixels = saveV9990SquarePixels
			*rate = C.int(g.rate)
			if g.playback != nil {
				*sinkFrames = C.int(g.playback.sinkFrames)
			}
			return C.uintptr_t(cgo.NewHandle(g))
		}
	}
	// Only offer the shared collection for files resolved from it. Explicit
	// device paths must still be corrected in the machine editor.
	if cli == 0 {
		rom, _ := qtMissingROM(opts, err)
		if rom != nil && rom.Collection && (rom.Key == qtROMDirectoryKey || p.Values[rom.Key] == "") {
			d.launchROM = rom
		}
	}
	*failure = C.CString(qtErrorText(err))
	return 0
}

//export msxMedia
func msxMedia(h C.uintptr_t, action, kind *C.char, slot C.int, path *C.char, writable C.int, partition C.uint32_t, remember C.int) *C.char {
	g := bridgeGuest(h)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil || g.err != nil {
		return jsonResponse(nil, nil)
	}
	var pending, restarted, saved bool
	var err error
	var partitions *[]qtImagePartition
	command := C.GoString(action)
	switch command {
	case "floppy-tools":
		return jsonResponse(map[string]any{"Tools": g.session.qtFloppyTools()}, nil)
	case "list":
	case "result":
		if job := g.mediaJob; job != nil {
			if job.finished {
				restarted, err = job.restarted, job.err
				saved = job.remember && err == nil
				partitions = job.work.partitions
				g.mediaJob = nil
			} else {
				pending = true
			}
		}
	default:
		pending, err = g.startMediaJob(command, C.GoString(kind), int(slot), C.GoString(path), writable != 0, uint32(partition), remember != 0)
	}
	if pending {
		return jsonResponse(map[string]any{"Pending": true}, nil)
	}
	response := map[string]any{
		"Devices": g.session.qtMedia(), "ResetToBASIC": g.session.canResetToBASIC(),
		"Restarted": restarted, "Paused": g.paused, "CanPersist": g.saveMedia.removable != nil, "ProfileSaved": saved,
	}
	if partitions != nil && err == nil {
		response["Partitions"] = *partitions
	}
	if err != nil {
		response["Error"] = qtErrorText(err)
		if errors.Is(err, dosfs.ErrFileOpen) {
			response["DiskFilesOpen"] = true
		}
	}
	return jsonResponse(response, nil)
}
