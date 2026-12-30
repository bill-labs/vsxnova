package firmware

import (
	"bytes"
	"embed"
	"fmt"

	msx "go.one-one.info/vsxnova/core"
	msxtext "go.one-one.info/vsxnova/text"
)

//go:embed fonts/*.bin
var languageFonts embed.FS

// DefaultKeyboard selects a hardware layout for the guest locale. English
// also recognizes the British variant of a supplied MAIN ROM.
func DefaultKeyboard(roms msx.ROMSet, locale msxtext.Locale) msx.KeyboardLayout {
	switch locale {
	case msxtext.Ukrainian, msxtext.Belarusian:
		return msx.KeyboardYamaha
	case msxtext.French:
		return msx.KeyboardFrench
	case msxtext.German:
		return msx.KeyboardGerman
	case msxtext.Japanese:
		return msx.KeyboardJIS
	case msxtext.Russian, msxtext.Italian:
		return msx.KeyboardInternational
	}
	if roms.CBIOS == nil && len(roms.BIOS) == msx.PageSize && roms.BIOS[0x2c]&15 == 3 {
		return msx.KeyboardBritish
	}
	return msx.KeyboardInternational
}

// Localize prepares the font overlay and keyboard profile for a supported
// builtin C-BIOS or native Yamaha and Panasonic ROMs.
func Localize(roms msx.ROMSet, locale msxtext.Locale) (msx.ROMSet, error) {
	codec, err := msxtext.New(locale)
	if err != nil {
		return msx.ROMSet{}, err
	}
	if len(roms.BIOS) != msx.PageSize || len(roms.BASIC) != msx.PageSize {
		return msx.ROMSet{}, fmt.Errorf("msx: language profile requires complete main ROM pages")
	}
	defaultKeyboard := DefaultKeyboard(roms, locale)
	if roms.KeyboardLayout == "" {
		roms.KeyboardLayout = defaultKeyboard
	}
	var l *msx.LanguageROM
	if roms.CBIOS != nil {
		l, err = cbiosLanguage(roms, codec)
	} else {
		l, err = nativeLanguage(roms, codec)
	}
	if err != nil {
		return roms, err
	}
	profile, _ := locale.Profile()
	l.NativeKeyboard = locale == msxtext.Japanese && roms.KeyboardLayout.Japanese() &&
		roms.CBIOS == nil && roms.BIOS[0x2c]&15 == 0
	roms.BIOS = bytes.Clone(roms.BIOS)
	roms.BIOS[0x2c] = roms.BIOS[0x2c]&0xf0 | roms.KeyboardLayout.BIOSCode()
	switch locale {
	case msxtext.Japanese:
		roms.BIOS[0x2b] &= 0x80
	case msxtext.Russian, msxtext.Ukrainian, msxtext.Belarusian:
		roms.BIOS[0x2b] = roms.BIOS[0x2b]&0xf0 | 2
	default:
		roms.BIOS[0x2b] = roms.BIOS[0x2b]&0xf0 | 1
	}
	if roms.CBIOS != nil {
		if err := localizeKeyboardBanner(roms.BIOS, locale, roms.KeyboardLayout); err != nil {
			return msx.ROMSet{}, err
		}
	}
	if !l.NativeKeyboard {
		if err := installLanguageFont(roms.BIOS, profile.Font); err != nil {
			return msx.ROMSet{}, err
		}
	}
	for _, binding := range msx.KeyboardCharacterBindings(roms.KeyboardLayout) {
		for _, national := range []bool{false, true} {
			for _, graphics := range []bool{false, true} {
				plane := 0
				if binding.MatrixShift {
					plane++
				}
				if graphics {
					plane += 4
					if national {
						plane += 2
					}
				} else if national {
					plane += 2
				}
				glyph, _ := codec.KeyGlyph(binding.Host, binding.HostShift, national, graphics)
				if !graphics && (locale == msxtext.Japanese || !national || roms.KeyboardLayout == defaultKeyboard) {
					if r, ok := roms.KeyboardLayout.LatinCharacter(binding.Index, binding.MatrixShift); ok {
						glyph, _ = codec.Glyph(r)
					}
				}
				if plane >= 6 {
					_, l.AltGrCaps[plane][binding.Index] = codec.NationalAltGr(binding.Host, binding.HostShift, false)
				}
				if r, ok := codec.KeyRune(binding.Host, binding.HostShift, national, graphics); ok {
					if _, dead := msxtext.DeadSpacing(r); dead {
						l.Dead[plane][binding.Index] = r
					}
				}
				if !graphics {
					if dead := roms.KeyboardLayout.DeadKey(binding.Index, binding.MatrixShift, false); dead != 0 {
						spacing, _ := msxtext.DeadSpacing(dead)
						glyph, _ = codec.Glyph(spacing)
						l.Dead[plane][binding.Index] = dead
					}
				}
				l.Tables[plane][binding.Index] = glyph
			}
		}
	}
	roms.Language = l
	return roms, nil
}

