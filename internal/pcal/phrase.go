// SPDX-License-Identifier: GPL-3.0-or-later

package pcal

import (
	"fmt"
	"strconv"
	"strings"

	"go.one-one.info/calendar"
	"go.one-one.info/calendar/almanac"
	"go.one-one.info/calendar/i18n"
	"go.one-one.info/calendar/names"
)

// This file is pcal's phrase layer: the sentence-level composition the
// engine deliberately stops short of. The engine supplies vocabulary --
// month, weekday, zodiac, holiday and calendar-system names, already
// inflected where a language inflects them -- and this file glues that
// vocabulary into sentences, because the glue is what differs between one
// renderer and the next.
//
// The words of that glue are not here. They are in locales/, read through
// the catalog, together with the patterns saying what order they go in --
// "{verb} {parts}" for a language that leads with the verb, "  {parts}
// {verb}" for one that trails it. What is left in Go is what a pattern
// cannot express because it is computed rather than chosen: which plural
// form a numeral takes, and which ending a Belarusian ordinal takes. Those
// depend on the number, so they are code; everything that depends only on
// which language is being spoken is data.

// slavicPlural is the three-form rule shared by Russian, Ukrainian and
// Belarusian: agreement follows the last two digits, so 11..14 take the
// "many" form even though they end in 1..4.
func slavicPlural(n int64) int {
	if n < 0 {
		n = -n
	}
	switch mod100, mod10 := n%100, n%10; {
	case mod100 >= 10 && mod100 <= 20:
		return 2
	case mod10 >= 2 && mod10 <= 4:
		return 1
	case mod10 == 1:
		return 0
	default:
		return 2
	}
}

// twoFormPlural is the English and Italian rule: one, or not one.
func twoFormPlural(n int64) int {
	if n < 0 {
		n = -n
	}
	if n == 1 {
		return 0
	}
	return 2
}

// pluralRules names the counting rule each language follows. A rule is
// shared by a family rather than written per language, so adding a sixth
// language is usually picking one of these two -- but it must be picked
// explicitly, because a language silently defaulting to the wrong rule
// misagrees only on some numbers and reads correctly on the rest.
var pluralRules = map[i18n.Locale]func(int64) int{
	i18n.EN: twoFormPlural,
	i18n.RU: slavicPlural,
	i18n.UK: slavicPlural,
	i18n.BE: slavicPlural,
	i18n.IT: twoFormPlural,
}

// pluralForms names the three slots a unit word has in the catalog, in the
// order the rules above index them.
var pluralForms = [3]string{"one", "few", "many"}

func pluralFor(l i18n.Locale) func(int64) int {
	if r, ok := pluralRules[l]; ok {
		return r
	}
	return twoFormPlural
}

// unitWord returns the form "day", "month" or "year" takes beside n.
func unitWord(l i18n.Locale, unit string, n int64) string {
	return messages.T(l, "pcal.unit."+unit+"."+pluralForms[pluralFor(l)(n)])
}

// counted renders a numeral with its unit word: "3 дня", "3 days".
func counted(l i18n.Locale, unit string, n int64) string {
	return messages.T(l, "pcal.counted", "n", n, "unit", unitWord(l, unit, n))
}

// ordinalSuffix is the ending a numeral written in digits takes when it is
// used as an ordinal. Belarusian is the only language here where it depends
// on the numeral rather than being one ending for all of them, which is why
// this is a function at all; every other language states its ending in the
// catalog, and a language that writes ordinals without one states nothing
// and gets nothing.
func ordinalSuffix(l i18n.Locale, n int64) string {
	if l == i18n.BE {
		return ordinalSuffixBE(n)
	}
	s, _ := messages.Lookup(l, "pcal.ordinalSuffix")
	return s
}

