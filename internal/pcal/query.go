// SPDX-License-Identifier: GPL-3.0-or-later

package pcal

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"go.one-one.info/calendar"
	"go.one-one.info/calendar/almanac"
	"go.one-one.info/calendar/i18n"
	"go.one-one.info/clock/timezone"
)

// specKind identifies what one argument denoted.
type specKind int

const (
	specNone specKind = iota
	specDate
	specDays
	specEaster
	specDiff
	// specInstant is a Unix timestamp, whose instant is independent of the display zone.
	specInstant
)

// dateSpec is a parsed-but-not-yet-resolved argument. token keeps the text
// the user actually typed so a later validation failure can quote it back;
// without it the program can only say that something was wrong, which is
// what the reference did.
type dateSpec struct {
	kind  specKind
	token string

	system calendar.System
	era    calendar.Era

	hasYear, hasMonth, hasDay bool
	year                      int64
	month, day                uint8

	days int64

	// tod is the optional time of day in a DATE operand.
	tod timeOfDay

	unixSec int64

	diffSub                         bool
	diffDays, diffMonths, diffYears int64
}

type calendarViewMode int

const (
	// viewDefault lets the precision of the date choose the view: a year
	// draws the year grid, a year+month the month grid, a full date the
	// day card. The explicit views below override that.
	viewDefault calendarViewMode = iota
	viewDay
	viewMonth
	viewThreeMonth
	// viewMonthRange draws a run of consecutive months around the requested month.
	viewMonthRange
	viewYear
)

// config is everything the command line settles before any date is
// resolved: which language to speak, whose holidays to show, which
// calendar the input is written in and which one to display, and how to
// draw the grid.
type config struct {
	lang i18n.Locale

	tradition almanac.Tradition

	inSystem calendar.System
	asSystem calendar.System
	asSet    bool

	view      calendarViewMode
	weekStart uint8
	details   dayDetails
	observer  *Observer
	dayZone   *time.Location

	// vertical is --vertical: weekdays as rows and weeks as columns, the
	// layout this program used to draw by default.
	vertical bool

	// columns is the width of the destination when the runtime knows it;
	// multi-month views and the day card lay themselves out to it.
	columns int

	// weekNumbers labels each week with its ISO number. dayOfYear
	// uses ordinal day numbers instead of the day of the month.
	weekNumbers bool
	dayOfYear   bool

	// Month offsets are only used by viewMonthRange.
	monthsBefore, monthsAfter int

	format                 string // DATE's strftime layout
	help, readRTC, syncRTC bool

	utc     bool
	zoneLoc *time.Location
	zoneSet bool
}

// envDefaults supplies defaults before command-line options are read.
type envDefaults struct {
	lang    i18n.Locale
	columns int // the destination's width, 0 when unknown

	// zones and localZone are supplied by the assembly. A library query must
	// not reach for the host zone database or the process-global local zone.
	zones     timezone.Zones
	localZone *time.Location
	observer  *Observer
}

func validYear(y int64) bool  { return y > 0 && y <= 100000 }
func validMonth(m uint8) bool { return m >= 1 && m <= 12 }

// eastersIn returns the Easters falling in civil year y, using the
// paschalion of the configured tradition: the Western computus or the
// Alexandrian one. Which it was is not left implicit -- validateDateSpec
// refuses to guess when the tradition does not name one.
func eastersIn(cfg config, c calendar.System, e calendar.Era, y int64) []calendar.Date {
	if cfg.tradition == almanac.TraditionWestern {
		return almanac.WesternEastersIn(c, e, y)
	}
	// Both Orthodox traditions land here: the New Calendarist churches
	// re-keyed the fixed feasts and left the paschalion alone, so their
	// Easter is the Alexandrian one to the day.
	return almanac.OrthodoxEastersIn(c, e, y)
}

// namesAPaschalion reports whether a tradition settles which Easter to
// compute. "both" and "none" do not.
func namesAPaschalion(t almanac.Tradition) bool {
	switch t {
	case almanac.TraditionWestern, almanac.TraditionOrthodox,
		almanac.TraditionOrthodoxRevised:
		return true
	}
	return false
}

