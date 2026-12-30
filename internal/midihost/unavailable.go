//go:build !cgo

package midihost

const Available = false

var ExtendedInterpolation = false

func DefaultReverb() ReverbSettings { return fallbackReverb() }
func DefaultChorus() ChorusSettings { return fallbackChorus() }

type Engine struct{}

func New(uint32, uint32) (*Engine, error) { return nil, Status(0x39) }
func NewWithBankSelect(uint32, uint32, BankSelectMode) (*Engine, error) {
	return nil, Status(0x39)
}

func (*Engine) Close() error                                       { return nil }
func (*Engine) LoadBank([]byte) (uint32, error)                    { return 0, Status(0x39) }
func (*Engine) LoadSoundFont([]byte, int) (uint32, error)          { return 0, Status(0x39) }
func (*Engine) LoadSoundFontFile(string, int) (uint32, error)      { return 0, Status(0x39) }
func (*Engine) ResetPrograms() error                               { return Status(0x39) }
func (*Engine) ReplaceSoundFonts(*Engine) error                    { return Status(0x39) }
func (*Engine) UnloadBank(uint32) error                            { return Status(0x39) }
func (*Engine) SelectProgram(uint32, uint32, uint32, uint32) error { return Status(0x39) }
func (*Engine) Send([]Event) error                                 { return Status(0x39) }
func (*Engine) SysEx(uint64, []byte) error                         { return Status(0x39) }
func (*Engine) Reset(uint32) error                                 { return Status(0x39) }
func (*Engine) SetGain(uint32) error                               { return Status(0x39) }
func (*Engine) SetEffects(Effects) error                           { return Status(0x39) }
func (*Engine) SetReverb(ReverbSettings) error                     { return Status(0x39) }
func (*Engine) SetChorus(ChorusSettings) (ChorusSettings, error) {
	return ChorusSettings{}, Status(0x39)
}

func (*Engine) SetQuality(QualitySettings) error { return Status(0x39) }
func (*Engine) QueueBankSelect(uint64, BankSelectMode) error {
	return Status(0x39)
}
func (*Engine) BankSelectState() (BankSelectMode, bool)         { return BankSelectGS, false }
func (*Engine) Info() (Info, error)                             { return Info{}, Status(0x39) }
func (*Engine) SoundFontPresets() ([]SoundFontPreset, error)    { return nil, Status(0x39) }
func (*Engine) Render([]float32) error                          { return Status(0x39) }
func (*Engine) RenderWithEventStatus([]float32) (Status, error) { return 0, Status(0x39) }
func (*Engine) Diagnostics() (Diagnostics, error) {
	return Diagnostics{}, Status(0x39)
}
