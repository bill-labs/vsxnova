// SPDX-License-Identifier: GPL-3.0-or-later

package pcal

import (
	"strings"

	"go.one-one.info/calendar"
	"go.one-one.info/calendar/almanac"
	"go.one-one.info/calendar/i18n"
)

// This file is pcal's argument grammar. Its one governing rule is that a
// single argument describes a single thing -- one date, or one shift.
// Nothing here consumes a variable number of tokens, so there is no
// "where does parameter 1 end" question for the user to get wrong, and
// two dates written next to each other simply mean two dates.
//
// The second rule is that the parser never consults the active language.
// Date order is fixed by the separator, not by locale:
//
//	hyphens -> big-endian, ISO 8601 order:  2026, 2026-06, 2026-06-23
//	dots    -> little-endian, European:     06.2026, 23.06.2026
//	slashes -> refused
//
// Slashes are refused on purpose. 06/23/2026 and 23/06/2026 are both in
// live use among the languages this program targets, so there is no
// reading of a slashed date that is right everywhere; guessing from the
// locale would make the same string mean different days on different
// machines, which is exactly the failure mode a date tool must not have.
//
// The year is never optional in a civil date. That keeps every form positional: the last
// dotted component is always the year, the first hyphenated one always
// is, and no rule anywhere has to count digits or compare a component
// against 12 to decide what it is.

// errCode identifies a parse or validation failure. Its value is the suffix
// of the catalog key holding the wording, so an error can name the offending
// token in the user's own language without this file knowing any of them.
type errCode string

const (
	errUnknownOption   errCode = "unknownOption"
	errMissingValue    errCode = "missingValue"
	errBadValue        errCode = "badValue"
	errBadToken        errCode = "badToken"
	errSlashDate       errCode = "slashDate"
	errShiftNoUnit     errCode = "shiftNoUnit"
	errShiftBadUnit    errCode = "shiftBadUnit"
	errTooManyArgs     errCode = "tooManyArgs"
	errTwoShifts       errCode = "twoShifts"
	errBadDate         errCode = "badDate"
	errYearRange       errCode = "yearRange"
	errDayRange        errCode = "dayRange"
	errNoEaster        errCode = "noEaster"
	errEasterAmbiguous errCode = "easterAmbiguous"
	errBadTime         errCode = "badTime"
	errBadZone         errCode = "badZone"
	errFormatTwoDates  errCode = "formatTwoDates"
	errTooNarrow       errCode = "tooNarrow"
	errConflict        errCode = "conflict"
	errUnexpectedValue errCode = "unexpectedValue"
	errDayNeedsDate    errCode = "dayNeedsDate"
	errGridNeedsMonth  errCode = "gridNeedsMonth"
	errSpanNeedsDates  errCode = "spanNeedsDates"
	errUseDate         errCode = "useDate"
	errSyncAlone       errCode = "syncAlone"
)

// errCodes enumerates the constants above. Go cannot walk a const block, and
// without a list nothing can check that every code a caller may raise has
// wording in every language -- the one failure that shows up as a diagnostic
// about the wrong thing entirely.
var errCodes = []errCode{
	errUnknownOption, errMissingValue, errBadValue, errBadToken, errSlashDate,
	errShiftNoUnit, errShiftBadUnit, errTooManyArgs, errTwoShifts, errBadDate,
	errYearRange, errDayRange, errNoEaster, errEasterAmbiguous,
	errBadTime, errBadZone, errFormatTwoDates, errTooNarrow,
	errConflict, errUnexpectedValue, errDayNeedsDate, errGridNeedsMonth,
	errSpanNeedsDates, errUseDate, errSyncAlone,
}

// cliError is a failure with the text that caused it, kept apart from its
// wording so the wording can be chosen after the language is known.
type cliError struct {
	code  errCode
	token string // the offending argument, quoted into the message
	extra string // an option value, a valid-value list -- code-specific
}

func (e *cliError) Error() string { return string(e.code) + ": " + e.token }

func failf(code errCode, token, extra string) *cliError {
	return &cliError{code: code, token: token, extra: extra}
}

