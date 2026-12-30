// SPDX-License-Identifier: GPL-3.0-or-later

package pcal

import (
	"fmt"
	"strings"

	"go.one-one.info/calendar"
	"go.one-one.info/calendar/almanac"
	"go.one-one.info/calendar/i18n"
	"go.one-one.info/calendar/names"
)

// padCenter center-pads s with spaces to width, biasing any odd leftover
// space to the right, matching Style.hs strPad's recursive
// grow-both-sides-then-one-more-on-the-right behavior.
func padCenter(s string, width int) string {
	n := len([]rune(s))
	if n >= width {
		return s
	}
	total := width - n
	left := total / 2
	right := total - left
	return strings.Repeat(" ", left) + s + strings.Repeat(" ", right)
}

// padRight pads s with spaces on the right to width, leaving it alone if
// it is already that wide.
func padRight(s string, width int) string {
	if n := len([]rune(s)); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

// digitImages is an 8-row x 10-digit dot-matrix font, ported verbatim
// from Calendar.hs's digitImages.
var digitImages = [80]byte{
	124, 198, 206, 214, 230, 198, 124, 0,
	24, 56, 120, 24, 24, 24, 126, 0,
	124, 198, 6, 12, 48, 192, 254, 0,
	124, 198, 6, 60, 6, 198, 124, 0,
	14, 30, 54, 102, 254, 6, 6, 0,
	254, 192, 192, 252, 6, 6, 252, 0,
	124, 198, 192, 252, 198, 198, 124, 0,
	254, 6, 12, 24, 48, 96, 96, 0,
	124, 198, 198, 124, 198, 198, 124, 0,
	124, 198, 198, 126, 6, 198, 124, 0,
}

// bitRow renders the 8 bits of v as a "#"/" " string, MSB first, ported
// from Style.hs bitString.
func bitRow(v byte) string {
	var b [8]byte
	for n := 7; n >= 0; n-- {
		if v&1 != 0 {
			b[n] = '#'
		} else {
			b[n] = ' '
		}
		v >>= 1
	}
	return string(b[:])
}

func digitGlyph(d int) [8]string {
	var rows [8]string
	for r := 0; r < 8; r++ {
		rows[r] = bitRow(digitImages[d*8+r])
	}
	return rows
}

// dayNumberGlyph renders day (1..31) as an 8-row big-digit picture,
// ported from Calendar.hs descOfDate's digitImage (oneDigit/twoDigits).
func dayNumberGlyph(day uint8) [8]string {
	if day < 10 {
		return digitGlyph(int(day))
	}
	d1, d2 := digitGlyph(int(day/10)), digitGlyph(int(day%10))
	var rows [8]string
	for r := 0; r < 8; r++ {
		rows[r] = d1[r] + d2[r]
	}
	return rows
}

const dayColumnWidth = 24

// renderDay renders the single-day three-column view, ported from
// Calendar.hs calDay/dateDescToLists.
func renderDay(cfg config, date, today calendar.Date) string {
	desc := almanac.Describe(date, today, cfg.tradition)
	width := dayColumnWidth
	cols := cfg.columnsOrDefault()
	sideBySide := cols >= 3*(width+1)+1
	if !sideBySide && cols < width+2 {
		// The big digits are 16 columns wide; narrower than that a
		// panel cannot be drawn at all, and wider it can.
		width = max(cols-2, dayGlyphWidth)
	}
	col1, col2, col3 := dayColumns(cfg, desc, width)
	col1, col2, col3 = fitCells(col1, width), fitCells(col2, width), fitCells(col3, width)
	border := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteString("+" + strings.Repeat("-", width))
		}
		b.WriteString("+\n")
		return b.String()
	}
	row := func(b *strings.Builder, columns ...[]string) {
		n := 0
		for _, c := range columns {
			n = max(n, len(c))
		}
		for i := 0; i < n; i++ {
			for _, c := range columns {
				var line string
				if i < len(c) {
					line = c[i]
				}
				b.WriteString("|" + padCenter(line, width))
			}
			b.WriteString("|\n")
		}
	}

	var b strings.Builder
	if sideBySide {
		b.WriteString(border(3))
		row(&b, col1, col2, col3)
		b.WriteString(border(3))
		return b.String()
	}
	// On a narrow terminal the three panels stand one above the other,
	// each in its own box, so that nothing wraps into the next line.
	b.WriteString(border(1))
	for i, col := range [][]string{col1, col2, col3} {
		if i > 0 {
			b.WriteString(border(1))
		}
		row(&b, col)
	}
	b.WriteString(border(1))
	return b.String()
}

