// SPDX-License-Identifier: GPL-3.0-or-later

package pcal

import (
	"strings"
	"time"

	"go.one-one.info/calendar"
	"go.one-one.info/calendar/civil"
	"go.one-one.info/calendar/timescale"
	"go.one-one.info/clock/timezone"
	sn "go.one-one.info/sn-go"
)

// This file is pcal's other half: the one that answers `date` rather than
// `cal`. Everything here exists so that the same argument -- a date, a
// shift, an instant -- can be printed as a line of text instead of drawn
// as a grid.
//
// The split is deliberately narrow. Nothing here decides *which* date the
// command line named; that is parse.go and query.go, unchanged. What is
// added is a time of day on top of a date, a zone to express it in, and
// one output mode that replaces the views. `pcal 2026-06-23` and
// `pcal 2026-06-23 +%A` name the same day and differ only in what comes
// out, which is the property that made it worth having both programs in
// one.
//
// The formatting itself is not implemented here either: calendar/civil
// already carries a C-locale strftime, and this file's job is to hand it
// the right instant. Formatted timestamps use the fixed C locale.

// timeOfDay is the time half of a date token: 14:30, 14:30:45.5,
// 14:30:45+03:00. Absence is a flag rather than a zero value, because
// midnight is a time somebody may have typed on purpose.
type timeOfDay struct {
	set                  bool
	hour, minute, second uint8
	nanos                uint32

	// A zone written into the token is not the run's display zone:
	// `DATE 2026-06-23T14:30+05:00 -Iseconds` names an instant in one zone
	// and prints it in another, and getting that wrong would silently
	// relabel the instant instead of moving it.
	// zone is what the token named, when it named one, and nothing when it
	// did not. It is a *time.Location rather than a count of seconds
	// because that is what clock/timezone returns and what Go needs to do
	// the conversion; keeping the offset separately would be a second
	// spelling of the same fact.
	zone *time.Location
}