// digitsOnly reports whether s is a non-empty run of ASCII digits. The
// whole grammar is built from runs of digits and single-character
// separators, so this is the only lexical test the parser needs.
func digitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// atoi converts a digit run to int64. Callers must have checked
// digitsOnly first. Values far past the year range saturate rather than
// wrap, so an absurd input is rejected by the range check as too large
// instead of silently becoming a small number.
func atoi(s string) int64 {
	var n int64
	for i := 0; i < len(s); i++ {
		n = n*10 + int64(s[i]-'0')
		if n > 1<<40 {
			return 1 << 40
		}
	}
	return n
}

// atoiExact converts a digit run to int64 without saturating, reporting
// failure for anything that will not fit. Callers must have checked
// digitsOnly first. Use it where the value is not a year -- a year has a
// range check downstream that catches a saturated one, and a count of
// seconds does not.
func atoiExact(s string) (int64, bool) {
	const limit = int64(1) << 62
	var n int64
	for i := 0; i < len(s); i++ {
		if n > limit/10 {
			return 0, false
		}
		n = n*10 + int64(s[i]-'0')
		if n < 0 {
			return 0, false
		}
	}
	return n, true
}

// dateFields is what one date token denotes before it is checked against
// a calendar: which fields were written, and what they said. Absence is
// tracked explicitly rather than by a zero value, so "0" is a bad day
// rather than a missing one -- the original program could not tell those
// apart and silently treated 0 as "omitted".
type dateFields struct {
	year             int64
	month, day       uint8
	hasMonth, hasDay bool
}

// parseYMD reads the hyphenated, big-endian form: Y, Y-M, or Y-M-D.
func parseYMD(tok string) (dateFields, *cliError) {
	var f dateFields
	parts := strings.Split(tok, "-")
	if len(parts) > 3 {
		return f, failf(errBadToken, tok, "")
	}
	for _, p := range parts {
		if !digitsOnly(p) {
			return f, failf(errBadToken, tok, "")
		}
	}
	f.year = atoi(parts[0])
	if len(parts) >= 2 {
		f.month, f.hasMonth = uint8(atoi(parts[1])), true
	}
	if len(parts) == 3 {
		f.day, f.hasDay = uint8(atoi(parts[2])), true
	}
	return f, nil
}

// parseDMY reads the dotted, little-endian form: M.Y or D.M.Y. The year
// is always last, so no component's role depends on its value.
func parseDMY(tok string) (dateFields, *cliError) {
	var f dateFields
	parts := strings.Split(tok, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return f, failf(errBadToken, tok, "")
	}
	for _, p := range parts {
		if !digitsOnly(p) {
			return f, failf(errBadToken, tok, "")
		}
	}
	if len(parts) == 2 {
		f.month, f.hasMonth = uint8(atoi(parts[0])), true
		f.year = atoi(parts[1])
		return f, nil
	}
	f.day, f.hasDay = uint8(atoi(parts[0])), true
	f.month, f.hasMonth = uint8(atoi(parts[1])), true
	f.year = atoi(parts[2])
	return f, nil
}

// parseCalendarDate reads any of the three plain date shapes: a bare year,
// the hyphenated big-endian form, or the dotted little-endian one.
func parseCalendarDate(tok string) (dateFields, *cliError) {
	switch {
	case strings.ContainsAny(tok, "/\\"):
		return dateFields{}, failf(errSlashDate, tok, "")
	case strings.Contains(tok, "-"):
		return parseYMD(tok)
	case strings.Contains(tok, "."):
		return parseDMY(tok)
	case digitsOnly(tok):
		return dateFields{year: atoi(tok)}, nil
	}
	return dateFields{}, failf(errBadToken, tok, "")
}

