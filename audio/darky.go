package audio

import "go.one-one.info/emulation/ay"

const (
	darkyMirror1 byte = 1 << iota
	darkyMirror2
	darkyFastClock
	darkyDefaultControl = darkyMirror1 | darkyMirror2 | darkyFastClock
)

// Darky Instruction Manual Rev 2.0, pp. 9, 12–13. The internal controller
// needs 2 us after an index write and 7 us after a data write. BUSY becomes
// visible 2 us after the data write.
const (
	darkyMicrosecondDen = ay.ClockDenominator * 1_000_000
	darkyIndexDelay     = (2*ay.ClockNumerator + darkyMicrosecondDen - 1) / darkyMicrosecondDen
	darkyDataDelay      = (7*ay.ClockNumerator + darkyMicrosecondDen - 1) / darkyMicrosecondDen
)

// Darky uses two AY8930s; Darky Jr. uses two AY-3-8910s. The second chip
// can select its own 3.6 MHz oscillator (effective PSG clock 1.8 MHz).
type darky struct {
	chips [2]*ay.AY
	darkySettings
	battery        DarkyBattery
	eeprom         darkyEEPROM
	factoryROM     *DarkyFactoryROM
	selectedPreset byte
	crcError       bool
	index          byte
	readback       byte
	pendingData    byte
	writeToggle    byte
	busyFrom       uint64
	readyAt        uint64
	pending        bool
}

// EnableDarky installs the optional expansion before audio is attached.
func (s *Sound) EnableDarky() {
	s.EnableDarkyWithPSG(ay.AY8930)
}

func (s *Sound) EnableDarkyWithPSG(model ay.Model) {
	s.EnableDarkyWithROM(model, nil)
}

// EnableDarkyWithROM installs the expansion with an optional factory bank.
func (s *Sound) EnableDarkyWithROM(model ay.Model, rom *DarkyFactoryROM) {
	if s.darky == nil {
		settings := defaultDarkySettings()
		s.darky = &darky{
			chips:         [2]*ay.AY{ay.NewAYWithModel(model), ay.NewAYWithSwitchableClock(model, true)},
			darkySettings: settings,
			battery:       defaultDarkyBattery(settings),
			eeprom:        newDarkyEEPROM(),
			factoryROM:    rom,
			readback:      0xff,
		}
	}
}

func (s *Sound) HasDarky() bool { return s.darky != nil }

func (s *Sound) advanceDarky(masterTick uint64) {
	d := s.darky
	if d.pending && masterTick >= d.readyAt {
		// Complete earlier EEPROM events before the mailbox command,
		// even when both are observed much later at an audio Sync.
		d.eeprom.advance(d.readyAt)
		d.pending = false
		s.completeDarkyCommand()
	}
	d.eeprom.advance(masterTick)
}

func (s *Sound) completeDarkyCommand() {
	d := s.darky
	switch d.index {
	case 0x28:
		d.readback = d.eeprom.status()
	case 0x2a:
		d.readback = d.eeprom.readBuffer()
	case 0x29, 0x2b, 0x2c, 0x2d, 0x2e:
		d.eeprom.write(d.index, d.pendingData, d.readyAt)
	case 0x44:
		d.selectedPreset = d.pendingData & (DarkyPresetCount - 1)
	case 0x45:
		if d.pendingData == 1 {
			d.battery[d.selectedPreset] = encodeDarkyPreset(d.darkySettings)
			d.crcError = false
		}
	case 0x46:
		if d.pendingData == 1 {
			s.loadDarkyPreset(d.readyAt)
		}
	case 0x60:
		d.readback = d.readInternal(d.pendingData)
	case 0x70:
		d.readback = d.readInternal(0x70)
	default:
		settings := d.darkySettings
		settings.write(d.index, d.pendingData)
		if settings != d.darkySettings {
			s.applyDarkySettings(settings, d.readyAt)
		}
	}
}

func (s *Sound) ReadDarky(port byte, masterTick uint64) byte {
	s.advanceDarky(masterTick)
	d := s.darky
	switch port {
	case 0x41:
		status := d.control | d.writeToggle
		if d.pending && masterTick >= d.busyFrom {
			status |= 0x40
		}
		return status
	case 0x42:
		return d.readback
	case 0x46, 0x4e:
		return d.chips[(port-0x46)/8].ReadData()
	}
	return 0xff
}

func (s *Sound) WriteDarky(port, value byte, masterTick uint64) {
	s.advanceDarky(masterTick)
	d := s.darky
	switch port {
	case 0x42:
		d.writeToggle ^= 0x80
		if masterTick < d.readyAt {
			return
		}
		if value&0x80 != 0 {
			d.index = value & 0x7f
			d.readyAt = masterTick + darkyIndexDelay
		} else {
			d.pendingData = value
			d.pending = true
			d.busyFrom = masterTick + darkyIndexDelay
			d.readyAt = masterTick + darkyDataDelay
		}
	case 0x44, 0x4c:
		d.chips[(port-0x44)/8].WriteIndex(value)
	case 0x45, 0x4d:
		tick := uint64(0)
		if s.renderer != nil {
			tick = s.renderer.ayTick(masterTick)
		}
		d.chips[(port-0x45)/8].WriteData(value, tick)
	}
}

func (d *darky) readInternal(index byte) byte {
	switch index {
	case 0x44:
		return d.selectedPreset
	case 0x45, 0x46:
		return 0
	case 0x70:
		// The two PT2322 and input volume controller have no outstanding
		// transfer after the emulated controller command completes.
		status := byte(7)
		if d.crcError {
			status |= 8
		}
		return status
	default:
		return d.darkySettings.read(index)
	}
}