// ordinalSuffixBE is the hyphenated ending a Belarusian ordinal takes when
// it is written in digits. Unlike Russian, where "-й" fits every numeral,
// Belarusian splits: "другі" and "трэці" end in -і, everything else in -ы,
// and the teens follow "дванаццаты" rather than the digit they end with.
//
// These two endings are the only words left in this package's Go, and they
// stay here on purpose. The rule and the endings it chooses between are one
// fact about one language: splitting them across a .go file and a .json file
// would mean nobody could check either half without reading the other.
func ordinalSuffixBE(n int64) string {
	if n < 0 {
		n = -n
	}
	if mod100 := n % 100; mod100 >= 11 && mod100 <= 14 {
		return "ы"
	}
	if mod10 := n % 10; mod10 == 2 || mod10 == 3 {
		return "і"
	}
	return "ы"
}

// yearLabel renders a year with its era suffix, "2026" or "753 до н.э.".
func yearLabel(cfg config, d calendar.Date) string {
	return fmt.Sprintf("%d%s", d.Year(), names.EraSuffix(d.Era(), cfg.lang))
}

// formatDate renders a full date in whatever form the language uses --
// for Russian the month lands in the genitive, which the engine's
// FormatYMD already handles.
func formatDate(cfg config, d calendar.Date) string { return names.FormatYMD(d, cfg.lang) }

// formatDateWithWeekday prefixes formatDate with the weekday, inflected
// for use after a preposition where the language inflects.
func formatDateWithWeekday(cfg config, d calendar.Date) string {
	wd := names.WeekdayCase(d.Weekday(), names.Genitive, cfg.lang)
	return wd + messages.T(cfg.lang, "pcal.weekdaySep") + formatDate(cfg, d)
}

// formatSystemConversion explains that a date given in one calendar is a
// different date in another. The sentence has one shape in every language --
// a clause naming a date and the calendar it is read in, then that clause
// again behind a lead word -- so the shape is written here once and every
// word in it comes from the catalog.
//
// The calendar-system name cannot be the engine's: Russian's "по … календарю"
// wants the dative, Ukrainian's "за … календарем" the instrumental,
// Belarusian's "паводле … календара" the genitive, and Italian needs
// "calendario giuliano" where the engine's heading reads "Calendario
// giuliano". Each language fills calendarSystem.inPhrase with the form its
// own clause puts the name in, so none has to name a case it does not have,
// and a language whose clause needs no inflection simply repeats the
// nominative.
func formatSystemConversion(cfg config, given, equivalent calendar.Date) string {
	clause := func(d calendar.Date) string {
		return messages.T(cfg.lang, "pcal.dateInSystem",
			"date", names.FormatYMD(d, cfg.lang),
			"system", messages.T(cfg.lang, "calendarSystem.inPhrase."+strconv.Itoa(int(d.System()))))
	}
	return clause(given) + " - \n  " + messages.T(cfg.lang, "pcal.systemConversion.lead") + " " + clause(equivalent)
}

// timeUnit renders "3 дня" / "3 days", or nothing at all when n is zero:
// a unit is omitted rather than printed as zero of itself.
func timeUnit(l i18n.Locale, unit string, n int64) []string {
	if n == 0 {
		return nil
	}
	return []string{counted(l, unit, n)}
}

// differenceStrings renders a year/month/day breakdown as a list of
// phrases, appending the day total whenever the breakdown is not
// days-only (a difference measured purely in days needs no restatement).
func differenceStrings(cfg config, years, months, days, totalDays int64) []string {
	lang := cfg.lang
	var l []string
	l = append(l, timeUnit(lang, "year", years)...)
	l = append(l, timeUnit(lang, "month", months)...)
	l = append(l, timeUnit(lang, "day", days)...)
	if years != 0 || months != 0 {
		total := timeUnit(lang, "day", totalDays)
		if len(total) == 0 {
			total = []string{counted(lang, "day", 0)}
		}
		l = append(l, messages.T(lang, "pcal.total", "total", total[0]))
	}
	return l
}