// parseDateToken parses one argument as a date, including the prefixed
// forms. The prefixes compose in one direction only -- bc: may wrap a
// plain date, easter: and day: take a bare number -- which is enough for
// every date this program can name and keeps the token readable.
func parseDateToken(tok string, cfg config) (dateSpec, *cliError) {
	// @1780000000 names an instant rather than a date, so none of the
	// grammar below applies to it: it carries its own time of day, and
	// there is no calendar or era to state because a count of seconds
	// since 1970 is the same count in every calendar. `unix:` is the
	// same thing spelled the way this program's other sources of a date
	// are spelled, for a script that would rather not lean on a sigil.
	if rest, ok := cutUnixPrefix(tok); ok {
		neg := false
		if len(rest) > 0 && (rest[0] == '+' || rest[0] == '-') {
			neg, rest = rest[0] == '-', rest[1:]
		}
		if !digitsOnly(rest) {
			return dateSpec{}, failf(errBadToken, tok, "")
		}
		// Read exactly, not through atoi. atoi saturates at 2^40 so that
		// an absurd year is refused as too large rather than wrapping to
		// a small one -- but 2^40 seconds is the year 36812, which is a
		// year this program can render, so a saturated Unix time would
		// not be refused at all. It would be answered, with a date
		// nobody asked for.
		n, ok := atoiExact(rest)
		if !ok {
			return dateSpec{}, failf(errBadToken, tok, "")
		}
		if neg {
			n = -n
		}
		return dateSpec{kind: specInstant, unixSec: n}, nil
	}

	era := calendar.AnnoDomini
	system := cfg.inSystem
	body := tok

	// The time of day comes off before anything else is read. It is the
	// one part of a token whose own separators (':' and '.') are already
	// spoken for by the prefixes and by the dotted date form, so leaving
	// it in would make every rule below have to know about it.
	var tod timeOfDay
	if head, rest, ok := cutTimeOfDay(body); ok {
		t, err := parseTimeOfDay(tok, rest)
		if err != nil {
			return dateSpec{}, err
		}
		tod, body = t, head
	}

	// Era and calendar prefixes may be written in either order and are
	// consumed until none is left. A per-date calendar is what makes a
	// difference between two dates in *different* calendars expressible
	// -- j:0001-01-01 g:0001-01-01 -- which a single --in could not say.
	for {
		if rest, ok := cutPrefix(body, "bc:"); ok {
			era, body = calendar.BeforeChrist, rest
			continue
		}
		if rest, ok := cutPrefix(body, "ad:"); ok {
			era, body = calendar.AnnoDomini, rest
			continue
		}
		if isTerminalPrefix(body) {
			break
		}
		if name, rest, ok := cutCalendarPrefix(body); ok {
			s, known := systemByName(name)
			if !known {
				return dateSpec{}, failf(errBadToken, tok, "")
			}
			system, body = s, rest
			continue
		}
		break
	}

	if rest, ok := cutPrefix(body, "easter:"); ok {
		if !digitsOnly(rest) {
			return dateSpec{}, failf(errBadToken, tok, "")
		}
		return dateSpec{kind: specEaster, system: system, era: era, year: atoi(rest), tod: tod}, nil
	}
	if rest, ok := cutPrefix(body, "day:"); ok {
		if !digitsOnly(rest) {
			return dateSpec{}, failf(errBadToken, tok, "")
		}
		return dateSpec{kind: specDays, system: system, era: era, days: atoi(rest), tod: tod}, nil
	}

	f, err := parseCalendarDate(body)
	if err != nil {
		// Report the whole token, prefix included: that is what the
		// user typed and what they have to fix.
		err.token = tok
		return dateSpec{}, err
	}
	return dateSpec{
		kind: specDate, system: system, era: era,
		hasYear: true, hasMonth: f.hasMonth, hasDay: f.hasDay,
		year: f.year, month: f.month, day: f.day,
		tod: tod,
	}, nil
}

// cutUnixPrefix splits the marker off a Unix-time token, in either of the
// two spellings.
func cutUnixPrefix(s string) (string, bool) {
	if rest, ok := cutPrefix(s, "unix:"); ok {
		return rest, true
	}
	return cutPrefix(s, "@")
}

// isTerminalPrefix reports whether the token continues with a prefix that
// names a source of a date rather than a property of one. Those end the
// prefix loop: what follows them is a number, not a further date token.
func isTerminalPrefix(s string) bool {
	if _, ok := cutPrefix(s, "easter:"); ok {
		return true
	}
	_, ok := cutPrefix(s, "day:")
	return ok
}

