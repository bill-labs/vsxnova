package main

import (
	"slices"
	"strconv"
	"strings"

	"go.one-one.info/vsxnova/audio"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/classnet"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/midihost"
	"go.one-one.info/vsxnova/internal/serialhost"
)

func (opts *options) addDevice(value string) error {
	fields := propertyFields(value)
	name, fields := fields[0], fields[1:]
	switch name {
	case "v9990":
		properties, err := namedProperties(fields, "square-pixels")
		if err != nil {
			return err
		}
		squarePixels := properties["square-pixels"]
		if squarePixels != "" && squarePixels != "on" && squarePixels != "off" {
			return localize.New("v9990 square-pixels must be on or off")
		}
		if err := enableDevice(name, nil, &opts.v9990); err != nil {
			return err
		}
		opts.v9990SquarePixels = squarePixels == "on"
	case "darky":
		if opts.darky {
			return localize.New("darky is already configured")
		}
		properties, err := namedProperties(fields, "model")
		if err != nil {
			return err
		}
		if model, supplied := properties["model"]; supplied {
			switch model {
			case "original":
			case "jr":
				opts.darkyJunior = true
			default:
				return localize.New("darky model must be original or jr")
			}
		}
		opts.darky = true
	case "scc":
		properties, err := namedProperties(fields, "model")
		if err != nil {
			return err
		}
		model := msx.SoundCartridgeProfile(properties["model"])
		if !msx.SoundCartridgeSupported(model) {
			return localize.New("scc model must be snatcher, sd-snatcher or expanded")
		}
		if slices.Contains(opts.soundCartridges, model) {
			return localize.Errorf("scc model %q is already configured", model)
		}
		opts.soundCartridges = append(opts.soundCartridges, model)
	case "mmm":
		return enableDevice(name, fields, &opts.mmm)
	case "opna":
		if !audio.OPNAAvailable {
			return localize.New("YM2608 OPNA requires a build with CGO enabled")
		}
		if opts.opna {
			return localize.New("opna is already configured")
		}
		properties, err := namedProperties(fields, "rom")
		if err != nil {
			return err
		}
		rom, supplied := properties["rom"]
		if supplied && rom == "" {
			return localize.New("opna rom requires a path")
		}
		opts.opna, opts.opnaROM = true, rom
	case "moonsound":
		if opts.moonsound {
			return localize.New("moonsound is already configured")
		}
		properties, err := namedProperties(fields, "rom", "ram")
		if err != nil {
			return err
		}
		rom, supplied := properties["rom"]
		if supplied && rom == "" {
			return localize.New("moonsound rom requires a path")
		}
		if ram, supplied := properties["ram"]; supplied {
			switch ram {
			case "128k":
				opts.moonsoundRAMKiB = 128
			case "512k":
				opts.moonsoundRAMKiB = 512
			case "2m":
				opts.moonsoundRAMKiB = audio.DefaultMoonSoundRAMKiB
			default:
				return localize.New("moonsound ram must be 128k, 512k or 2m")
			}
		}
		opts.moonsound, opts.moonsoundROM = true, rom
	case "msx-audio":
		if opts.msxAudio {
			return localize.New("msx-audio is already configured")
		}
		properties, err := namedProperties(fields, "model", "rom", "stereo", "ram", "boot")
		if err != nil {
			return err
		}
		if model, supplied := properties["model"]; supplied {
			switch model {
			case "nms1205":
			case "fs-ca1":
				opts.fsCA1 = true
			default:
				return localize.New("msx-audio model must be nms1205 or fs-ca1")
			}
		}
		if boot, supplied := properties["boot"]; supplied {
			if !opts.fsCA1 {
				return localize.New("msx-audio boot requires model=fs-ca1")
			}
			switch boot {
			case "basic":
			case "synth":
				opts.fsCA1BootSynth = true
			default:
				return localize.New("msx-audio boot must be basic or synth")
			}
		}
		rom, supplied := properties["rom"]
		if supplied && rom == "" {
			return localize.New("msx-audio rom requires a path")
		}
		if stereo, supplied := properties["stereo"]; supplied {
			switch stereo {
			case "on":
				opts.msxAudioStereo = true
			case "off":
			default:
				return localize.New("msx-audio stereo must be on or off")
			}
		}
		if ram, supplied := properties["ram"]; supplied {
			switch ram {
			case "256k":
				opts.msxAudioExpandedRAM = true
			case "32k":
			default:
				return localize.New("msx-audio ram must be 32k or 256k")
			}
		}
		opts.msxAudio, opts.msxAudioROM = true, rom
	case "sfg-01", "sfg-05":
		if !audio.OPMAvailable {
			return localize.New("Yamaha SFG requires a build with CGO enabled")
		}
		if opts.sfg != "" {
			return localize.New("Yamaha SFG is already configured")
		}
		properties, err := namedProperties(fields, "rom")
		if err != nil {
			return err
		}
		rom, supplied := properties["rom"]
		if supplied && rom == "" {
			return localize.New("Yamaha SFG rom requires a path")
		}
		opts.sfg, opts.sfgROM = name, rom
	case "mp3msx":
		return enableDevice(name, fields, &opts.mp3msx)
	case "rs232":
		if opts.serial {
			return localize.New("rs232 is already configured")
		}
		opts.serial = true
		return opts.configureSerial(fields, false)
	case "mouse":
		properties, err := namedProperties(fields, "port")
		if err != nil {
			return err
		}
		if opts.mouse != 0 {
			return localize.New("mouse is already configured")
		}
		switch properties["port"] {
		case "", "1":
			opts.mouse = 1
		case "2":
			opts.mouse = 2
		default:
			return localize.New("mouse port must be 1 or 2")
		}
	case "msx-midi":
		return opts.addMIDI(fields)
	case "classnet":
		return opts.configureSerial(fields, true)
	case "denyonet", "gr8net", "virtual":
		return opts.addEthernetDevice(name, fields)
	default:
		return localize.Errorf("unsupported device %q", name)
	}
	return nil
}