// wrapProse breaks the lines of a sentence report wider than the terminal
// at spaces, continuing each with the indent its line began with.
func wrapProse(text string, columns int) string {
	var b strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		body := strings.TrimSuffix(line, "\n")
		if len([]rune(body)) <= columns {
			b.WriteString(line)
			continue
		}
		indent := body[:len(body)-len(strings.TrimLeft(body, " "))]
		for _, part := range wrapToWidth(body, max(columns-len(indent), 1)) {
			b.WriteString(indent + part + "\n")
		}
	}
	return b.String()
}

// fitCells wraps every line wider than a panel, which on a narrow
// terminal a label such as "Григорианский календарь" is.
func fitCells(cells []string, width int) []string {
	var out []string
	for _, line := range cells {
		if len([]rune(line)) <= width {
			out = append(out, line)
			continue
		}
		out = append(out, wrapToWidth(line, width)...)
	}
	return out
}

// dayGlyphWidth is the width of the two big digits of the day card.
const dayGlyphWidth = 16

// wrapToWidth breaks s into lines of at most width columns, at spaces
// where it can and mid-word only when a single word is longer than the
// column. The day view's panels are a fixed 24 columns wide and padCenter
// does not truncate, so a name wider than that would push the box border
// out of line -- which the qualified holiday names ("Рождество Христово
// (правосл.)") are long enough to do.
func wrapToWidth(s string, width int) []string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	cur := ""
	flush := func() {
		if cur != "" {
			lines = append(lines, cur)
			cur = ""
		}
	}
	for _, w := range words {
		for len([]rune(w)) > width {
			flush()
			r := []rune(w)
			lines = append(lines, string(r[:width]))
			w = string(r[width:])
		}
		switch {
		case cur == "":
			cur = w
		case len([]rune(cur))+1+len([]rune(w)) <= width:
			cur += " " + w
		default:
			flush()
			cur = w
		}
	}
	flush()
	return lines
}

func dayColumns(cfg config, desc almanac.Description, width int) (col1, col2, col3 []string) {
	d := desc.Date
	glyph := dayNumberGlyph(d.Day())

	col1 = []string{"", yearLabel(cfg, d), "", names.Month(d.Month(), cfg.lang), ""}
	col1 = append(col1, glyph[:]...)

	countLine, eraLine := dayCountLines(cfg, int64(d.RataDie()))
	col1 = append(col1, names.Weekday(desc.Weekday, cfg.lang))
	col1 = append(col1, "", countLine, eraLine)

	if cfg.details != dayZodiac {
		if sun, moon, available := cfg.astronomyColumns(desc, width); available {
			return col1, sun, moon
		}
	}

	col2 = []string{"", " " + names.CalendarSystem(d.System(), cfg.lang),
		fmt.Sprintf("%s%d", label(cfg.lang, "dayOfYear"), desc.DayOfYear),
		fmt.Sprintf("%s%d", label(cfg.lang, "week"), desc.WeekNumber),
		"", label(cfg.lang, "inOtherCalendars")}
	for _, o := range desc.OtherSystems {
		col2 = append(col2, names.CalendarSystemBare(o.System(), cfg.lang)+":", formatDate(cfg, o))
	}
	col2 = append(col2, "")
	for _, h := range desc.Holidays {
		col2 = append(col2, wrapToWidth(holidayName(cfg, h), width-2)...)
	}

	col3 = []string{"", label(cfg.lang, "chineseYear"), names.ChineseYear(desc.ChineseStem, desc.ChineseBranch, cfg.lang),
		"", label(cfg.lang, "zodiacSign"), names.ZodiacSign(desc.ZodiacSign, cfg.lang), ""}
	col3 = append(col3, relativeDayPhrase(cfg, desc.Today)...)
	return
}

// weeksPerMonthBlock is how many weeks a month block has room for. A month
// reaches into at most six weeks whichever day they start on, and every
// block is drawn that tall so that blocks side by side line up.
const weeksPerMonthBlock = 6

// defaultColumns is the width assumed when the runtime does not know it.
const defaultColumns = 80

// blockGap is the space between month blocks side by side.
const blockGap = 2

