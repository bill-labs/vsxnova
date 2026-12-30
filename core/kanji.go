package msx

const (
	KanjiDevices        = 2
	KanjiGlyphBytes     = 32
	KanjiCharacters     = 4096
	KanjiDeviceROMBytes = KanjiCharacters * KanjiGlyphBytes
)

// Kanji is the pair of character-generator devices at D8/D9 and DA/DB.
// The first device reads JIS1 from the lower 128K of ROM, while the second
// reads JIS2 from the upper 128K. Each has its own address and byte counter.
type Kanji struct {
	rom       []byte
	character [KanjiDevices]uint16
	pointer   [KanjiDevices]byte
}

func NewKanji(rom []byte) *Kanji { return &Kanji{rom: rom} }

func (k *Kanji) WriteLow(device int, value byte) {
	device &= KanjiDevices - 1
	k.character[device] = k.character[device]&0x0fc0 | uint16(value&0x3f)
	k.pointer[device] = 0
}

func (k *Kanji) WriteHigh(device int, value byte) {
	device &= KanjiDevices - 1
	k.character[device] = k.character[device]&0x003f | uint16(value&0x3f)<<6
	k.pointer[device] = 0
}

func (k *Kanji) Data(device int) byte {
	device &= KanjiDevices - 1
	offset := device*KanjiDeviceROMBytes + int(k.character[device])*KanjiGlyphBytes + int(k.pointer[device])
	if offset < 0 || offset >= len(k.rom) {
		return 0xff
	}
	value := k.rom[offset]
	k.pointer[device] = (k.pointer[device] + 1) & (KanjiGlyphBytes - 1)
	return value
}