func (opts *options) addMIDI(fields []string) error {
	if opts.hasMIDI() {
		return localize.New("msx-midi is already configured")
	}
	var engine string
	var settings []string
	for _, field := range fields {
		key, value, _ := strings.Cut(field, "=")
		if key != "engine" {
			settings = append(settings, field)
			continue
		}
		if engine != "" {
			return localize.New("duplicate property \"engine\"")
		}
		if value != "fluidsynth" && value != "munt" {
			return localize.Errorf("unknown MIDI engine %q", value)
		}
		engine = value
	}
	if engine == "munt" {
		properties, err := namedProperties(settings, "control-rom", "pcm-rom", "gain-db", "mute")
		if err != nil {
			return err
		}
		if properties["control-rom"] == "" || properties["pcm-rom"] == "" {
			return localize.New("MSX-MIDI Munt requires control-rom and pcm-rom")
		}
		opts.muntROMs.Control, opts.muntROMs.PCM = properties["control-rom"], properties["pcm-rom"]
		return opts.readMIDIMix(properties)
	}
	fonts, settings, err := midiSoundFontProperties(settings)
	if err != nil {
		return err
	}
	keys := append([]string{"gain-db", "mute", "reverb", "chorus", "polyphony", "interpolation", "bank-select"}, midiReverbKeys[:]...)
	keys = append(keys, midiChorusKeys[:]...)
	properties, err := namedProperties(settings, keys...)
	if err != nil {
		return err
	}
	if err := opts.readMIDIMix(properties); err != nil {
		return err
	}
	for _, effect := range []struct {
		key string
		bit midihost.Effects
	}{{"reverb", midihost.Reverb}, {"chorus", midihost.Chorus}} {
		switch properties[effect.key] {
		case "", "on":
		case "off":
			opts.midiEffectsOff |= effect.bit
		default:
			return localize.Errorf("msx-midi %s must be on or off", effect.key)
		}
	}
	reverb, err := parseMIDIReverb(properties)
	if err != nil {
		return err
	}
	opts.midiReverb = reverb
	chorus, err := parseMIDIChorus(properties)
	if err != nil {
		return err
	}
	opts.midiChorus = chorus
	quality, err := parseMIDIQuality(properties)
	if err != nil {
		return err
	}
	opts.midiQuality = quality
	opts.midiBankSelect = midihost.BankSelectGS
	if value, supplied := properties["bank-select"]; supplied {
		mode, valid := midihost.ParseBankSelectMode(value)
		if !valid {
			return localize.Errorf("msx-midi bank-select must be gs, gm, xg or mma, got %q", value)
		}
		opts.midiBankSelect = mode
	}
	opts.soundFonts = fonts
	return nil
}