// maxBlocksPerRow is how many month blocks a multi-month view puts on one
// line at most: three, or fewer when they do not fit.
const maxBlocksPerRow = 3

// weekdayHeaderWidth is the column the weekday labels of the vertical
// layout occupy: the widest short weekday name in the language. English
// and Italian abbreviate to three letters, Russian, Ukrainian and
// Belarusian to two.
func weekdayHeaderWidth(l i18n.Locale) int {
	w := 0
	for wd := calendar.Monday; wd <= calendar.Sunday; wd++ {
		if n := len([]rune(names.WeekdayShort(wd, l))); n > w {
			w = n
		}
	}
	return w
}

// cellWidth is how many columns one day cell takes: two for a day of the
// month, three for a day of the year, which reaches 366.
func (cfg config) cellWidth() int {
	if cfg.dayOfYear {
		return 3
	}
	return 2
}

// columns is the width the views lay themselves out to.
func (cfg config) columnsOrDefault() int {
	if cfg.columns > 0 {
		return cfg.columns
	}
	return defaultColumns
}

// monthBlockWidth is the full width of one rendered month, so that every
// line of a block is laid out to the same number of columns.
func (cfg config) monthBlockWidth() int {
	if cfg.vertical {
		return weekdayHeaderWidth(cfg.lang) + 1 +
			weeksPerMonthBlock*cfg.cellWidth() + (weeksPerMonthBlock - 1)
	}
	w := 7*cfg.cellWidth() + 6
	if cfg.weekNumbers {
		w += weekNumberWidth + 1
	}
	return w
}

// weekNumberWidth is the column --week-numbers adds in front of each week.
const weekNumberWidth = 2

// monthLayout places a month's days in weeks starting on the selected weekday.
type monthLayout struct {
	date calendar.Date // first day of the month
	lead int           // empty places before day 1 in its week
	days int
}

func layoutMonth(cfg config, date calendar.Date) monthLayout {
	first := calendar.MustNew(date.System(), date.Era(), date.Year(), date.Month(), 1)
	return monthLayout{
		date: first,
		lead: (int(first.Weekday()) - int(cfg.weekStart) + 7) % 7,
		days: int(calendar.MonthDays(date.System(), date.Era(), date.Year(), date.Month())),
	}
}

// at is the day in week w (0-based) at weekday place p (0 is the first
// weekday), or 0 when the month has no day there.
func (l monthLayout) at(w, p int) uint8 {
	d := w*7 + p - l.lead + 1
	if d < 1 || d > l.days {
		return 0
	}
	return uint8(d)
}

// weekday names the weekday at place p.
func (cfg config) weekdayAt(p int) calendar.Weekday {
	return calendar.Weekday((int(cfg.weekStart) + p) % 7)
}

// isoWeek labels a displayed row by its Gregorian Monday, even when
// that Monday falls outside the displayed month.
func (l monthLayout) isoWeek(cfg config, w int) (int, bool) {
	start := w*7 - l.lead
	if start >= l.days {
		return 0, false
	}
	monday := (int(calendar.Monday) - int(cfg.weekStart) + 7) % 7
	d, err := l.date.AddDaysChecked(int64(start + monday))
	if err != nil {
		return 0, false
	}
	_, week := d.RataDie().In(calendar.Gregorian).ISOWeek()
	return int(week), true
}

func (l monthLayout) cellText(cfg config, day uint8) string {
	if day == 0 {
		return strings.Repeat(" ", cfg.cellWidth())
	}
	return dayCellText(cfg, l.date, day)
}

// weekdayLabel is a weekday's heading in the horizontal layout, cut to
// the width of a day cell ("Su Mo Tu").
func (cfg config) weekdayLabel(wd calendar.Weekday) string {
	r := []rune(names.WeekdayShort(wd, cfg.lang))
	if len(r) > cfg.cellWidth() {
		r = r[:cfg.cellWidth()]
	}
	return fmt.Sprintf("%*s", cfg.cellWidth(), string(r))
}

// monthTitle is the heading of one block: the month, and its year when
// the block is not under a year heading.
func monthTitle(cfg config, date calendar.Date, showYear bool) string {
	title := names.Month(date.Month(), cfg.lang)
	if showYear {
		title += " " + yearLabel(cfg, date)
	}
	return title
}

