package msxtext

import "unicode/utf8"

// MSX Japanese character generator. DOS filenames use CP932 independently.
func japaneseGlyphs() (glyphs [256]rune) {
	for i := range glyphs {
		glyphs[i] = utf8.RuneError
	}
	for i := 0x20; i < 0x7f; i++ {
		glyphs[i] = rune(i)
	}
	for i := 0xa1; i <= 0xdf; i++ {
		glyphs[i] = rune(0xff61 + i - 0xa1)
	}
	copy(glyphs[1:], []rune("月火水木金土日年円時分秒百千万π┴┬┤├┼│─┌┐└┘╳大中小"))
	copy(glyphs[0x80:], []rune("♠♥♣♦○●をぁぃぅぇぉゃゅょっ"))
	copy(glyphs[0x91:], []rune("あいうえおかきくけこさしすせそ"))
	copy(glyphs[0xe0:], []rune("たちつてとなにぬねのはひふへほまみむめもやゆよらりるれろわん"))
	return glyphs
}