// The embedded C-BIOS banner contains fixed labels rather than reading BASRVN.
func localizeKeyboardBanner(bios []byte, locale msxtext.Locale, layout msx.KeyboardLayout) error {
	charset := "US"
	switch locale {
	case msxtext.Japanese:
		charset = "JP"
	case msxtext.Russian, msxtext.Ukrainian, msxtext.Belarusian:
		charset = "RU"
	case msxtext.French, msxtext.German, msxtext.Italian:
		charset = "EU"
	}
	keyboard := map[msx.KeyboardLayout]string{
		msx.KeyboardInternational: "US", msx.KeyboardBritish: "UK", msx.KeyboardYamaha: "RU",
		msx.KeyboardFrench: "FR", msx.KeyboardGerman: "DE", msx.KeyboardJIS: "JP", msx.Keyboard50on: "50",
	}[layout]
	for _, field := range []struct{ label, value string }{{"Character set: ", charset}, {"Keyboard type: ", keyboard}} {
		defaultField := []byte(field.label + "US")
		start := bytes.Index(bios, defaultField)
		if start < 0 || len(field.value) != 2 {
			return fmt.Errorf("msx: unsupported C-BIOS language banner")
		}
		copy(bios[start+len(field.label):], field.value)
	}
	return nil
}

func nativeLanguage(roms msx.ROMSet, codec *msxtext.Codec) (*msx.LanguageROM, error) {
	l := &msx.LanguageROM{
		Codec: codec, Init: 0x629a, InitPage: msx.ROMBASIC, SpecialPublish: 0x0f1b, Toggle: 0x0f1f,
	}
	// The native scanners call H.KEYC before dispatching printable keys
	// with the matrix index in C. Yamaha dispatches through a key class table.
	bios := roms.BIOS
	switch {
	case bytes.Equal(bios[0x0f1f:0x0f22], []byte{0x21, 0xac, 0xfc}) &&
		bytes.Equal(bios[0x1021:0x1028], []byte{0x79, 0x21, 0x96, 0x1b, 0xcd, 0xcc, 0xfd}):
		l.Translate = 0x0f83
	case bytes.Equal(bios[0x0f1f:0x0f22], []byte{0x21, 0xfc, 0xfa}):
		l.Translate = 0x0e49
		if codec.Locale() == msxtext.Japanese && roms.KeyboardLayout.Japanese() && bios[0x2c]&15 == 0 {
			l.Translate = 0
		}
	default:
		return nil, fmt.Errorf("msx: unsupported native keyboard ABI")
	}
	if l.Translate != 0 && !bytes.Equal(bios[l.Translate:l.Translate+3], []byte{0x3a, 0xeb, 0xfb}) ||
		!bytes.Equal(bios[l.SpecialPublish:l.SpecialPublish+4], []byte{0xa7, 0xc8, 0x18, 0x36}) {
		return nil, fmt.Errorf("msx: unsupported native keyboard dispatch ABI")
	}
	// The native keyboard routine can continue after updating PUTPNT.
	const click = 0x0f64
	clickRoutine := []byte{
		0x3a, 0xdb, 0xf3, 0xa7, 0xc8, 0x3a, 0xd9, 0xfb, 0xa7, 0xc0,
		0x3e, 0x0f, 0x32, 0xd9, 0xfb, 0xd3, 0xab,
		0x3e, 0x0a, 0x3d, 0x20, 0xfd, 0xa7, 0x3e, 0x0e, 0x28, 0x01, 0x3c, 0xd3, 0xab, 0xc9,
	}
	if bytes.Equal(bios[click:click+len(clickRoutine)], clickRoutine) {
		l.KeyClickReturn = click
	}
	offset := l.Init & (msx.PageSize - 1)
	if !bytes.Equal(roms.BASIC[offset:offset+3], []byte{0xcd, 0xcb, 0xfe}) {
		return nil, fmt.Errorf("msx: unsupported language initialization ABI")
	}
	return l, nil
}

// The BIOS header supplies CGTABL, the address of the 256 eight-byte glyphs.
func installLanguageFont(bios []byte, name string) error {
	font, err := languageFonts.ReadFile("fonts/" + name)
	if err != nil {
		return err
	}
	address := int(bios[4]) | int(bios[5])<<8
	if len(font) != 2048 || address+len(font) > len(bios) {
		return fmt.Errorf("msx: invalid MSX font or BIOS CGTABL")
	}
	copy(bios[address:], font)
	return nil
}
