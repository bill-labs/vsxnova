package main

import (
	"cmp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

type dosRange[T cmp.Ordered] struct{ low, high T }

func orderedDOSRange[T cmp.Ordered](a, b T) *dosRange[T] {
	return &dosRange[T]{min(a, b), max(a, b)}
}

func (r *dosRange[T]) contains(value T) bool {
	return r == nil || value >= r.low && value <= r.high
}

type dosFileRanges struct {
	size        *dosRange[uint64]
	date, clock *dosRange[int64]
}

func (r dosFileRanges) active() bool { return r.size != nil || r.date != nil || r.clock != nil }

func (r dosFileRanges) matches(info diskfs.Info) bool {
	size := info.Size
	if info.IsDir() {
		size = 0
	}
	if !r.size.contains(size) {
		return false
	}
	if r.date == nil && r.clock == nil {
		return true
	}
	stamp := info.ModTime.UTC()
	return !stamp.IsZero() && r.date.contains(stamp.Unix()) && r.clock.contains(dosClockMinute(stamp))
}

func (d *dosShell) fileRangeCommand(name string, args []string, tail string) msx.TrapDisposition {
	view := d.fileView()
	if strings.Contains(tail, "/[") {
		var err error
		tail, view.ranges, err = splitDOSFileRanges(tail, d.Clock().Time)
		if err != nil {
			return d.commandError(err)
		}
		args, _, err = splitDOSCommand(tail)
		if err != nil {
			return d.commandError(err)
		}
	}
	switch name {
	case "DIR", "DIRB":
		return d.directory(view, name, args)
	case "COPY":
		return d.copyFiles(view, args, tail)
	case "XCOPY":
		return d.copyTree(view, args, true)
	case "MOVE":
		return d.transferFiles(view, args, true)
	default: // DEL and ERASE
		return d.deleteFiles(view, args)
	}
}

// Keep the original quoting and plus signs in the command tail. COPY parses
// its source list after the range options have been removed.
func splitDOSFileRanges(tail string, current func() (time.Time, error)) (string, dosFileRanges, error) {
	var options dosFileRanges
	var filtered strings.Builder
	for tail != "" {
		word := strings.TrimLeftFunc(tail, unicode.IsSpace)
		if strings.HasPrefix(word, "/[") {
			body, rest, closed := strings.Cut(word[2:], "]")
			next, _ := utf8.DecodeRuneInString(rest)
			if !closed || body == "" || rest != "" && !unicode.IsSpace(next) {
				return "", options, localize.New("Invalid file range. See HELP RANGES")
			}
			if err := options.parse(body, current); err != nil {
				return "", options, localize.Errorf("/[%s]: %w", body, err)
			}
			filtered.WriteString(tail[:len(tail)-len(word)])
			tail = rest
			continue
		}
		_, rest, err := nextDOSWord(tail)
		if err != nil {
			return "", options, err
		}
		filtered.WriteString(tail[:len(tail)-len(rest)])
		tail = rest
	}
	return filtered.String(), options, nil
}

func (r *dosFileRanges) parse(body string, current func() (time.Time, error)) error {
	low, high, _ := strings.Cut(body[1:], ",")
	low, high = strings.TrimSpace(low), strings.TrimSpace(high)
	kind := strings.ToUpper(body[:1])
	var now time.Time
	var err error
	if (kind == "D" || kind == "T") && (low == "" || high == "" || dosRangeOffset(low) || low[0] == '@') {
		now, err = current()
		if err != nil {
			return err
		}
		now = now.UTC()
	}
	switch kind {
	case "S":
		r.size, err = parseDOSSizeRange(low, high)
	case "D":
		r.date, err = parseDOSDateRange(low, high, now)
	case "T":
		r.clock, err = parseDOSClockRange(low, high, now)
	default:
		err = localize.New("Expected a size, date or time range")
	}
	return err
}

func dosRangeOffset(value string) bool {
	return strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-")
}

func parseDOSSizeRange(low, high string) (*dosRange[uint64], error) {
	first, err := parseDOSRangeSize(low)
	if err != nil {
		return nil, err
	}
	if high == "" {
		return orderedDOSRange(first, uint64(sn.MaxUint64)), nil
	}
	value := high
	if dosRangeOffset(high) {
		value = high[1:]
		if value == "" || dosRangeOffset(value) {
			return nil, localize.New("Invalid size offset")
		}
	}
	last, err := parseDOSRangeSize(value)
	if err != nil {
		return nil, err
	}
	switch high[0] {
	case '+':
		if last > sn.MaxUint64-first {
			return nil, localize.New("Invalid size offset")
		}
		last = first + last
	case '-':
		if last > first {
			return nil, localize.New("Invalid size offset")
		}
		last = first - last
	}
	return orderedDOSRange(first, last), nil
}

func parseDOSRangeSize(text string) (uint64, error) {
	if text == "" {
		return 0, nil
	}
	raw := text
	factor := uint64(1)
	switch text[len(text)-1] {
	case 'k':
		factor = 1000
	case 'K':
		factor = 1 << 10
	case 'm':
		factor = 1000 * 1000
	case 'M':
		factor = 1 << 20
	}
	if factor != 1 {
		text = text[:len(text)-1]
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil || value > sn.MaxUint64/factor {
		return 0, localize.Errorf("Invalid file size %q", raw)
	}
	return value * factor, nil
}

type dosDateLimit struct {
	day   time.Time
	clock time.Time
}

func parseDOSDateLimit(value string, base time.Time) (dosDateLimit, error) {
	date, clock, hasClock := strings.Cut(value, "@")
	limit := dosDateLimit{day: base.Truncate(24 * time.Hour)}
	var err error
	switch {
	case date == "":
	case dosRangeOffset(date):
		days, parseErr := strconv.ParseInt(date, 10, 32)
		if parseErr != nil {
			return limit, localize.Errorf("Invalid date offset %q", date)
		}
		limit.day = limit.day.AddDate(0, 0, int(days))
		if year := limit.day.Year(); year < 1 || year > 9999 {
			return limit, localize.Errorf("Date offset out of range %q", date)
		}
	default:
		limit.day, err = parseDOSTouchDate(strings.ReplaceAll(date, ".", "-"))
		if err != nil {
			return limit, err
		}
	}
	if hasClock {
		if clock == "" {
			return limit, localize.New("Expected a time after @")
		}
		limit.clock, err = parseDOSRangeClock(clock)
	}
	return limit, err
}

func dosSecondOfDay(clock time.Time) int64 {
	return dosClockMinute(clock)*60 + int64(clock.Second())
}

func parseDOSDateRange(low, high string, now time.Time) (*dosRange[int64], error) {
	first, err := parseDOSDateLimit(low, now)
	if err != nil {
		return nil, err
	}
	base := first.day
	if high == "" {
		base = now
	}
	last, err := parseDOSDateLimit(high, base)
	if err != nil {
		return nil, err
	}
	if first.day.After(last.day) || first.day.Equal(last.day) && !first.clock.IsZero() &&
		!last.clock.IsZero() && dosSecondOfDay(first.clock) > dosSecondOfDay(last.clock) {
		first, last = last, first
	}
	end := last.day.Unix() + 24*60*60 - 1
	if !last.clock.IsZero() {
		end = last.day.Unix() + dosSecondOfDay(last.clock)
	}
	return orderedDOSRange(first.day.Unix()+dosSecondOfDay(first.clock), end), nil
}

func dosClockMinute(t time.Time) int64 { return int64(t.Hour()*60 + t.Minute()) }

func parseDOSRangeClock(value string) (time.Time, error) {
	text := strings.ToLower(value)
	period := text[len(text)-1]
	if period == 'a' || period == 'p' {
		text = text[:len(text)-1]
	}
	if !strings.Contains(text, ":") {
		text += ":00"
	}
	clock, err := parseDOSTouchClock(text)
	if err != nil {
		return time.Time{}, err
	}
	if period == 'a' || period == 'p' {
		hour := clock.Hour()
		if hour < 1 || hour > 12 {
			return time.Time{}, localize.Errorf("Invalid 12-hour time %q", value)
		}
		clock = clock.Add(-time.Duration(hour/12) * 12 * time.Hour)
		if period == 'p' {
			clock = clock.Add(12 * time.Hour)
		}
	}
	return clock, nil
}

func parseDOSClockLimit(value string, base int64) (int64, error) {
	if value == "" {
		return base, nil
	}
	if dosRangeOffset(value) {
		minutes, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return 0, localize.Errorf("Invalid time offset %q", value)
		}
		const dayMinutes = 24 * 60
		return ((base+minutes)%dayMinutes + dayMinutes) % dayMinutes, nil
	}
	clock, err := parseDOSRangeClock(value)
	return dosClockMinute(clock), err
}

func parseDOSClockRange(low, high string, now time.Time) (*dosRange[int64], error) {
	if low == "" && high == "" {
		return nil, localize.New("Specify a time of day or an offset in minutes")
	}
	first, err := parseDOSClockLimit(low, dosClockMinute(now))
	if err != nil {
		return nil, err
	}
	base := first
	if high == "" {
		base = dosClockMinute(now)
	}
	last, err := parseDOSClockLimit(high, base)
	if err != nil {
		return nil, err
	}
	return orderedDOSRange(first, last), nil
}
