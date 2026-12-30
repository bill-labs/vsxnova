package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"go.one-one.info/vsxnova/audio"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const (
	rtcMagic   = "RTC1"
	darkyMagic = "DKY1"
)

type nvramStore struct {
	lock                     *os.File
	rtcPath, cartridgePath   string
	rtc                      *msx.RTCBattery
	cartridge                []byte
	rtcSaved, cartridgeSaved bool
	darkyPath                string
	darky                    *audio.DarkyBattery
	darkySaved               bool
	darkyFXPath              string
	darkyFX                  *audio.DarkyFXEEPROM
	darkyFXSaved             bool
	envPath                  string
	environment              map[string]string
}

type cartridgeNVRAM struct {
	path string
	data []byte
}

func openNVRAM(opts options, roms msx.ROMSet) (_ *nvramStore, err error) {
	s := &nvramStore{}
	if opts.nvram == "" {
		return s, nil
	}
	directory, err := filepath.Abs(opts.nvram)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	s.lock, err = os.OpenFile(filepath.Join(directory, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
		}
	}()
	if err := lockImage(s.lock, true); err != nil {
		return nil, localize.Errorf("lock NVRAM store %s: %w", directory, err)
	}
	s.envPath = filepath.Join(directory, "env.cfg")
	if err := s.readEnvironment(); err != nil {
		return nil, err
	}
	s.rtcPath = filepath.Join(directory, "rtc.bin")
	var state msx.RTCBattery
	data, err := readNVRAM(s.rtcPath, len(rtcMagic)+binary.Size(state))
	if err != nil {
		return nil, err
	}
	if data != nil {
		if string(data[:len(rtcMagic)]) != rtcMagic {
			return nil, localize.Errorf("%s: unsupported RTC snapshot version", s.rtcPath)
		}
		if _, err := binary.Decode(data[len(rtcMagic):], binary.LittleEndian, &state); err != nil {
			return nil, err
		}
		s.rtc, s.rtcSaved = &state, true
	}
	if roms.Darky {
		name := "darky"
		if roms.DarkyJunior {
			name = "darky-jr"
		}
		s.darkyPath = filepath.Join(directory, name+".bin")
		s.darkyFXPath = filepath.Join(directory, name+"-fx.bin")
		var state audio.DarkyBattery
		data, err := readNVRAM(s.darkyPath, len(darkyMagic)+binary.Size(state))
		if err != nil {
			return nil, err
		}
		if data != nil {
			if string(data[:len(darkyMagic)]) != darkyMagic {
				return nil, localize.Errorf("%s: unsupported Darky snapshot version", s.darkyPath)
			}
			if _, err := binary.Decode(data[len(darkyMagic):], binary.LittleEndian, &state); err != nil {
				return nil, err
			}
			s.darky, s.darkySaved = &state, true
		}
		fx, err := readNVRAM(s.darkyFXPath, audio.DarkyFXEEPROMSize)
		if err != nil {
			return nil, err
		}
		if fx != nil {
			state := audio.DarkyFXEEPROM(fx)
			s.darkyFX, s.darkyFXSaved = &state, true
		}
	}
	cartridge, err := s.readCartridge(roms.Cartridge)
	if err != nil {
		return nil, err
	}
	s.useCartridge(cartridge)
	return s, nil
}

func (s *nvramStore) readCartridge(cartridge *msx.CartridgeImage) (cartridgeNVRAM, error) {
	size := cartridge.SRAMSize()
	if s.rtcPath == "" || size == 0 {
		return cartridgeNVRAM{}, nil
	}
	path := filepath.Join(filepath.Dir(s.rtcPath), fmt.Sprintf("cart-%x-%s.sram", cartridge.SRAMROMDigest(), cartridge.Mapper()))
	data, err := readNVRAM(path, size)
	return cartridgeNVRAM{path: path, data: data}, err
}

func (s *nvramStore) useCartridge(cartridge cartridgeNVRAM) {
	s.cartridgePath, s.cartridge, s.cartridgeSaved = cartridge.path, cartridge.data, cartridge.data != nil
}

func readNVRAM(path string, size int) ([]byte, error) {
	data, err := readImage(path, size)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) != size {
		return nil, localize.Errorf("%s: expected %d bytes of NVRAM", path, size)
	}
	return data, nil
}

func writeNVRAM(path string, data []byte) (err error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".nvram-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(name))
		}
	}()
	n, err := file.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func (s *nvramStore) load(m *msx.Machine) error {
	if s.rtc != nil {
		if err := m.RTC.LoadBattery(*s.rtc); err != nil {
			return err
		}
	}
	if s.cartridge != nil {
		if err := m.Memory.LoadCartridgeSRAM(s.cartridge); err != nil {
			return err
		}
	}
	if s.darky != nil {
		if err := m.Sound.LoadDarkyBattery(*s.darky); err != nil {
			return err
		}
	}
	if s.darkyFX != nil {
		return m.Sound.LoadDarkyFXEEPROM(*s.darkyFX)
	}
	return nil
}

func (s *nvramStore) save(m *msx.Machine) error {
	if m == nil {
		return nil
	}
	state, cartridge := m.RTC.Battery(), m.Memory.CartridgeSRAM()
	var err error
	if s.rtcPath != "" && (!s.rtcSaved || *s.rtc != state) {
		data, encodeErr := binary.Append([]byte(rtcMagic), binary.LittleEndian, state)
		if encodeErr != nil {
			s.rtcSaved = false
			err = encodeErr
		} else if writeErr := writeNVRAM(s.rtcPath, data); writeErr != nil {
			s.rtcSaved = false
			err = writeErr
		} else {
			s.rtcSaved = true
		}
	}
	if s.cartridgePath != "" && (!s.cartridgeSaved || !bytes.Equal(s.cartridge, cartridge)) {
		if writeErr := writeNVRAM(s.cartridgePath, cartridge); writeErr != nil {
			s.cartridgeSaved = false
			err = errors.Join(err, writeErr)
		} else {
			s.cartridgeSaved = true
		}
	}
	if darky, installed := m.Sound.DarkyBattery(m.MasterTicks()); installed {
		if s.darkyPath != "" && (!s.darkySaved || s.darky == nil || *s.darky != darky) {
			data, encodeErr := binary.Append([]byte(darkyMagic), binary.LittleEndian, darky)
			if encodeErr != nil {
				s.darkySaved = false
				err = errors.Join(err, encodeErr)
			} else if writeErr := writeNVRAM(s.darkyPath, data); writeErr != nil {
				s.darkySaved = false
				err = errors.Join(err, writeErr)
			} else {
				s.darkySaved = true
			}
		}
		s.darky = &darky
	}
	if fx, installed := m.Sound.DarkyFXEEPROM(m.MasterTicks()); installed {
		if s.darkyFXPath != "" && (!s.darkyFXSaved || s.darkyFX == nil || *s.darkyFX != fx) {
			if writeErr := writeNVRAM(s.darkyFXPath, fx[:]); writeErr != nil {
				s.darkyFXSaved = false
				err = errors.Join(err, writeErr)
			} else {
				s.darkyFXSaved = true
			}
		}
		s.darkyFX = &fx
	}
	// The next reset uses the same battery state even with storage disabled.
	s.rtc, s.cartridge = &state, cartridge
	return err
}

func (s *nvramStore) close() error {
	if s.lock == nil {
		return nil
	}
	return s.lock.Close()
}
