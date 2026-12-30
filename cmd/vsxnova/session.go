package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"go.one-one.info/clock"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/framebuffer"
	"go.one-one.info/vsxnova/audio"
	"go.one-one.info/vsxnova/cassette"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/classnet"
	"go.one-one.info/vsxnova/internal/ethernet"
	"go.one-one.info/vsxnova/internal/guestenv"
	"go.one-one.info/vsxnova/internal/hostaudio"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/mpg123"
	"go.one-one.info/vsxnova/internal/rtczone"
	"go.one-one.info/vsxnova/internal/serialhost"
	"go.one-one.info/vsxnova/vsx"
)

type stereoOutput interface {
	SampleRate() uint32
	WriteStereo([]float32)
}

type machineFrontend func(context.Context, options, msx.ROMSet, *cassette.CAS, *imageDisks, *dosfs.Files, []byte, *vsxStorage, *nvramStore) error

// machineSession owns the emulated machine and the devices rebuilt on reset.
// Its frontend owns scheduling, keyboard events, and presentation of the output.
type machineSession struct {
	ctx        context.Context
	opts       options
	roms       msx.ROMSet
	tape       *cassette.CAS
	disks      *imageDisks
	files      *dosfs.Files
	cpmROM     []byte
	storage    *vsxStorage
	store      *nvramStore
	history    *commandHistory
	classroom  *classnet.Member
	serialPort *serialhost.Port

	machine            *msx.Machine
	extension          interface{ Close() error }
	virtualNetwork     *vsx.NetworkService
	network            *ethernet.Port
	decoder            audio.MP3Decoder
	midi               *midiAudio
	limiter            *hostaudio.Limiter
	video              *framebuffer.Display
	escape             escapeMode
	card               *testCardService
	nativeVideo        *framebuffer.Surface
	gfxVisible         bool
	gfxSelected        bool
	videoAutoDisabled  bool
	resetRequested     bool
	resetToBASIC       bool
	coldReset          bool
	nextCartridgeNVRAM *cartridgeNVRAM
}

func newMachineSession(ctx context.Context, opts options, roms msx.ROMSet, tape *cassette.CAS, disks *imageDisks, files *dosfs.Files, cpmROM []byte, storage *vsxStorage, store *nvramStore) *machineSession {
	if opts.ethernet.kind == "virtual" && opts.ethernet.mac == nil {
		opts.ethernet.mac = new(defaultEthernetMAC())
	}
	session := &machineSession{ctx: ctx, opts: opts, roms: roms, tape: tape, disks: disks, files: files, cpmROM: cpmROM, storage: storage, store: store, video: framebuffer.NewDisplay(nil)}
	session.escape.video = session.video
	session.card = &testCardService{escape: &session.escape, wall: clock.System()}
	if files != nil {
		session.history = openCommandHistory("dos")
	} else if useServiceConsole(opts, roms) {
		session.history = openCommandHistory("service")
	}
	return session
}

func useServiceConsole(opts options, roms msx.ROMSet) bool {
	return len(roms.Console) != 0 || roms.CBIOS != nil &&
		(len(roms.Nextor) != 0 || opts.storage == "none" || opts.vsx && !opts.hasFileDrives())
}

func (s *machineSession) closePlayback() (err error) {
	if s.limiter != nil {
		if s.machine != nil && s.machine.Sound.Rendering() {
			s.machine.Sound.Detach()
		}
		s.limiter.Close()
		s.limiter = nil
	}
	if s.midi != nil {
		err = s.midi.synth.Close()
		s.midi = nil
	}
	return err
}

func (s *machineSession) disablePlayback() (err error) {
	s.machine.Sound.DisableOutput()
	if s.midi != nil {
		if s.machine.MIDI != nil {
			err = s.machine.SetMIDIPort(nil)
		} else {
			err = s.machine.SetSFGMIDIPort(nil)
		}
	}
	return errors.Join(err, s.closePlayback())
}

func (s *machineSession) closeDevices() (err error) {
	if s.machine != nil {
		s.machine.CloseHostIO()
	}
	err = s.closePlayback()
	s.escape.onScreenChange = nil
	if s.extension != nil {
		err = errors.Join(err, s.extension.Close())
		s.extension = nil
	}
	s.escape.close()
	if s.decoder != nil {
		err = errors.Join(err, s.decoder.Close())
		s.decoder = nil
	}
	if s.virtualNetwork != nil {
		err = errors.Join(err, s.virtualNetwork.Close())
		s.virtualNetwork = nil
	}
	if s.network != nil {
		err = errors.Join(err, s.network.Close())
		s.network = nil
	}
	return err
}