// relativeDayPhrase describes a date's distance from today. The first line
// is a standalone summary, the rest name the distance -- by name within
// the range the language has words for, otherwise as a year/month/day
// breakdown wrapped in the language's "in ..." / "... ago" frame.
func relativeDayPhrase(cfg config, diff almanac.RelativeDiff) []string {
	lang := cfg.lang
	td := diff.TotalDays
	// nearDay keys are indexed by the day delta plus three, so today is 3.
	// A language states only the distances it has a word for; the rest fall
	// through to the general "N days ago" form below.
	nearName, near := "", false
	if idx := td + 3; idx >= 0 && idx < 7 {
		nearName, near = messages.Lookup(lang, "pcal.nearDay."+strconv.FormatInt(idx, 10))
	}

	var summary, prefix, suffix string
	switch {
	case td < 0:
		summary, prefix, suffix = "was", "", messages.T(lang, "pcal.rel.ago")
	case td > 0:
		summary, prefix, suffix = "willBe", messages.T(lang, "pcal.rel.in"), ""
	default:
		summary = "is"
	}
	if !near {
		switch {
		case td < 0:
			summary = "passed"
		case td > 0:
			summary = "comes"
		}
	}

	out := []string{messages.T(lang, "pcal.rel."+summary)}
	if near {
		return append(out, nearName)
	}
	if prefix != "" {
		out = append(out, prefix)
	}
	// Years/Months/Days are magnitudes; TotalDays carries the sign, which
	// the surrounding frame already expresses.
	total := td
	if total < 0 {
		total = -total
	}
	out = append(out, differenceStrings(cfg, diff.Years, diff.Months, diff.Days, total)...)
	if suffix != "" {
		out = append(out, suffix)
	}
	return out
}

// dayCountLines renders the two lines under the big day number. The label
// follows the sign of the linear day count, not the date's era: Julian's
// two-day offset puts 1 Jan AD 1 at raw day -1, so an AD date can
// legitimately sit before the count's origin.
func dayCountLines(cfg config, rawDays int64) (string, string) {
	magnitude, before := rawDays, false
	if magnitude <= 0 {
		magnitude, before = -magnitude, true
	}
	if before {
		return counted(cfg.lang, "day", magnitude), messages.T(cfg.lang, "pcal.era.before")
	}
	return messages.T(cfg.lang, "pcal.dayCount.after",
			"n", magnitude, "ord", ordinalSuffix(cfg.lang, magnitude)),
		messages.T(cfg.lang, "pcal.era.after")
}

// elapsedSentence renders the difference report's second line. The verb
// agrees with the count and with whether the span is behind or ahead, and
// its place in the line is the language's own -- English trails it, the rest
// lead with it -- so the order is a pattern in the catalog rather than a
// branch here.
//
// All four forms are named even though most languages fill only three
// distinct words into them: Russian's future verb does not agree with the
// count, Italian's does ("manca" against "mancano"). A language that makes
// no such distinction repeats itself, which is cheaper than a rule saying
// when the distinction may be skipped.
//
// The verbs carry their own leading spaces, which right-align them within a
// language so that the parts after them always start in the same column
// whichever form is chosen.
func elapsedSentence(cfg config, future bool, total int64, parts []string) string {
	form := "pastMany"
	switch {
	case future && total == 1:
		form = "futureOne"
	case future:
		form = "future"
	case total == 1:
		form = "pastOne"
	}
	return messages.T(cfg.lang, "pcal.elapsed.pattern",
		"verb", messages.T(cfg.lang, "pcal.elapsed."+form),
		"parts", strings.Join(parts, " "))
}

// holidayName resolves a holiday's catalog key through the engine,
// qualifying it with the tradition that keeps it -- "Пасха (правосл.)" --
// only under --tradition both.
//
// That is the one view where both traditions are on the same calendar and
// the reader has two Easters to tell apart. Under any single tradition the
// qualifier would distinguish the feast from nothing, and would appear on
// the handful of feasts that have a counterpart and not on the rest, which
// reads as those being the odd ones out.
func holidayName(cfg config, id almanac.HolidayID) string {
	if cfg.tradition != almanac.TraditionBoth {
		return names.Holiday(id.Key(), cfg.lang)
	}
	return names.HolidayRite(id.Key(), id.Rite(), cfg.lang)
}