// cutCalendarPrefix splits a leading "<name>:" off s when the name is
// alphabetic, so that only a calendar name is offered to systemByName and
// a date like 2026-06-23 is never mistaken for a prefixed one.
func cutCalendarPrefix(s string) (name, rest string, ok bool) {
	i := strings.IndexByte(s, ':')
	if i <= 0 {
		return "", "", false
	}
	for j := 0; j < i; j++ {
		c := s[j] | 0x20
		if (c < 'a' || c > 'z') && s[j] != '-' {
			return "", "", false
		}
	}
	return s[:i], s[i+1:], true
}

func cutPrefix(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return "", false
}

// looksLikeShift reports whether tok is in the shift family rather than
// the option family. A leading sign followed by a digit is always a
// shift; this is why no option in this program is named with a digit,
// and why the reference's -1/-3 view flags had to be renamed.
func looksLikeShift(tok string) bool {
	if tok == "" {
		return false
	}
	// An explicit sign settles it: nothing else in the grammar starts
	// that way, so a malformed +3x is reported as a bad shift rather
	// than as an unknown option.
	if tok[0] == '+' || tok[0] == '-' {
		return len(tok) > 1 && tok[1] >= '0' && tok[1] <= '9'
	}
	// Unsigned, a shift starts with a digit and contains unit letters. A date
	// carries a separator, and a bare year carries no unit, so neither
	// can be mistaken for one.
	if !isASCIIDigit(tok[0]) {
		return false
	}
	hasUnit := false
	for i := 0; i < len(tok); i++ {
		switch c := tok[i]; {
		case c >= '0' && c <= '9':
		case c == 'd', c == 'w', c == 'm', c == 'y',
			c == 'D', c == 'W', c == 'M', c == 'Y':
			hasUnit = true
		default:
			return false
		}
	}
	return hasUnit
}

// parseShiftToken parses a shift: an optional sign, then any number of
// <count><unit> groups in any order, e.g. +1y2m10d, -3w, 100d. Repeats
// accumulate, so +1m1m is two months; nothing here needs the user to
// remember a field order or to pad a field they don't care about with a
// zero, which the reference's positional "<days> [<months>] [<years>]"
// did require.
func parseShiftToken(tok string) (dateSpec, *cliError) {
	body := tok
	sub := false
	if body != "" && (body[0] == '+' || body[0] == '-') {
		sub = body[0] == '-'
		body = body[1:]
	}
	if body == "" {
		return dateSpec{}, failf(errBadToken, tok, "")
	}

	var days, weeks, months, years int64
	seen := false
	for len(body) > 0 {
		j := 0
		for j < len(body) && body[j] >= '0' && body[j] <= '9' {
			j++
		}
		if j == 0 {
			return dateSpec{}, failf(errShiftBadUnit, tok, body[:1])
		}
		if j == len(body) {
			return dateSpec{}, failf(errShiftNoUnit, tok, "")
		}
		n := atoi(body[:j])
		switch body[j] {
		case 'd', 'D':
			days += n
		case 'w', 'W':
			weeks += n
		case 'm', 'M':
			months += n
		case 'y', 'Y':
			years += n
		default:
			return dateSpec{}, failf(errShiftBadUnit, tok, string(body[j]))
		}
		seen = true
		body = body[j+1:]
	}
	if !seen {
		return dateSpec{}, failf(errBadToken, tok, "")
	}
	return dateSpec{
		kind: specDiff, diffSub: sub,
		diffDays: days + weeks*7, diffMonths: months, diffYears: years,
	}, nil
}

// systemByName maps the accepted --in/--as values. Both the full names
// and their initials are accepted; the values are English at every
// language, like the option names themselves, so a script keeps working
// when the operator's locale changes.
func systemByName(v string) (calendar.System, bool) {
	switch strings.ToLower(v) {
	case "g", "gregorian":
		return calendar.Gregorian, true
	case "j", "julian":
		return calendar.Julian, true
	case "r", "revised", "revised-julian":
		return calendar.RevisedJulian, true
	}
	return 0, false
}