func (s *machineSession) close() error {
	err := errors.Join(s.store.save(s.machine), s.closeDevices())
	if s.classroom != nil {
		err = errors.Join(err, s.classroom.Close())
	}
	if s.serialPort != nil {
		err = errors.Join(err, s.serialPort.Close())
	}
	return err
}

func (s *machineSession) reset(attachInput func(*msx.Machine), sound stereoOutput, flushAudio func()) (err error) {
	s.resetRequested = false
	skipDOS1Boot := s.resetToBASIC
	s.resetToBASIC = false
	cold := s.coldReset
	s.coldReset = false
	opts, roms, ctx := s.opts, s.roms, s.ctx
	if opts.mute {
		sound = nil
	}
	if err := s.store.save(s.machine); err != nil {
		return err
	}
	var position *vsx.Position
	if service, ok := s.extension.(*vsx.Service); ok && !cold {
		saved := service.Position()
		position = &saved
	}
	if err := s.closeDevices(); err != nil {
		return err
	}
	if s.storage != nil {
		for drive, root := range s.storage.shellDrives {
			if root == nil || root.root == "/" {
				continue
			}
			if info, err := root.backing.Stat(ctx, root.root); err != nil || !info.IsDir() {
				if err := s.storage.shellFiles.Reset(ctx, drive); err != nil {
					return err
				}
				root.root = "/"
				root.revision++
				if position != nil && position.Drive == drive {
					position.Directory = "/"
					skipDOS1Boot = true
				}
			}
		}
	}
	if open := opts.netdevs[opts.ethernet.netdev]; open != nil {
		port, err := open()
		if err != nil {
			return err
		}
		s.network, roms.Ethernet, roms.EthernetSockets = port, port, port
	}
	var machine *msx.Machine
	if cold || s.machine == nil {
		machine = msx.NewMachine(roms)
		if s.machine == nil && opts.rtcZone != "" {
			if err := s.store.setEnvironment(guestenv.TimeZone, opts.rtcZone); err != nil {
				return err
			}
		}
	} else {
		machine = msx.NewMachineAfterReset(roms, clock.System(), s.machine)
	}
	if opts.ethernet.kind == "virtual" {
		s.virtualNetwork, err = vsx.AttachNetwork(ctx, machine, s.network, *opts.ethernet.mac, opts.ethernet.mode == "eth")
		if err != nil {
			return err
		}
	}
	defaultZone := opts.rtcZone
	if defaultZone == "" {
		defaultZone = rtczone.System
	}
	location, err := rtczone.Resolve(defaultZone)
	if err != nil {
		return err
	}
	machine.RTC.SetDefaultTimeZone(location)
	settings := map[string]string{guestenv.TimeZone: defaultZone}
	maps.Copy(settings, s.store.environment)
	if zone := s.store.environment[guestenv.TimeZone]; zone != "" && zone != defaultZone {
		location, err := rtczone.Resolve(zone)
		if err != nil {
			return err
		}
		machine.RTC.SetTimeZone(location)
	}
	store := s.store
	if s.nextCartridgeNVRAM != nil {
		// Keep the previous machine paired with its own battery until the
		// replacement machine is installed.
		next := *store
		next.useCartridge(*s.nextCartridgeNVRAM)
		store = &next
	}
	if err := store.load(machine); err != nil {
		return err
	}
	if s.files != nil {
		options := vsx.Options{Files: s.files, Codec: roms.Language.Codec, DOS2: opts.compat == "dos2", CPM22: opts.compat == "cpm22", CPMROM: s.cpmROM, ShowTestCard: s.card.show,
			Position: position, SkipDOS1Boot: skipDOS1Boot,
			GuestEnvironment: settings, DefaultTimeZone: defaultZone, SaveEnvironmentVariable: s.store.setEnvironment,
			RequestReset:    func() { s.resetRequested, s.resetToBASIC = true, true },
			ReportBootError: func(err error) { fmt.Fprintln(os.Stderr, "DOS1 boot:", err) }}
		if opts.storage == "files" && slices.ContainsFunc(opts.vsxImages[:], func(spec vsxImageSpec) bool {
			return spec.controller != ""
		}) {
			options.AttachFallbackDevices = func() (func() error, error) {
				machine.SetBlockBackend(s.disks)
				if opts.diskHardware == "sunrise" {
					if err := machine.AttachDiskROMSunrise(); err != nil {
						machine.SetBlockBackend(nil)
						return nil, err
					}
				}
				return func() error {
					machine.DetachDiskROMSunrise()
					machine.SetBlockBackend(nil)
					return nil
				}, nil
			}
		}
		s.extension, err = attachVSXWithStorage(ctx, machine, roms, options, s.storage, s.history, &s.escape)
		if err != nil {
			return err
		}
	} else if useServiceConsole(opts, roms) {
		codec := roms.Language.Codec
		s.extension, err = vsx.AttachServiceConsole(machine, roms, codec, func(c vsx.CommandConsole) msx.TrapDisposition {
			return servicePrompt(c, codec, s.history)
		}, s.escape.startConsole, s.card.show)
		if err != nil {
			return err
		}
	}
	if roms.NativeBlockDisk || roms.VSX != nil {
		if err := s.disks.attach(machine, opts.diskHardware == "sunrise"); err != nil {
			return err
		}
	}
	if opts.mp3msx {
		s.decoder, err = mpg123.New()
		if err != nil {
			return localize.Errorf("MP3MSX: %w", err)
		}
		machine.InstallMP3MSX(s.decoder)
	}
	if sound == nil {
		machine.Sound.DisableOutput()
	} else if opts.hasMIDI() {
		if err := opts.checkMIDI(); err != nil {
			return err
		}
		rate := sound.SampleRate()
		synth, err := s.openMIDI(rate)
		if err != nil {
			return err
		}
		s.midi = newMIDIAudio(synth, rate)
		connect := machine.SetMIDIPort
		if machine.MIDI == nil {
			connect = machine.SetSFGMIDIPort
		}
		if err := connect(s.midi); err != nil {
			return err
		}
	}

	attachInput(machine)
	if s.tape != nil {
		machine.SetCassetteInput(s.tape)
	}
	if sound != nil {
		rate := sound.SampleRate()
		flushAudio()
		limiter, err := hostaudio.NewLimiter(rate)
		if err != nil {
			return err
		}
		s.limiter = limiter
		playback := func(samples []float32) {
			limiter.Process(samples)
			sound.WriteStereo(samples)
		}
		write := floatStereoOutput(playback)
		if s.midi != nil {
			s.midi.attach(playback, machine.MasterTicks(), opts.midiMix())
			write = s.midi.writeMixStereo
		}
		if !machine.Sound.AttachMixAtRate(write, machine.MasterTicks(), rate) {
			return localize.Errorf("unsupported playback rate %d Hz", rate)
		}
	}
	surface, err := machine.VDP.AttachDisplay()
	if err != nil {
		return err
	}
	s.machine = machine
	if s.nextCartridgeNVRAM != nil {
		s.store.useCartridge(*s.nextCartridgeNVRAM)
		s.nextCartridgeNVRAM = nil
	}
	s.nativeVideo = surface
	s.escape.onScreenChange = func() {
		s.machine.ReleaseKeyboardInput()
		s.updateVideoRendering()
	}
	s.gfxSelected = s.automaticVideoSource()
	s.bindVideoSource()
	// Peers can send as soon as the WebSocket opens. Finish host setup before
	// allowing those bytes to queue against a machine whose clock is at zero.
	if s.classroom == nil {
		s.classroom, err = openClassroom(ctx, opts)
		if err != nil {
			return err
		}
		if s.classroom != nil {
			s.opts.station = byte(s.classroom.Link().Station)
		} else if machine.HasNetwork() && !opts.teacher && opts.station == 0 {
			s.opts.station = byte(classnet.RandomStudentStation())
		}
	}
	if s.serialPort == nil && opts.serialLink.Backend != "" {
		s.serialPort, err = serialhost.Open(s.ctx, opts.serialLink)
		if err != nil {
			return err
		}
	}
	if opts.serial && s.serialPort != nil {
		return machine.SetSerialPort(s.serialPort)
	}
	if machine.HasNetwork() {
		machine.SetNetworkStation(s.opts.station)
		if s.classroom != nil {
			return machine.SetNetworkPort(s.classroom)
		}
		if s.serialPort != nil {
			return machine.SetNetworkPort(s.serialPort)
		}
	}
	return nil
}