func (opts *options) readMIDIMix(properties map[string]string) error {
	if value, ok := properties["gain-db"]; ok {
		gain, err := strconv.ParseFloat(value, 64)
		if err != nil || !validMIDIGain(gain) {
			return localize.New("msx-midi gain-db must be a number from -24 to 24")
		}
		opts.midiGainDB = gain
	}
	switch properties["mute"] {
	case "", "off":
	case "on":
		opts.midiMuted = true
	default:
		return localize.New("msx-midi mute must be on or off")
	}
	return nil
}

type soundFontSpec struct {
	Path       string `json:"path"`
	BankOffset int    `json:"bankOffset,omitempty"`
}

func validateSoundFonts(fonts []soundFontSpec) error {
	if len(fonts) > midihost.MaxSoundFonts {
		return localize.Errorf("msx-midi supports up to %d SoundFonts", midihost.MaxSoundFonts)
	}
	for _, font := range fonts {
		if font.Path == "" {
			return localize.New("each SoundFont needs a file path")
		}
		if font.BankOffset < -midihost.MaxBankOffset || font.BankOffset > midihost.MaxBankOffset {
			return localize.Errorf("SoundFont bank offset must be from %d to %d", -midihost.MaxBankOffset, midihost.MaxBankOffset)
		}
	}
	return nil
}

func midiSoundFontProperties(fields []string) ([]soundFontSpec, []string, error) {
	var fonts []soundFontSpec
	var properties []string
	offsetSet := false
	for _, field := range fields {
		key, value, _ := strings.Cut(field, "=")
		switch key {
		case "soundfont":
			fonts = append(fonts, soundFontSpec{Path: value})
			offsetSet = false
		case "bank-offset":
			if len(fonts) == 0 || offsetSet {
				return nil, nil, localize.New("bank-offset must follow a soundfont and may be set once per file")
			}
			offset, err := strconv.Atoi(value)
			if err != nil {
				return nil, nil, localize.Errorf("invalid SoundFont bank offset %q", value)
			}
			fonts[len(fonts)-1].BankOffset = offset
			offsetSet = true
		default:
			properties = append(properties, field)
		}
	}
	if len(fonts) == 0 {
		return nil, nil, localize.New("msx-midi requires at least one soundfont path")
	}
	return fonts, properties, validateSoundFonts(fonts)
}

func parseMIDIReverb(properties map[string]string) (*midihost.ReverbSettings, error) {
	r := midihost.DefaultReverb()
	supplied, err := parseMIDIParameters(properties, midiReverbKeys[:], &r.RoomSize, &r.Damping, &r.Width, &r.Level)
	if err != nil || !supplied {
		return nil, err
	}
	if !r.Valid() {
		return nil, localize.New("msx-midi reverb parameters must be from 0 to 1, or from 0 to 100 for reverb-width")
	}
	return &r, nil
}

func parseMIDIChorus(properties map[string]string) (*midihost.ChorusSettings, error) {
	c := midihost.DefaultChorus()
	supplied, err := parseMIDIParameters(properties, midiChorusKeys[:3], &c.DepthMS, &c.SpeedHz, &c.Level)
	if err != nil {
		return nil, err
	}
	if value, ok := properties["chorus-voices"]; ok {
		voices, err := strconv.Atoi(value)
		if err != nil {
			return nil, localize.New("msx-midi chorus-voices must be an integer")
		}
		c.Voices, supplied = voices, true
	}
	if value, ok := properties["chorus-waveform"]; ok {
		if value != "sine" && value != "triangle" {
			return nil, localize.New("msx-midi chorus-waveform must be sine or triangle")
		}
		c.Triangle, supplied = value == "triangle", true
	}
	if !supplied {
		return nil, nil
	}
	if !c.Valid() {
		return nil, localize.New("msx-midi chorus parameter out of range")
	}
	return &c, nil
}

