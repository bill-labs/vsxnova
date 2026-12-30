package audio

import (
	"errors"
	"hash/crc32"
)

const (
	DarkyPresetCount = 8
	darkyPresetSize  = 31
)

// DarkyPresetRecord is VSXNova's stable storage representation of a parameter
// set. The data holds the effective registers including one master attenuation
// per PT2322. CRC32 protects individual records; it is not a raw AVR EEPROM
// layout or the undocumented physical firmware's CRC algorithm.
type DarkyPresetRecord struct {
	Data  [darkyPresetSize]byte
	CRC32 uint32
}

// DarkyBattery is the board's eight independent nonvolatile parameter sets.
// A snapshot is a value copy, with no mutable reference to the running board.
type DarkyBattery [DarkyPresetCount]DarkyPresetRecord

func encodeDarkyPreset(s darkySettings) DarkyPresetRecord {
	var record DarkyPresetRecord
	data := record.Data[:]
	for side, mixer := range s.mixers {
		start := side * 11
		copy(data[start:start+6], mixer.trim[:])
		data[start+6] = mixer.function
		copy(data[start+7:start+10], mixer.tone[:])
		data[start+10] = mixer.master
	}
	copy(data[22:25], s.pots[:])
	data[25] = s.program
	copy(data[26:28], s.inputTrim[:])
	data[28], data[29], data[30] = s.routing, s.control, s.external
	record.CRC32 = crc32.ChecksumIEEE(data)
	return record
}

func decodeDarkyPreset(record DarkyPresetRecord) (darkySettings, bool) {
	data := record.Data[:]
	if crc32.ChecksumIEEE(data) != record.CRC32 {
		return darkySettings{}, false
	}
	var settings darkySettings
	for side := range settings.mixers {
		mixer := &settings.mixers[side]
		start := side * 11
		copy(mixer.trim[:], data[start:start+6])
		mixer.function = data[start+6]
		copy(mixer.tone[:], data[start+7:start+10])
		mixer.master = data[start+10]
		for _, trim := range mixer.trim {
			if trim > 15 {
				return darkySettings{}, false
			}
		}
		for _, tone := range mixer.tone {
			if tone > 15 {
				return darkySettings{}, false
			}
		}
		if mixer.function&^0x0e != 0 || mixer.master > 79 {
			return darkySettings{}, false
		}
	}
	copy(settings.pots[:], data[22:25])
	settings.program = data[25]
	copy(settings.inputTrim[:], data[26:28])
	settings.routing, settings.control, settings.external = data[28], data[29], data[30]
	for _, pot := range settings.pots {
		if pot > 31 {
			return darkySettings{}, false
		}
	}
	for _, trim := range settings.inputTrim {
		if trim > 31 {
			return darkySettings{}, false
		}
	}
	if settings.program > 15 || settings.routing > 7 || settings.control > darkyDefaultControl || settings.external > 1 {
		return darkySettings{}, false
	}
	return settings, true
}

func defaultDarkyBattery(settings darkySettings) DarkyBattery {
	var battery DarkyBattery
	record := encodeDarkyPreset(settings)
	for i := range battery {
		battery[i] = record
	}
	return battery
}

// DarkyBattery exports the stored sets only. Unsaved working registers and
// oscillator state do not belong to nonvolatile storage.
func (s *Sound) DarkyBattery(masterTick uint64) (DarkyBattery, bool) {
	if s.darky == nil {
		return DarkyBattery{}, false
	}
	// A completed controller write must persist even if no subsequent
	// Darky port was accessed and the machine has no audio renderer.
	s.advanceDarky(masterTick)
	return s.darky.battery, true
}

// LoadDarkyBattery loads the stored settings before CPU startup or reset.
// Parameter set zero is the power-up set. A corrupt record remains intact and
// is reported through the guest's CRC error flag on attempted loading.
func (s *Sound) LoadDarkyBattery(battery DarkyBattery) error {
	if s.darky == nil {
		return errors.New("Darky is not installed")
	}
	if s.Rendering() {
		return errors.New("load Darky battery before attaching audio")
	}
	d := s.darky
	d.battery, d.selectedPreset = battery, 0
	s.applyDarkySettings(defaultDarkySettings(), 0)
	s.loadDarkyPreset(0)
	return nil
}

func (s *Sound) loadDarkyPreset(masterTick uint64) {
	d := s.darky
	settings, valid := decodeDarkyPreset(d.battery[d.selectedPreset])
	d.crcError = !valid
	if valid {
		s.applyDarkySettings(settings, masterTick)
	}
}
