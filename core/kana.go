package msx

import (
	"strings"

	msxtext "go.one-one.info/vsxnova/text"
	"golang.org/x/text/unicode/norm"
)

// Direct kana, in PPI order, from MSX Technical Data Book, section 5.2.
var jisKana = [2][]rune{
	[]rune("ﾜﾇﾌｱｳｴｵﾔﾕﾖﾎﾍｰﾞﾟﾚｹﾑﾈﾙﾒﾛﾁｺｿｼｲﾊｷｸﾆﾏﾉﾘﾓﾐﾗｾﾀｽﾄｶﾅﾋﾃｻﾝﾂ"),
	[]rune("ｦﾇﾌｧｩｪｫｬｭｮﾎﾍｰﾞ｢ﾚｹ｣､｡･ﾛﾁｺｿｼｨﾊｷｸﾆﾏﾉﾘﾓﾐﾗｾﾀｽﾄｶﾅﾋﾃｻﾝｯ"),
}

var fiftyKana = [2][]rune{
	[]rune("ﾉｱｲｳｴｵﾅﾆﾇﾈﾗﾘﾙﾚﾛﾓﾞﾟﾖﾜｦﾝｻﾄﾂｽｸｾｿﾏﾌﾐﾑﾒﾕﾔﾍﾎｶｹｼｺﾋﾃｷﾁﾊﾀ"),
	[]rune("ﾉｧｨｩｪｫﾅﾆﾇﾈﾗﾘﾙﾚ｢ﾓｰ｣ｮ､｡･ｻﾄｯｽｸｾｿﾏﾌﾐﾑﾒｭｬﾍﾎｶｹｼｺﾋﾃｷﾁﾊﾀ"),
}

// GRAPH contacts, in the same PPI order as the direct kana planes.
var japaneseGraph = []rune("万日月火水木金土百千─ 円 ○♣♥●小大♠♦ ┘└├┌┼┤時│  中分  π ┬秒┐ ┴ ╳年 ")

const kanaOrder = "をぁぃぅぇぉゃゅょっーあいうえおかきくけこさしすせそたちつてとなにぬねのはひふへほまみむめもやゆよらりるれろわん"

func directKana(index byte, shift, jis, katakana bool) rune {
	rows := fiftyKana
	if jis {
		rows = jisKana
	}
	plane := 0
	if shift {
		plane = 1
	}
	r := rows[plane][index]
	if !katakana && r >= 'ｦ' && r <= 'ﾝ' {
		return []rune(kanaOrder)[r-'ｦ']
	}
	return r
}

func (m *Machine) publishKana(r rune) {
	for _, part := range norm.NFD.String(string(r)) {
		switch part {
		case '\u3099':
			part = 'ﾞ'
		case '\u309a':
			part = 'ﾟ'
		}
		if m.Read(0xfcab) != 0 {
			for i, kana := range []rune(kanaOrder) {
				if kana == part {
					part = 'ｦ' + rune(i)
					break
				}
			}
		}
		m.publishLanguageRune(part)
	}
}