func traditionByName(v string) (almanac.Tradition, bool) {
	switch strings.ToLower(v) {
	case "none":
		return almanac.TraditionNone, true
	case "western", "west":
		return almanac.TraditionWestern, true
	// "eastern" is accepted alongside "orthodox" because the pair
	// western/eastern is how the split is usually named in prose, while
	// the engine's constant is named for the tradition itself.
	case "orthodox", "eastern", "east":
		return almanac.TraditionOrthodox, true
	// The New Calendarist reckoning, under the several names it goes by.
	// A bare "revised" is deliberately not among them: --in revised
	// already means the Revised Julian calendar, and the two are not the
	// same choice -- this one leaves Easter on the Julian paschalion.
	case "orthodox-revised", "orthodox-new", "eastern-new", "new-calendar":
		return almanac.TraditionOrthodoxRevised, true
	case "both", "all":
		return almanac.TraditionBoth, true
	}
	return "", false
}

const (
	weekStartMonday = 0
	weekStartSunday = 6
)

// maxMonthSpan caps each month range option.
const maxMonthSpan = 24

// monthCount reads a month span or count.
func monthCount(v string) (int, bool) {
	if !digitsOnly(v) {
		return 0, false
	}
	n := atoi(v)
	if n > maxMonthSpan {
		return 0, false
	}
	return int(n), true
}

func weekStartByName(v string) (uint8, bool) {
	switch strings.ToLower(v) {
	case "mon", "monday", "1":
		return weekStartMonday, true
	case "sun", "sunday", "0", "7":
		return weekStartSunday, true
	}
	return 0, false
}

var optionAliases = map[string]string{
	"-h": "--help", "-a": "--astro", "-z": "--zodiac",
	"-m": "--month", "-t": "--three", "-y": "--year",
	"-u": "--utc", "--universal": "--utc", "--zone": "--tz", "--timezone": "--tz",
	"-I": "--iso-8601", "--iso8601": "--iso-8601", "--rfc3339": "--rfc-3339",
	"-R": "--rfc-email", "--rfc-2822": "--rfc-email", "--rfc-5322": "--rfc-email",
	"--language": "--lang", "-rtc": "--rtc",
	"-syncrtc": "--syncrtc", "--rtcsync": "--syncrtc", "-rtcsync": "--syncrtc",
}

func normalizeOption(profile Profile, name string) string {
	if name == "-d" {
		if profile == ProfileCal {
			return "--day"
		}
		return "--date"
	}
	if alias := optionAliases[name]; alias != "" {
		return alias
	}
	return name
}

func optionAllowed(profile Profile, name string) bool {
	switch name {
	case "--astro", "--zodiac", "--day", "--month", "--three", "--year",
		"--week-numbers", "--day-of-year", "--vertical", "--week-start",
		"--months-after", "--months-before", "--months":
		return profile == ProfileCal
	case "--date", "--iso-8601", "--rfc-3339", "--rfc-email", "--syncrtc":
		return profile == ProfileDate
	}
	return true
}

func takesOptionValue(name string) bool {
	switch name {
	case "--date", "--iso-8601", "--rfc-3339", "--tz", "--in", "--as", "--tradition",
		"--lang", "--week-start", "--months-after", "--months-before", "--months":
		return true
	}
	return false
}