// validateDateSpec reports the first thing wrong with a spec, or nil.
//
// Two checks, and the second is the one that is easy to forget: what the
// token says has to be well formed, and the date it finally denotes has to
// be one this program can render.
func validateDateSpec(cfg config, s dateSpec) *cliError {
	if err := validateSpecFields(cfg, s); err != nil {
		return err
	}
	switch s.kind {
	case specNone, specDiff, specInstant:
		return nil
	}
	// The rendered date is not the token. A day count is read in whichever
	// calendar it was given -- and the top of the accepted count is year
	// 100000 Gregorian but year 100001 of the Revised Julian -- and --as
	// then re-expresses whatever came out in a third calendar, which moves
	// the year again. Both ends of the range are reachable this way, and
	// every renderer re-makes its date with MustNew, so a year past MaxYear
	// was not a wrong answer but a panic. A date token cannot get there: it
	// states its year and validateSpecFields checks it.
	//
	// Both dates have to be nameable, not just the last one: rendering
	// re-makes the date in the calendar the spec was read in and then
	// converts, so a count that lands past MaxYear in the Revised Julian
	// panics on the way even when --as would have brought it back inside
	// the range. And what gets re-made is the view's anchor rather than
	// the date itself -- the year view starts at 1 January, which converts
	// into a different year than the date does, and at the edge of the
	// range that difference is the whole bug.
	resolved := toCalDateSpec(cfg, s)
	if !validYear(resolved.year) {
		return failf(errYearRange, s.token, "")
	}
	m, d := viewAnchor(cfg, resolved)
	anchor := adjustSystem(cfg, calendar.MustNew(resolved.system, resolved.era, resolved.year, m, d))
	if !validYear(anchor.Year()) {
		return failf(errYearRange, s.token, "")
	}
	if cfg.view == viewYear {
		anchor = calendar.MustNew(anchor.System(), anchor.Era(), anchor.Year(), 1, 1)
	}
	// The anchor is where the view starts, not everything it draws. A view
	// that walks whole months from there can walk off the end of the range,
	// and the walk is what panics: `pcal -t 100000-12-31` anchored on a
	// December that exists and then asked almanac.Grid to lay out the
	// January after it, which is year 100001. Checking the anchor alone
	// said nothing about that.
	before, after := viewReach(cfg)
	first, err := anchor.AddMonthsChecked(-int64(before))
	if err != nil {
		return failf(errYearRange, s.token, "")
	}
	last, err := anchor.AddMonthsChecked(int64(after))
	if err != nil {
		return failf(errYearRange, s.token, "")
	}
	for _, d := range [2]calendar.Date{first, last} {
		if !validYear(d.Year()) {
			return failf(errYearRange, s.token, "")
		}
	}
	return nil
}

// viewReach returns how many whole months the current view draws before
// and after the month its anchor sits in.
//
// It is the second half of viewAnchor and lives beside it for the same
// reason: renderCalendarQuery walks exactly this far and validateDateSpec
// checks exactly this far, from one statement of the rule. Add a view and
// add it here too, or its far edge is unchecked and the panic is in
// whichever copy of the rule forgot.
func viewReach(cfg config) (before, after int) {
	switch cfg.view {
	case viewThreeMonth:
		return 1, 1
	case viewMonthRange:
		return cfg.monthsBefore, cfg.monthsAfter
	case viewYear:
		// The year view anchors at 1 January and draws through December.
		return 0, 11
	}
	return 0, 0
}

// viewAnchor returns the month and day the current view builds its date
// from: the day view names the day it was given, and every wider view
// starts at the first of something.
//
// It is a function because two callers need the same answer and must not
// each have their own. renderCalendarQuery makes this date; validateDateSpec
// checks that it can be made. A second copy of the rule would be a second
// answer to which date is about to be built, and the one that panics is the
// one the copy forgot.
func viewAnchor(cfg config, spec dateSpec) (month, day uint8) {
	month, day = 1, 1
	switch cfg.view {
	case viewYear:
	case viewMonth, viewThreeMonth, viewMonthRange:
		if spec.hasMonth {
			month = spec.month
		}
	default:
		if spec.hasMonth {
			month = spec.month
			if spec.hasDay {
				day = spec.day
			}
		}
	}
	return month, day
}

// validateSpecFields reports the first thing wrong with what the token
// itself said, or nil.
func validateSpecFields(cfg config, s dateSpec) *cliError {
	switch s.kind {
	case specNone, specDiff:
		return nil
	case specDate:
		if !validYear(s.year) {
			return failf(errYearRange, s.token, "")
		}
		if s.hasMonth && !validMonth(s.month) {
			return failf(errBadDate, s.token, "")
		}
		if s.hasDay {
			if _, err := calendar.New(s.system, s.era, s.year, s.month, s.day); err != nil {
				return failf(errBadDate, s.token, "")
			}
		}
		return nil
	case specDays:
		if s.days < 0 || s.days > 36524250 {
			return failf(errDayRange, s.token, "")
		}
		return nil
	case specEaster:
		if !validYear(s.year) {
			return failf(errYearRange, s.token, "")
		}
		// "both" and "none" name no paschalion. Silently picking one
		// would hide exactly the choice the user asked pcal to make.
		if !namesAPaschalion(cfg.tradition) {
			return failf(errEasterAmbiguous, s.token, "")
		}
		// A civil year does not always contain an Easter. Far from the
		// epoch the paschalion drifts against the displayed calendar, so
		// a year can hold two Easters or none; saying so beats inventing
		// a neighbouring year's date, which is what the reference does.
		if len(eastersIn(cfg, s.system, s.era, s.year)) == 0 {
			return failf(errNoEaster, s.token, "")
		}
		return nil
	}
	return nil
}