// renderMonthBlock renders one month as a block of lines all
// monthBlockWidth wide: the title, then the weeks as rows under a row of
// weekday names, or with --vertical the weekdays as rows
// and the weeks as columns.
func renderMonthBlock(cfg config, date calendar.Date, showYear bool) []string {
	width := cfg.monthBlockWidth()
	l := layoutMonth(cfg, date)
	lines := []string{padCenter(monthTitle(cfg, date, showYear), width)}
	if cfg.vertical {
		return append(lines, verticalRows(cfg, l)...)
	}

	prefix := ""
	if cfg.weekNumbers {
		prefix = strings.Repeat(" ", weekNumberWidth+1)
	}
	header := make([]string, 7)
	for p := range header {
		header[p] = cfg.weekdayLabel(cfg.weekdayAt(p))
	}
	lines = append(lines, prefix+strings.Join(header, " "))
	for w := 0; w < weeksPerMonthBlock; w++ {
		cells := make([]string, 7)
		for p := range cells {
			cells[p] = l.cellText(cfg, l.at(w, p))
		}
		row := strings.Join(cells, " ")
		if cfg.weekNumbers {
			number := strings.Repeat(" ", weekNumberWidth)
			if week, ok := l.isoWeek(cfg, w); ok {
				number = fmt.Sprintf("%*d", weekNumberWidth, week)
			}
			row = number + " " + row
		}
		lines = append(lines, row)
	}
	return lines
}

// verticalRows is the --vertical grid: one row per weekday, one column
// per week, with week numbers as a row across the top.
func verticalRows(cfg config, l monthLayout) []string {
	headerWidth := weekdayHeaderWidth(cfg.lang)
	var lines []string
	if cfg.weekNumbers {
		cells := make([]string, weeksPerMonthBlock)
		for w := range cells {
			cells[w] = strings.Repeat(" ", cfg.cellWidth())
			if week, ok := l.isoWeek(cfg, w); ok {
				cells[w] = fmt.Sprintf("%*d", cfg.cellWidth(), week)
			}
		}
		lines = append(lines, strings.Repeat(" ", headerWidth)+" "+strings.Join(cells, " "))
	}
	for p := 0; p < 7; p++ {
		wd := cfg.weekdayAt(p)
		header := padRight(names.WeekdayShort(wd, cfg.lang), headerWidth)
		cells := make([]string, weeksPerMonthBlock)
		for w := range cells {
			cells[w] = l.cellText(cfg, l.at(w, p))
		}
		lines = append(lines, header+" "+strings.Join(cells, " "))
	}
	return lines
}

// dayCellText renders the day of the month or the ordinal day of the year.
func dayCellText(cfg config, month calendar.Date, day uint8) string {
	n := int64(day)
	if cfg.dayOfYear {
		n = calendar.MustNew(month.System(), month.Era(), month.Year(),
			month.Month(), day).DayOfYear()
	}
	return fmt.Sprintf("%*d", cfg.cellWidth(), n)
}

// blocksPerRow is how many blocks of width w fit the width the views lay
// themselves out to, from one to maxBlocksPerRow.
func (cfg config) blocksPerRow(w int) int {
	n := (cfg.columnsOrDefault() + blockGap) / (w + blockGap)
	return max(1, min(n, maxBlocksPerRow))
}

// joinSideBySide joins equal-length line-lists by concatenating
// corresponding lines blockGap apart.
func joinSideBySide(blocks ...[]string) []string {
	n := len(blocks[0])
	out := make([]string, n)
	gap := strings.Repeat(" ", blockGap)
	for i := 0; i < n; i++ {
		parts := make([]string, len(blocks))
		for b, block := range blocks {
			parts[b] = block[i]
		}
		out[i] = strings.Join(parts, gap)
	}
	return out
}

// layBlocks puts blocks side by side as many to a row as fit, rows
// separated by a blank line.
func layBlocks(cfg config, blocks [][]string) []string {
	per := cfg.blocksPerRow(cfg.monthBlockWidth())
	var out []string
	for row := 0; row < len(blocks); row += per {
		if row > 0 {
			out = append(out, "")
		}
		// A row's blocks are six weeks tall so that they line up; the
		// weeks none of them reached are not drawn.
		out = append(out, trimEmptyTail(joinSideBySide(blocks[row:min(row+per, len(blocks))]...))...)
	}
	return out
}