// cutTimeOfDay splits a date token at the separator between its date and
// its time. ISO 8601 writes 'T'; a space is taken too, because a shell
// quotes it into one argument anyway and `-d "2026-06-23 14:30"` is how
// the string usually arrives from a script.
// The separator only counts between two digits. That is not cosmetic:
// the prefix "easter:" contains a 't', and a scan that took any 't' would
// read easter:2026 as the date "eas" at the time "er:2026".
func cutTimeOfDay(s string) (date, tod string, ok bool) {
	for i := 1; i+1 < len(s); i++ {
		switch s[i] {
		case 'T', 't', ' ':
		default:
			continue
		}
		if !isASCIIDigit(s[i-1]) || !isASCIIDigit(s[i+1]) {
			continue
		}
		return s[:i], s[i+1:], true
	}
	return s, "", false
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

// parseTimeOfDay reads hh, hh:mm, hh:mm:ss or hh:mm:ss.fff, with an
// optional zone designator. tok is the whole argument, quoted back in any
// diagnostic: what the user has to fix is the argument, not the tail of it
// this function happens to be looking at.
func parseTimeOfDay(tok, s string) (timeOfDay, *cliError) {
	var t timeOfDay
	if s == "" {
		return t, failf(errBadTime, tok, "")
	}
	// The zone comes off first: its sign would otherwise look like part
	// of the number in front of it. What counts as one is timezone.Offset's
	// to say, so the spellings a token accepts and the spellings --tz
	// accepts are the same spellings, read by the same code.
	for i := 1; i < len(s); i++ {
		if c := s[i]; c == 'Z' || c == 'z' || c == '+' || c == '-' {
			loc, ok := timezone.Offset(s[i:])
			if !ok {
				return t, failf(errBadZone, tok, s[i:])
			}
			t.zone = loc
			s = s[:i]
			break
		}
	}

	// The parser retains nine decimal digits in an integer; civil stores
	// units of 100 ns, so
	// what survives to be printed is seven digits. Extra digits are
	// dropped rather than rounded, at both steps, so a printed time never
	// runs ahead of the one that was typed.
	fraction := strings.IndexByte(s, '.')
	if i := fraction; i >= 0 {
		frac := s[i+1:]
		s = s[:i]
		if frac == "" || !digitsOnly(frac) {
			return t, failf(errBadTime, tok, "")
		}
		if len(frac) > 9 {
			frac = frac[:9]
		}
		n := atoi(frac)
		for k := len(frac); k < 9; k++ {
			n *= 10
		}
		t.nanos = uint32(n)
	}

	parts := strings.Split(s, ":")
	if len(parts) > 3 || (fraction >= 0 && len(parts) != 3) {
		return t, failf(errBadTime, tok, "")
	}
	for _, p := range parts {
		if len(p) != 2 || !digitsOnly(p) {
			return t, failf(errBadTime, tok, "")
		}
	}
	fields := [3]uint8{}
	for i, p := range parts {
		fields[i] = uint8(atoi(p))
	}
	t.hour, t.minute, t.second = fields[0], fields[1], fields[2]
	// Only an exact 24:00 denotes end-of-day. A second-60 label must
	// survive parsing and be validated by the calendar's UTC tables.
	if t.hour > 24 || t.minute > 59 || t.second > 60 ||
		(t.hour == 24 && (t.minute != 0 || t.second != 0 || t.nanos != 0)) {
		return t, failf(errBadTime, tok, "")
	}
	t.set = true
	return t, nil
}

// zoneByName reads --tz.
//
// The three readings it accepts exist for three different reasons: an IANA
// name is what a person knows ("Europe/Moscow"), a fixed offset is what works
// on a machine with no tzdata installed, and "local" names the host's own zone
// so a script can say it meant to use it. Only the first needs a database, and
// clock/timezone is what settles that in the right order -- the offset first,
// because an offset spelling is never an IANA name and trying it first can
// shadow nothing.
//
// "universal" and "system" are pcal's own synonyms, taken because date(1) uses
// the first and an operator reaching for the second should not get an error.
// Everything past them is timezone.Resolve's, which is the point: reading a
// zone database is a thing the family's time rule reserves for a producer.
// The library is handed that producer as timezone.Zones, so an embedded caller
// may use host tzdata, a carried database or no named-zone database at all.
func zoneByName(v string, zones timezone.Zones, local *time.Location) (*time.Location, bool) {
	switch strings.ToLower(v) {
	case "universal":
		return time.UTC, true
	case "local", "system":
		if local == nil {
			return nil, false
		}
		return local, true
	}
	loc, err := timezone.Resolve(zones, v)
	if err != nil {
		return nil, false
	}
	return loc, true
}

// zone returns the location this run displays times in.
func (cfg config) zone(base time.Time) *time.Location {
	switch {
	case cfg.utc:
		return time.UTC
	case cfg.zoneSet:
		return cfg.zoneLoc
	}
	return base.Location()
}

// isoLayoutFor maps the operand of -I/--iso-8601 to a strftime layout.
// The offset is %:z rather than %z throughout: ISO 8601 and RFC 3339 both
// write it "+03:00", and a timestamp is only worth printing in a fixed
// format if the format is the one the reader's parser expects.
func isoLayoutFor(spec string) (string, bool) {
	switch strings.ToLower(spec) {
	case "", "date":
		return "%F", true
	case "hours", "hour", "h":
		return "%FT%H%:z", true
	case "minutes", "minute", "m":
		return "%FT%H:%M%:z", true
	case "seconds", "second", "s":
		return "%FT%H:%M:%S%:z", true
	case "ns":
		return "%FT%H:%M:%S%.9f%:z", true
	}
	return "", false
}

// rfc3339LayoutFor is the same set of instants written RFC 3339's way: a
// space where ISO 8601 puts the T, which is what makes the timestamp
// readable to a person while staying machine-readable (RFC 3339 section
// 5.6 allows it explicitly).
func rfc3339LayoutFor(spec string) (string, bool) {
	switch strings.ToLower(spec) {
	case "date":
		return "%F", true
	case "seconds", "second", "s":
		return "%F %H:%M:%S%:z", true
	case "ns":
		return "%F %H:%M:%S%.9f%:z", true
	}
	return "", false
}

// rfcEmailLayout is RFC 5322's date field, the one mail headers carry --
// `date -R`. It is fixed English by specification, which is exactly what
// civil.Format writes: this is the one place where not translating is the
// correct behaviour rather than a limitation.
const rfcEmailLayout = "%a, %d %b %Y %H:%M:%S %z"

// astronomicalYear is the signed year Go's time.Date counts in: 1 BC is
// year 0, 2 BC is year -1. The calendar library numbers eras separately,
// so the two have to be converted rather than assumed equal.
func astronomicalYear(d calendar.Date) int {
	if d.Era() == calendar.BeforeChrist {
		return int(1 - d.Year())
	}
	return int(d.Year())
}

// localReading keeps user fields in our structure. time.Date is only the
// explicit time.Location rule lookup; it never receives second 60 or 24:00.
func localReading(d calendar.Date, t timeOfDay, loc *time.Location) (civil.Time, *cliError) {
	if t.hour == 24 {
		var err error
		d, err = d.AddDaysChecked(1)
		if err != nil {
			return civil.Time{}, failf(errYearRange, "", "")
		}
		t.hour = 0
	}
	g := d.RataDie().In(calendar.Gregorian)
	source := loc
	if t.zone != nil {
		source = t.zone
	}
	second := t.second
	if second == 60 {
		second = 59
	}
	probe := time.Date(astronomicalYear(g), time.Month(g.Month()), int(g.Day()), int(t.hour), int(t.minute), int(second), int(t.nanos), source)
	// Reject a missing local label rather than accepting time.Date's change.
	if probe.Year() != astronomicalYear(g) || int(probe.Month()) != int(g.Month()) || probe.Day() != int(g.Day()) || probe.Hour() != int(t.hour) || probe.Minute() != int(t.minute) || probe.Second() != int(second) {
		return civil.Time{}, failf(errBadTime, "", "")
	}
	name, offset := probe.Zone()
	c := civil.Time{Date: d, Hours: t.hour, Minutes: t.minute, Seconds: t.second, Dus: t.nanos / 100, Scale: civil.ScaleUTCNamed(int32(offset), name)}
	ticks, err := c.Ticks()
	if err != nil {
		// Date-only formatting has always covered a wider range than adtime.
		// Outside that scalar range there are no tabulated insertions; retain
		// the existing ordinary-field timezone adapter, never for second 60.
		nominal := (int64(g.RataDie())-1)*86400 + int64(t.hour)*3600 + int64(t.minute)*60 + int64(second) - int64(offset)
		if t.second != 60 && (nominal < sn.MinInt64/int64(timescale.TicksPerSecond) || nominal > sn.MaxInt64/int64(timescale.TicksPerSecond)) {
			wide, err := civil.FromTime(probe.In(loc))
			if err == nil {
				return wide, nil
			}
		}
		return civil.Time{}, failf(errBadTime, "", "")
	}
	shown, err := civil.InLocation(ticks, loc)
	if err != nil {
		return civil.Time{}, failf(errYearRange, "", "")
	}
	return shown, nil
}

// civilAt expresses a Go instant as a civil.Time in the calendar sys,
// carrying whatever zone name and offset loc reported for it.
func civilAt(t time.Time, sys calendar.System) (civil.Time, bool) {
	c, err := civil.FromTime(t)
	if err != nil {
		// The only failure FromTime has is a year this calendar cannot
		// express, which is the same refusal every other path gives for
		// the same reason.
		return civil.Time{}, false
	}
	if c.Date.System() != sys {
		c.Date = c.Date.RataDie().In(sys)
	}
	return c, true
}

// displaySystem is the calendar a formatted date is written in: whatever
// --as asked for, and otherwise the one the date was already in. It is the
// same rule the grids follow (adjustSystem), said for a value that is not
// a calendar.Date yet.
func displaySystem(cfg config, fallback calendar.System) calendar.System {
	if cfg.asSet {
		return cfg.asSystem
	}
	return fallback
}

// specInstant resolves one concrete spec to the instant it names.
func specInstantOf(cfg config, s dateSpec, loc *time.Location) (civil.Time, *cliError) {
	if s.kind == specInstant {
		c, ok := civilAt(time.Unix(s.unixSec, 0).In(loc), displaySystem(cfg, calendar.Gregorian))
		if !ok {
			return civil.Time{}, failf(errYearRange, s.token, "")
		}
		return c, nil
	}
	d := specToDate(cfg, s)
	c, err := localReading(d, s.tod, loc)
	if err != nil {
		return civil.Time{}, failf(err.code, s.token, "")
	}
	system := displaySystem(cfg, d.System())
	c.Date = c.Date.RataDie().In(system)
	return c, nil
}

// formatInstant settles which instant the whole command line named.
//
// The cases mirror resolveAndRender's, minus the one it has that this
// cannot: two dates name a span, and a span is not an instant. Saying so
// beats printing one of the two and leaving the reader to work out which.
func formatInstant(cfg config, specs []dateSpec, base time.Time) (civil.Time, *cliError) {
	loc := cfg.zone(base)
	now := base.In(loc)
	nowSys := displaySystem(cfg, calendar.Gregorian)

	// A shift moves the day and leaves the time of day where it was --
	// "this time tomorrow", which is what a shift with no time in it
	// means to anyone who types one.
	shift := func(from civil.Time, s dateSpec) (civil.Time, *cliError) {
		d := applyDiff(from.Date, s.diffSub, s.diffDays, s.diffMonths, s.diffYears)
		if !validYear(d.Year()) {
			return civil.Time{}, failf(errYearRange, s.token, "")
		}
		if d == from.Date {
			return from, nil
		}
		result, err := localReading(d, timeOfDay{
			hour: from.Hours, minute: from.Minutes, second: from.Seconds, nanos: from.Dus * 100,
		}, loc)
		if err != nil {
			return civil.Time{}, failf(err.code, s.token, "")
		}
		result.Date = result.Date.RataDie().In(d.System())
		return result, nil
	}

	switch len(specs) {
	case 0:
		c, ok := civilAt(now, nowSys)
		if !ok {
			return civil.Time{}, failf(errYearRange, "", "")
		}
		return c, nil

	case 1:
		if specs[0].kind == specDiff {
			c, ok := civilAt(now, nowSys)
			if !ok {
				return civil.Time{}, failf(errYearRange, specs[0].token, "")
			}
			return shift(c, specs[0])
		}
		return specInstantOf(cfg, specs[0], loc)

	default:
		p1, p2 := specs[0], specs[1]
		if p2.kind == specDiff {
			c, err := specInstantOf(cfg, p1, loc)
			if err != nil {
				return civil.Time{}, err
			}
			return shift(c, p2)
		}
		if p1.kind == specDiff {
			c, err := specInstantOf(cfg, p2, loc)
			if err != nil {
				return civil.Time{}, err
			}
			return shift(c, p1)
		}
		return civil.Time{}, failf(errFormatTwoDates, p2.token, "")
	}
}

// formatQuery is the whole of the date side's output path.
//
// The formatted result uses fixed language conventions: the
// caller asked for a timestamp in a layout they named, and a timestamp
// whose month name changes with LANG is one a script cannot read.
func formatQuery(cfg config, specs []dateSpec, base time.Time) (string, *cliError) {
	c, err := formatInstant(cfg, specs, base)
	if err != nil {
		return "", err
	}
	return c.Format(cfg.format) + "\n", nil
}