// Common Hepburn and Kunrei spellings share a streaming kana input buffer.
var romajiSyllables = map[string]string{
	"a": "あ", "i": "い", "u": "う", "e": "え", "o": "お",
	"ka": "か", "ki": "き", "ku": "く", "ke": "け", "ko": "こ",
	"sa": "さ", "shi": "し", "si": "し", "su": "す", "se": "せ", "so": "そ",
	"ta": "た", "chi": "ち", "ti": "ち", "tsu": "つ", "tu": "つ", "te": "て", "to": "と",
	"na": "な", "ni": "に", "nu": "ぬ", "ne": "ね", "no": "の",
	"ha": "は", "hi": "ひ", "fu": "ふ", "hu": "ふ", "he": "へ", "ho": "ほ",
	"ma": "ま", "mi": "み", "mu": "む", "me": "め", "mo": "も",
	"ya": "や", "yu": "ゆ", "yo": "よ",
	"ra": "ら", "ri": "り", "ru": "る", "re": "れ", "ro": "ろ",
	"wa": "わ", "wo": "を",
	"ga": "が", "gi": "ぎ", "gu": "ぐ", "ge": "げ", "go": "ご",
	"za": "ざ", "ji": "じ", "zi": "じ", "zu": "ず", "ze": "ぜ", "zo": "ぞ",
	"da": "だ", "di": "ぢ", "du": "づ", "de": "で", "do": "ど",
	"ba": "ば", "bi": "び", "bu": "ぶ", "be": "べ", "bo": "ぼ",
	"pa": "ぱ", "pi": "ぴ", "pu": "ぷ", "pe": "ぺ", "po": "ぽ",
	"kya": "きゃ", "kyu": "きゅ", "kyo": "きょ",
	"gya": "ぎゃ", "gyu": "ぎゅ", "gyo": "ぎょ",
	"sha": "しゃ", "shu": "しゅ", "sho": "しょ", "sya": "しゃ", "syu": "しゅ", "syo": "しょ",
	"ja": "じゃ", "ju": "じゅ", "jo": "じょ", "jya": "じゃ", "jyu": "じゅ", "jyo": "じょ",
	"cha": "ちゃ", "chu": "ちゅ", "cho": "ちょ", "tya": "ちゃ", "tyu": "ちゅ", "tyo": "ちょ",
	"nya": "にゃ", "nyu": "にゅ", "nyo": "にょ",
	"hya": "ひゃ", "hyu": "ひゅ", "hyo": "ひょ",
	"bya": "びゃ", "byu": "びゅ", "byo": "びょ",
	"pya": "ぴゃ", "pyu": "ぴゅ", "pyo": "ぴょ",
	"mya": "みゃ", "myu": "みゅ", "myo": "みょ",
	"rya": "りゃ", "ryu": "りゅ", "ryo": "りょ",
	"xa": "ぁ", "xi": "ぃ", "xu": "ぅ", "xe": "ぇ", "xo": "ぉ",
	"xya": "ゃ", "xyu": "ゅ", "xyo": "ょ", "xtu": "っ", "xtsu": "っ",
	"fa": "ふぁ", "fi": "ふぃ", "fe": "ふぇ", "fo": "ふぉ",
}

var romajiPrefixes = func() map[string]bool {
	prefixes := map[string]bool{"n": true, "nn": true}
	for syllable := range romajiSyllables {
		for i := 1; i < len(syllable); i++ {
			prefixes[syllable[:i]] = true
		}
	}
	return prefixes
}()

func (m *Machine) typeRomaji(ch byte) {
	if ch == 0 {
		return
	}
	if ch >= 'A' && ch <= 'Z' {
		ch += 'a' - 'A'
	}
	pending := m.romaji
	if pending == "n" && ch == '\'' {
		m.publishKana('ん')
		m.romaji = ""
		return
	}
	if ch < 'a' || ch > 'z' {
		m.finishRomaji()
		switch ch {
		case '.':
			m.publishKana('｡')
		case ',':
			m.publishKana('､')
		case '-':
			m.publishKana('ｰ')
		default:
			m.putLanguageByte(ch)
		}
		return
	}
	if pending == "nn" {
		m.publishKana('ん')
		pending = ""
		if strings.ContainsRune("aiueoy", rune(ch)) {
			pending = "n"
		}
	}
	if pending == "n" && ch != 'n' && !strings.ContainsRune("aiueoy", rune(ch)) {
		m.publishKana('ん')
		pending = ""
	}
	if len(pending) == 1 && pending[0] == ch && ch != 'n' && !strings.ContainsRune("aiueo", rune(ch)) {
		m.publishKana('っ')
		pending = ""
	}
	pending += string(ch)
	for pending != "" {
		if kana, ok := romajiSyllables[pending]; ok {
			for _, r := range kana {
				m.publishKana(r)
			}
			pending = ""
		} else if romajiPrefixes[pending] {
			break
		} else {
			m.putLanguageByte(pending[0])
			pending = pending[1:]
		}
	}
	m.romaji = pending
}

func (m *Machine) finishRomaji() {
	if m.romaji == "n" || m.romaji == "nn" {
		m.publishKana('ん')
	} else {
		m.QueueBIOSKeyboard([]byte(m.romaji))
	}
	m.romaji = ""
}

func (m *Machine) japaneseKeyboard() bool {
	return m.language != nil && m.language.Codec.Locale() == msxtext.Japanese && m.Keyboard.layout.Japanese()
}