// parseArgs walks the command line once. Options may appear anywhere and
// the two positional slots are filled in the order they appear.
func parseArgs(profile Profile, args []string, env envDefaults) (config, []dateSpec, *cliError) {
	cfg := config{
		inSystem:  calendar.Gregorian,
		lang:      env.lang,
		observer:  env.observer,
		weekStart: 255, // unset; resolved from the language below
	}
	var traditionSet bool
	var positional []string
	var viewOption, detailOption, rangeOption, formatOption, gridOption string
	selectView := func(name string, view calendarViewMode) *cliError {
		if cfg.view != viewDefault && cfg.view != view {
			return failf(errConflict, viewOption, name)
		}
		cfg.view, viewOption = view, name
		return nil
	}
	selectFormat := func(name, format string) *cliError {
		if formatOption != "" {
			return failf(errConflict, formatOption, name)
		}
		formatOption = name
		cfg.format = format
		return nil
	}

	for i := 0; i < len(args); i++ {
		a := args[i]

		// A plus followed by a digit starts a shift, even if its units
		// are invalid. Other plus tokens are DATE layouts.
		if strings.HasPrefix(a, "+") && !looksLikeShift(a) {
			if profile != ProfileDate {
				return cfg, nil, failf(errUseDate, a, "")
			}
			if err := selectFormat("+FORMAT", a[1:]); err != nil {
				return cfg, nil, err
			}
			continue
		}
		if looksLikeShift(a) || !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}

		name, inline, hasInline := strings.Cut(a, "=")
		// -I supports an attached precision, e.g. -Iseconds.
		if spec, ok := strings.CutPrefix(name, "-I"); ok && spec != "" && !hasInline {
			name, inline, hasInline = "-I", spec, true
		}
		option := normalizeOption(profile, name)
		if !optionAllowed(profile, option) {
			return cfg, nil, failf(errUnknownOption, name, "")
		}
		if hasInline && !takesOptionValue(option) {
			return cfg, nil, failf(errUnexpectedValue, name, "")
		}
		value := func() (string, *cliError) {
			if hasInline {
				return inline, nil
			}
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") && !looksLikeShift(args[i+1]) {
				return "", failf(errMissingValue, name, "")
			}
			i++
			return args[i], nil
		}

		switch option {
		case "--help":
			cfg.help = true
		case "--rtc":
			cfg.readRTC = true
		case "--syncrtc":
			cfg.syncRTC = true
		case "--astro", "--zodiac", "--day":
			if err := selectView(name, viewDay); err != nil {
				return cfg, nil, err
			}
			if option != "--day" {
				detail := dayAstronomy
				if option == "--zodiac" {
					detail = dayZodiac
				}
				if cfg.details != dayAuto && cfg.details != detail {
					return cfg, nil, failf(errConflict, detailOption, name)
				}
				cfg.details, detailOption = detail, name
			}
		case "--iso-8601", "--rfc-3339":
			spec, layoutFor := inline, isoLayoutFor
			if option == "--rfc-3339" {
				var err *cliError
				spec, err = value()
				if err != nil {
					return cfg, nil, err
				}
				layoutFor = rfc3339LayoutFor
			}
			layout, ok := layoutFor(spec)
			if !ok {
				return cfg, nil, failf(errBadValue, name, spec)
			}
			if err := selectFormat(name, layout); err != nil {
				return cfg, nil, err
			}
		case "--rfc-email":
			if err := selectFormat(name, rfcEmailLayout); err != nil {
				return cfg, nil, err
			}
		case "--utc":
			cfg.utc = true
		case "--tz":
			v, err := value()
			if err != nil {
				return cfg, nil, err
			}
			loc, ok := zoneByName(v, env.zones, env.localZone)
			if !ok {
				return cfg, nil, failf(errBadZone, name, v)
			}
			cfg.zoneLoc, cfg.zoneSet = loc, true
		case "--date":
			v, err := value()
			if err != nil {
				return cfg, nil, err
			}
			positional = append(positional, v)
		case "--month", "--three", "--year":
			view := viewMonth
			if option == "--three" {
				view = viewThreeMonth
			} else if option == "--year" {
				view = viewYear
			}
			if err := selectView(name, view); err != nil {
				return cfg, nil, err
			}
		case "--week-numbers", "--day-of-year", "--vertical":
			gridOption = name
			switch option {
			case "--week-numbers":
				cfg.weekNumbers = true
			case "--day-of-year":
				cfg.dayOfYear = true
			case "--vertical":
				cfg.vertical = true
			}
		case "--months-after", "--months-before", "--months":
			if err := selectView(name, viewMonthRange); err != nil {
				return cfg, nil, err
			}
			if rangeOption != "" && rangeOption != option && (rangeOption == "--months" || option == "--months") {
				return cfg, nil, failf(errConflict, rangeOption, name)
			}
			rangeOption = option
			v, err := value()
			if err != nil {
				return cfg, nil, err
			}
			n, ok := monthCount(v)
			if !ok || (option == "--months" && n == 0) {
				return cfg, nil, failf(errBadValue, name, v)
			}
			switch option {
			case "--months-after":
				cfg.monthsAfter = n
			case "--months-before":
				cfg.monthsBefore = n
			case "--months":
				cfg.monthsAfter = n - 1
			}
		case "--in":
			v, err := value()
			if err != nil {
				return cfg, nil, err
			}
			s, ok := systemByName(v)
			if !ok {
				return cfg, nil, failf(errBadValue, name, v)
			}
			cfg.inSystem = s
		case "--as":
			v, err := value()
			if err != nil {
				return cfg, nil, err
			}
			s, ok := systemByName(v)
			if !ok {
				return cfg, nil, failf(errBadValue, name, v)
			}
			cfg.asSystem, cfg.asSet = s, true
		case "--tradition":
			v, err := value()
			if err != nil {
				return cfg, nil, err
			}
			t, ok := traditionByName(v)
			if !ok {
				return cfg, nil, failf(errBadValue, name, v)
			}
			cfg.tradition, traditionSet = t, true
		case "--lang":
			v, err := value()
			if err != nil {
				return cfg, nil, err
			}
			lang := i18n.Locale(strings.ToLower(v))
			if lang != i18n.EN && lang != env.lang {
				return cfg, nil, failf(errBadValue, name, v)
			}
			cfg.lang = lang
		case "--week-start":
			gridOption = name
			v, err := value()
			if err != nil {
				return cfg, nil, err
			}
			w, ok := weekStartByName(v)
			if !ok {
				return cfg, nil, failf(errBadValue, name, v)
			}
			cfg.weekStart = w
		default:
			return cfg, nil, failf(errUnknownOption, a, "")
		}
	}

	// Language-derived defaults are applied only where the user was
	// silent. They are conventions, not facts about the language, so
	// every one of them is overridable and the choice is visible in the
	// output (the day view labels Easter with its tradition).
	if !traditionSet {
		cfg.tradition = defaultTradition(cfg.lang)
	}
	if cfg.weekStart == 255 {
		cfg.weekStart = defaultWeekStart(cfg.lang)
	}
	cfg.columns = env.columns

	if cfg.help {
		return cfg, nil, nil
	}
	if cfg.syncRTC && len(args) != 1 {
		return cfg, nil, failf(errSyncAlone, "", "")
	}
	if profile == ProfileDate && formatOption == "" {
		cfg.format = "%a %b %e %H:%M:%S %Z %Y"
	}
	if len(positional) > 2 {
		return cfg, nil, failf(errTooManyArgs, positional[2], "")
	}

	specs := make([]dateSpec, 0, 2)
	for _, tok := range positional {
		var (
			s   dateSpec
			err *cliError
		)
		if looksLikeShift(tok) {
			s, err = parseShiftToken(tok)
		} else {
			s, err = parseDateToken(tok, cfg)
		}
		if err != nil {
			return cfg, nil, err
		}
		if profile == ProfileCal && (s.kind == specInstant || s.tod.set) {
			return cfg, nil, failf(errUseDate, tok, "")
		}
		s.token = tok
		specs = append(specs, s)
	}
	if len(specs) == 2 && specs[0].kind == specDiff && specs[1].kind == specDiff {
		return cfg, nil, failf(errTwoShifts, positional[1], "")
	}
	if profile == ProfileCal {
		if err := checkCALView(&cfg, specs, viewOption, gridOption); err != nil {
			return cfg, nil, err
		}
	} else if len(specs) == 2 && specs[0].kind != specDiff && specs[1].kind != specDiff {
		return cfg, nil, failf(errFormatTwoDates, specs[1].token, "")
	}
	return cfg, specs, nil
}

func checkCALView(cfg *config, specs []dateSpec, viewOption, gridOption string) *cliError {
	span := len(specs) == 2 && specs[0].kind != specDiff && specs[1].kind != specDiff
	if span {
		if viewOption != "" {
			return failf(errSpanNeedsDates, viewOption, "")
		}
		return nil // grid settings also apply to the two months in the report
	}
	if cfg.view == viewDay && len(specs) == 1 && specs[0].kind == specDate && !specs[0].hasDay {
		return failf(errDayNeedsDate, specs[0].token, "")
	}
	if cfg.view == viewDefault {
		cfg.view = viewDay
		if len(specs) == 1 && specs[0].kind == specDate {
			if !specs[0].hasMonth {
				cfg.view = viewYear
			} else if !specs[0].hasDay {
				cfg.view = viewMonth
			}
		}
	}
	if cfg.view == viewDay && gridOption != "" {
		return failf(errGridNeedsMonth, gridOption, "")
	}
	return nil
}
