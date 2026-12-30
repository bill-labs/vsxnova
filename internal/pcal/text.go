// SPDX-License-Identifier: GPL-3.0-or-later

package pcal

import (
	"go.one-one.info/calendar/almanac"
	"go.one-one.info/calendar/i18n"
)

// This file holds what pcal decides per language that is not wording: the
// holiday tradition and the first day of the week a language's speakers
// most likely want. The wording itself -- panel labels, diagnostics and the
// help page -- lives in locales/ and is read through the catalog in
// catalog.go, because a translator should never have to open a .go file to
// change a sentence.
//
// Adding a language means adding its JSON catalog and its help page, plus a
// grammar entry in phrase.go if the language does not compose like the ones
// already here. These two functions need an entry only if the new language
// breaks their default.

// defaultTradition picks the holiday tradition a language's speakers are
// most likely to want. It is a convention with obvious exceptions --
// Orthodox anglophones, Catholic Russians -- so it is only ever a default,
// --tradition overrides it, and the rendered output always says which
// Easter it is showing rather than leaving the choice invisible.
func defaultTradition(l i18n.Locale) almanac.Tradition {
	switch l {
	case i18n.RU, i18n.BE:
		return almanac.TraditionOrthodox
	case i18n.UK:
		// The Orthodox Church of Ukraine moved its fixed feasts to the
		// Revised Julian calendar in September 2023 and 25 December is
		// now the civil Christmas holiday, so that is the likelier
		// default -- but Ukrainian speakers are genuinely split, which
		// is why this stays a default and the tradition is named in the
		// output rather than assumed.
		return almanac.TraditionOrthodoxRevised
	default:
		return almanac.TraditionWestern
	}
}

// defaultWeekStart is a civil convention, not a religious one, which is
// why it is a separate axis from --tradition: the United States starts
// the week on Sunday while sharing the Western holiday calendar with
// most of Europe, which does not.
func defaultWeekStart(l i18n.Locale) uint8 {
	switch l {
	case i18n.EN:
		return weekStartSunday
	default:
		return weekStartMonday
	}
}

// message renders a cliError in the active language, always naming the
// argument that caused it. The reference answered every malformed command
// line with one undifferentiated sentence, which told the user that
// something was wrong but never what or where.
//
// Placeholders are named rather than positional -- {token} is the argument
// that caused the failure, {value} whatever else the code carries -- because
// a translator reordering a sentence should not have to reason about verb
// order, and a message that uses only one of the two must not have to
// mention the other.
//
// An unrecognized code degrades to the "I do not understand this" message
// rather than rendering a bare key. English is the canonical key set, so it
// is the one asked whether a code is known at all; the language the reader
// asked for is chosen afterwards, by T.
func (e *cliError) message(profile Profile, l i18n.Locale) string {
	key := errKey(e.code)
	if _, known := messages.Lookup(i18n.Default, key); !known {
		key = errKey(errBadToken)
	}
	return messages.T(l, key, "token", e.token, "value", e.extra, "command", profile.name())
}

func errKey(c errCode) string { return "pcal.err." + string(c) }

// label returns one of the day view's panel captions.
func label(l i18n.Locale, name string) string { return messages.T(l, "pcal.label."+name) }