func (s *machineSession) canResetToBASIC() bool {
	return s.files != nil && len(s.roms.Disk) != 0 && len(s.roms.VSX) == 0
}

func (s *machineSession) pumpEscape() {
	if service, ok := s.extension.(*vsx.Service); ok {
		service.PumpEscape()
	}
}

func (s *machineSession) runField(reset func() error) (bool, error) {
	s.pumpEscape()
	if trap := s.machine.RunField(); trap.Active() {
		return false, localize.Errorf("unhandled Z80 trap %+v at PC %04X", trap, s.machine.CPU.PC)
	}
	if s.resetRequested {
		return true, reset()
	}
	return false, nil
}

func (s *machineSession) frame() (*framebuffer.Display, error) {
	if s.midi != nil && s.midi.err != nil {
		return nil, localize.Errorf("MSX-MIDI: %w", s.midi.err)
	}
	s.escape.draw(s.machine.RTC.TimeZone())
	s.selectVideoSource(s.automaticVideoSource())
	return s.video, nil
}

func (s *machineSession) automaticVideoSource() bool {
	gfx := s.machine.GFX9000
	visible := gfx != nil && gfx.ActiveDisplay()
	changed := visible != s.gfxVisible
	s.gfxVisible = visible
	// An explicit selection lasts until the next complete-field transition.
	if changed && !s.videoAutoDisabled {
		return visible
	}
	return s.gfxSelected
}