// specToDate resolves any concrete (non-None, non-Diff) spec to a date. A
// date missing its month or day is anchored at the first of the month or
// the first of the year, matching how such a date is already displayed.
func specToDate(cfg config, s dateSpec) calendar.Date {
	switch s.kind {
	case specDate:
		m, d := s.month, s.day
		if !s.hasMonth {
			m = 1
		}
		if !s.hasDay {
			d = 1
		}
		return calendar.MustNew(s.system, s.era, s.year, m, d)
	case specDays:
		n := s.days
		if s.era == calendar.BeforeChrist {
			n = -n
		}
		return calendar.RataDie(n).In(s.system)
	case specEaster:
		return easterInYear(cfg, s.system, s.era, s.year)
	}
	panic("specToDate: spec has no concrete date")
}

// easterInYear resolves an easter: token. Normally a year holds exactly
// one Easter; where the paschalion has drifted far enough for a civil
// year to hold two, the later one is chosen. A year with none is rejected
// earlier, by validateDateSpec.
func easterInYear(cfg config, c calendar.System, e calendar.Era, y int64) calendar.Date {
	all := eastersIn(cfg, c, e, y)
	return all[len(all)-1]
}

func simpleToCalDateSpec(d calendar.Date) dateSpec {
	return dateSpec{kind: specDate, system: d.System(), era: d.Era(),
		hasYear: true, hasMonth: true, hasDay: true,
		year: d.Year(), month: d.Month(), day: d.Day()}
}

func toCalDateSpec(cfg config, s dateSpec) dateSpec {
	if s.kind == specDate {
		return s
	}
	// The token and its time of day survive the rewrite. Both are things
	// the user typed: one is quoted back by a later diagnostic, and the
	// other is displayed -- `pcal day:739790T14:30` names a time of day
	// just as plainly as a dated token does.
	out := simpleToCalDateSpec(specToDate(cfg, s))
	out.token, out.tod = s.token, s.tod
	return out
}

// normalizeSpecs resolves every instant token to the date and time of day
// it names, in the zone this run displays.
//
// It runs before validation, not during rendering, because an instant is
// the one spec whose year is not in the token: @31536000000000 is a
// perfectly well-formed argument naming a year no calendar here can
// express, and the refusal has to happen where every other out-of-range
// refusal happens rather than as a panic three layers down.
// applyDiff adds (or subtracts) a years/months/days offset to base.
// Months and years are applied first, carrying into the year as needed,
// and days last via the linear day count, so a day offset can roll over a
// boundary the coarser fields did not reach.
func applyDiff(base calendar.Date, sub bool, days, months, years int64) calendar.Date {
	if sub {
		days, months, years = -days, -months, -years
	}
	result, err := base.AddDiffChecked(years, months, days)
	if err != nil {
		return calendar.Date{}
	}
	return result
}

// todaySpec builds today from the current instant.
func todaySpec(now time.Time) dateSpec {
	year := int64(now.Year())
	era := calendar.AnnoDomini
	if year <= 0 {
		era, year = calendar.BeforeChrist, 1-year
	}
	today := calendar.MustNew(calendar.Gregorian, era, year,
		uint8(now.Month()), uint8(now.Day()))
	days := int64(today.RataDie())
	return dateSpec{kind: specDays, system: calendar.Gregorian, era: calendar.AnnoDomini, days: days}
}

// adjustSystem re-expresses d in the calendar --as asked for, if any.
func adjustSystem(cfg config, d calendar.Date) calendar.Date {
	if !cfg.asSet || cfg.asSystem == d.System() {
		return d
	}
	return d.RataDie().In(cfg.asSystem)
}

// renderCalendarQuery renders a single date in whichever view applies.
func renderCalendarQuery(cfg config, spec dateSpec, today calendar.Date) string {
	// One date, built once: viewAnchor already said which day of the spec
	// each view starts from, and validateDateSpec has checked that this
	// exact date survives the --as conversion.
	anchorMonth, anchorDay := viewAnchor(cfg, spec)
	date := adjustSystem(cfg, calendar.MustNew(spec.system, spec.era, spec.year,
		anchorMonth, anchorDay))

	switch cfg.view {
	case viewMonth:
		return renderMonth(cfg, date)
	case viewThreeMonth:
		return render3Month(cfg, date)
	case viewMonthRange:
		return renderMonthRange(cfg, date)
	case viewYear:
		return renderYear(cfg, date)
	default:
		return renderDay(cfg, date, today)
	}
}