func parseMIDIQuality(properties map[string]string) (*midihost.QualitySettings, error) {
	voices, hasVoices := properties["polyphony"]
	interpolation, hasInterpolation := properties["interpolation"]
	if !hasVoices && !hasInterpolation {
		return nil, nil
	}
	q := midihost.DefaultQuality()
	if hasVoices {
		count, err := strconv.Atoi(voices)
		if err != nil || count < 1 || count > midihost.MaxPolyphony {
			return nil, localize.Errorf("msx-midi polyphony must be an integer from 1 to %d", midihost.MaxPolyphony)
		}
		q.Polyphony = count
	}
	if hasInterpolation {
		for _, mode := range midiInterpolationModes {
			if interpolation == mode.key && mode.method.Supported() {
				q.Interpolation = mode.method
				return &q, nil
			}
		}
		return nil, localize.Errorf("msx-midi interpolation %q is unavailable", interpolation)
	}
	return &q, nil
}

func parseMIDIParameters(properties map[string]string, keys []string, values ...*float64) (bool, error) {
	var supplied bool
	for i, key := range keys {
		if value, ok := properties[key]; ok {
			number, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return false, localize.Errorf("msx-midi %s must be a number", key)
			}
			*values[i], supplied = number, true
		}
	}
	return supplied, nil
}

func enableDevice(name string, fields []string, enabled *bool) error {
	if *enabled {
		return localize.Errorf("%s is already configured", name)
	}
	if len(fields) != 0 {
		return localize.Errorf("%s takes no properties", name)
	}
	*enabled = true
	return nil
}

func (opts *options) configureSerial(fields []string, classroom bool) error {
	keys := []string{"backend", "address", "device", "baud", "format"}
	if classroom {
		keys = append(keys, "hw", "role", "station", "listen", "connect", "hub", "teacher-key-file")
	}
	properties, err := namedProperties(fields, keys...)
	if err != nil {
		return err
	}
	cfg := serialhost.Config{Backend: properties["backend"], Address: properties["address"], Device: properties["device"], Format: strings.ToUpper(properties["format"])}
	if properties["baud"] != "" {
		cfg.Baud, err = strconv.Atoi(properties["baud"])
		if err != nil || cfg.Baud < 1 {
			return localize.New("serial baud must be a positive number")
		}
	}
	if cfg.Backend == "serial" {
		if cfg.Baud == 0 {
			cfg.Baud = serialhost.DefaultBaud(properties["hw"])
		}
		if cfg.Format == "" {
			cfg.Format = "8N1"
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	opts.serialLink = cfg
	if !classroom {
		return nil
	}
	if cfg.Backend != "" && (properties["listen"] != "" || properties["connect"] != "" || properties["hub"] != "" || properties["teacher-key-file"] != "") {
		return localize.New("classnet raw backend and WebSocket hub are mutually exclusive")
	}
	if opts.classnet != "" {
		return localize.New("classnet is already configured")
	}
	if _, err := classnet.AdapterMode(properties["hw"]); err != nil {
		return err
	}
	opts.classnet = properties["hw"]
	switch properties["role"] {
	case "teacher":
		opts.teacher = true
	case "student":
	default:
		return localize.New("classnet role must be teacher or student")
	}
	opts.classListen, opts.classConnect, opts.classHub = properties["listen"], properties["connect"], properties["hub"]
	opts.classKeyFile = properties["teacher-key-file"]
	if !opts.teacher && (opts.classListen != "" || opts.classHub != "" || opts.classKeyFile != "") {
		return localize.New("classnet listen, hub and teacher-key-file require a teacher")
	}
	if opts.classListen != "" && opts.classConnect != "" {
		return localize.New("classnet listen and connect are mutually exclusive")
	}
	if opts.classKeyFile != "" && opts.classConnect == "" {
		return localize.New("classnet teacher-key-file requires connect")
	}
	if opts.classHub != "" && opts.classListen == "" {
		return localize.New("classnet hub needs a listen address")
	}
	if value := properties["station"]; value != "" {
		station, err := strconv.Atoi(value)
		if err != nil || opts.teacher && station != 0 || !opts.teacher && (station < 1 || station > 15) {
			if opts.teacher {
				return localize.New("The teacher station number must be 0.")
			}
			return localize.New("Enter a student station number between 1 and 15, or leave it blank.")
		}
		opts.station = byte(station)
	}
	return nil
}