func (s *machineSession) selectVideoSource(v9990 bool) {
	if s.gfxSelected == v9990 {
		return
	}
	s.gfxSelected = v9990
	s.bindVideoSource()
}

func (s *machineSession) bindVideoSource() {
	if gfx := s.machine.GFX9000; s.gfxSelected && gfx != nil {
		var source framebuffer.Source = gfx
		if s.opts.v9990SquarePixels {
			source = squarePixelSource{Source: gfx}
		}
		s.video.SetNative(source)
	} else {
		s.gfxSelected = false
		s.video.SetNative(s.nativeVideo)
	}
	s.updateVideoRendering()
}

type squarePixelSource struct{ framebuffer.Source }

func (s squarePixelSource) Frame() framebuffer.FrameView {
	frame := s.Source.Frame()
	frame.DisplayAspect = frame.Bounds().Size()
	return frame
}

func (s *machineSession) setV9990SquarePixels(enabled bool) {
	if s.opts.v9990SquarePixels != enabled {
		s.opts.v9990SquarePixels = enabled
		if s.gfxSelected {
			s.bindVideoSource()
		}
	}
}

func (s *machineSession) updateVideoRendering() {
	guestVisible := s.escape.surfaces == 0
	if program := s.escape.visibleProgram(); program != nil {
		guestVisible = program.renderGuest
	}
	s.machine.VDP.SetDisplayEnabled(guestVisible && !s.gfxSelected)
	if gfx := s.machine.GFX9000; gfx != nil {
		gfx.SetDisplayEnabled(guestVisible && s.gfxSelected)
	}
}

func (s *machineSession) setVideoAutomatic(automatic bool) {
	if automatic == !s.videoAutoDisabled {
		return
	}
	s.videoAutoDisabled = !automatic
	if automatic {
		gfx := s.machine.GFX9000
		s.gfxVisible = gfx != nil && gfx.ActiveDisplay()
		s.selectVideoSource(s.gfxVisible)
	}
}

func openClassroom(ctx context.Context, opts options) (*classnet.Member, error) {
	if opts.classListen == "" && opts.classConnect == "" {
		return nil, nil
	}
	station := int(opts.station)
	if !opts.teacher && station == 0 {
		station = classnet.AutomaticStation
	}
	mode, err := classnet.AdapterMode(opts.classnet)
	if err != nil {
		return nil, err
	}
	key, err := classnet.ReadTeacherKey(opts.classKeyFile)
	if err != nil {
		return nil, err
	}
	member, err := classnet.NewRegistry().Register(ctx, station, mode)
	if err != nil {
		return nil, err
	}
	if opts.classListen != "" {
		name := opts.classHub
		if name == "" {
			name = "VSXNova"
		}
		if err = member.CreateHub(name); err == nil {
			err = member.Listen(ctx, opts.classListen)
		}
	} else {
		err = member.ConnectToHub(opts.classConnect, key, func(station int, state string) {
			fmt.Fprintf(os.Stderr, "vsxnova: classnet station %d: %s\n", station, state)
		})
	}
	if err != nil {
		return nil, errors.Join(err, member.Close())
	}
	return member, nil
}