// joinLines ends every line, without the spaces that pad a block to its
// width at the end of a line: they are invisible on a terminal and only
// noise in a file or a pipe.
func joinLines(lines []string) string {
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(strings.TrimRight(line, " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// trimEmptyTail drops the blank weeks a lone block was padded with.
func trimEmptyTail(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// renderMonth renders a single month with its year.
func renderMonth(cfg config, date calendar.Date) string {
	return joinLines(trimEmptyTail(renderMonthBlock(cfg, date, true)))
}

// render3Month renders the previous, current and next month.
func render3Month(cfg config, date calendar.Date) string {
	prev := renderMonthBlock(cfg, date.PrevMonth(), true)
	cur := renderMonthBlock(cfg, date, true)
	next := renderMonthBlock(cfg, date.NextMonth(), true)
	return joinLines(trimEmptyTail(layBlocks(cfg, [][]string{prev, cur, next})))
}

// renderMonthRange renders a run of consecutive months, as many to a row as fit.
//
// Every block carries its own year, which the year view's blocks do not:
// a range is free to cross a year boundary, and a December sitting next
// to a January with one heading above them both would name the wrong year
// for one of them.
func renderMonthRange(cfg config, date calendar.Date) string {
	first := date
	for i := 0; i < cfg.monthsBefore; i++ {
		first = first.PrevMonth()
	}
	total := cfg.monthsBefore + 1 + cfg.monthsAfter
	blocks := make([][]string, 0, total)
	m := first
	for i := 0; i < total; i++ {
		blocks = append(blocks, renderMonthBlock(cfg, m, true))
		if i+1 < total {
			m = m.NextMonth()
		}
	}
	return joinLines(trimEmptyTail(layBlocks(cfg, blocks)))
}

// renderYear renders a full year under one heading, its months as many
// to a row as fit.
func renderYear(cfg config, date calendar.Date) string {
	months := make([][]string, 12)
	for m := uint8(1); m <= 12; m++ {
		md := calendar.MustNew(date.System(), date.Era(), date.Year(), m, 1)
		months[m-1] = renderMonthBlock(cfg, md, false)
	}
	w := cfg.monthBlockWidth()
	per := cfg.blocksPerRow(w)
	lines := []string{padCenter(yearLabel(cfg, date), per*w+(per-1)*blockGap), ""}
	lines = append(lines, layBlocks(cfg, months)...)
	return joinLines(trimEmptyTail(lines))
}

// renderDateDiff renders the two-date difference report, ported from
// Calendar.hs calDateDiff.
func renderDateDiff(cfg config, date1, date2, today calendar.Date) string {
	r := date1.Diff(date2)
	later, earlier := r.Later, r.Earlier

	var b strings.Builder
	if date1.System() != r.System {
		b.WriteString(formatSystemConversion(cfg, date1, date1.RataDie().In(r.System)))
		b.WriteString("\n\n")
	}
	if date2.System() != r.System {
		b.WriteString(formatSystemConversion(cfg, date2, date2.RataDie().In(r.System)))
		b.WriteString("\n\n")
	}

	if later == earlier {
		b.WriteString(messages.T(cfg.lang, "pcal.diff.sameDate") + formatDateWithWeekday(cfg, later) + "\n")
	} else {
		b.WriteString(messages.T(cfg.lang, "pcal.diff.from") + formatDateWithWeekday(cfg, earlier) +
			messages.T(cfg.lang, "pcal.diff.until") + formatDateWithWeekday(cfg, later) + "\n")
		diff := differenceStrings(cfg, r.Years, r.Months, r.Days, r.TotalDays)
		b.WriteString(elapsedSentence(cfg, today.RataDie() < later.RataDie(), r.TotalDays, diff) + "\n")
	}
	prose := wrapProse(b.String(), cfg.columnsOrDefault())
	b.Reset()
	b.WriteString(prose)
	b.WriteByte('\n')

	if later.Year() == earlier.Year() && later.Era() == earlier.Era() && later.Month() == earlier.Month() {
		b.WriteString(renderMonth(cfg, later))
	} else {
		earlierBlock := renderMonthBlock(cfg, earlier, true)
		laterBlock := renderMonthBlock(cfg, later, true)
		b.WriteString(joinLines(trimEmptyTail(layBlocks(cfg, [][]string{earlierBlock, laterBlock}))))
	}
	// Calendar.hs calDateDiff closes the whole report with one more newline
	// (`... ++ cal ++ "\n"`), leaving a blank line after the month blocks.
	b.WriteByte('\n')
	return b.String()
}