// resolveAndRender turns the parsed arguments into output. Compared with
// the reference's mutual recursion over four parameter shapes, the cases
// here are flat because an argument can no longer be half a date.
func resolveAndRender(cfg config, specs []dateSpec, today dateSpec) string {
	todayDate := specToDate(cfg, today)

	switch len(specs) {
	case 0:
		return renderCalendarQuery(cfg, toCalDateSpec(cfg, today), todayDate)

	case 1:
		if specs[0].kind == specDiff {
			s := specs[0]
			d := applyDiff(todayDate, s.diffSub, s.diffDays, s.diffMonths, s.diffYears)
			return renderCalendarQuery(cfg, simpleToCalDateSpec(d), todayDate)
		}
		return renderCalendarQuery(cfg, toCalDateSpec(cfg, specs[0]), todayDate)

	default:
		p1, p2 := specs[0], specs[1]
		// A shift in either slot applies to the other date, and the
		// result is displayed rather than differenced.
		if p2.kind == specDiff {
			base := specToDate(cfg, toCalDateSpec(cfg, p1))
			d := applyDiff(base, p2.diffSub, p2.diffDays, p2.diffMonths, p2.diffYears)
			return renderCalendarQuery(cfg, simpleToCalDateSpec(d), todayDate)
		}
		if p1.kind == specDiff {
			base := specToDate(cfg, toCalDateSpec(cfg, p2))
			d := applyDiff(base, p1.diffSub, p1.diffDays, p1.diffMonths, p1.diffYears)
			return renderCalendarQuery(cfg, simpleToCalDateSpec(d), todayDate)
		}
		return renderDateDiff(cfg,
			adjustSystem(cfg, specToDate(cfg, toCalDateSpec(cfg, p1))),
			adjustSystem(cfg, specToDate(cfg, toCalDateSpec(cfg, p2))),
			todayDate)
	}
}

func renderQuery(profile Profile, now time.Time, cfg config, specs []dateSpec) (text string, isError bool) {
	cfg.dayZone = cfg.zone(now)
	now = now.In(cfg.dayZone)
	for _, s := range specs {
		if e := validateDateSpec(cfg, s); e != nil {
			return e.message(profile, cfg.lang) + "\n", true
		}
	}
	if profile == ProfileDate {
		out, err := formatQuery(cfg, specs, now)
		if err != nil {
			return err.message(profile, cfg.lang) + "\n", true
		}
		return out, false
	}
	// Validate the computed date before any renderer rebuilds it with
	// MustNew. Shift arithmetic belongs to calendar, including its bounds.
	for i, shift := range specs {
		if shift.kind != specDiff {
			continue
		}
		base := todaySpec(now)
		if len(specs) == 2 {
			base = specs[1-i]
		}
		if base.kind == specDiff {
			continue
		}
		d := applyDiff(specToDate(cfg, toCalDateSpec(cfg, base)), shift.diffSub, shift.diffDays, shift.diffMonths, shift.diffYears)
		if !validYear(d.Year()) {
			return failf(errYearRange, shift.token, "").message(profile, cfg.lang) + "\n", true
		}
		if e := validateDateSpec(cfg, simpleToCalDateSpec(d)); e != nil {
			return e.message(profile, cfg.lang) + "\n", true
		}
	}
	today := todaySpec(now)
	if len(specs) == 0 {
		if err := validateDateSpec(cfg, today); err != nil {
			return err.message(profile, cfg.lang) + "\n", true
		}
	}
	rendered := resolveAndRender(cfg, specs, today)
	// A view lays itself out to the screen as far as it can: months wrap
	// to fewer per row, the day card stacks, sentences wrap. Narrower than
	// its narrowest form, what reached the screen would be every line
	// broken in two, so the view is refused instead (CAL-003 in Fosh).
	if need := widestLine(rendered); cfg.columns > 0 && need > cfg.columns {
		return failf(errTooNarrow, fmt.Sprint(cfg.columns), fmt.Sprint(need)).message(profile, cfg.lang) + "\n", true
	}
	return rendered, false
}

// widestLine counts the characters in the longest output line.
func widestLine(text string) int {
	widest := 0
	for _, line := range strings.Split(text, "\n") {
		widest = max(widest, utf8.RuneCountInString(line))
	}
	return widest
}
