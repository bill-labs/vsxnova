package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

type dosDirectoryFormat struct {
	flags map[string]bool
	cpm   bool
	width int
	sizes dosDirectorySizes
}

type dosDirectorySizes struct {
	fileThreshold, totalThreshold uint64
	suffix                        string
}

func newDOSDirectoryFormat(width int, flags map[string]bool, exact bool, lookup func(string) (string, error)) (dosDirectoryFormat, error) {
	format := dosDirectoryFormat{flags: flags, width: width}
	if exact || flags["B"] {
		return format, nil
	}
	var value string
	if lookup != nil {
		var err error
		value, err = lookup("DIRK")
		if err != nil {
			return format, err
		}
	}
	format.sizes = parseDOSDirectorySizes(value)
	return format, nil
}

func parseDOSDirectorySizes(value string) dosDirectorySizes {
	const kib = 1024
	defaults := dosDirectorySizes{10 * kib, 10 * kib, "K"}
	value = strings.TrimSpace(value)
	if strings.EqualFold(value, "OFF") {
		return dosDirectorySizes{0, kib, "K"}
	}
	split := 0
	for split < len(value) && dosDecimalDigit(value[split]) {
		split++
	}
	threshold, err := strconv.ParseUint(value[:split], 10, 16)
	if err != nil {
		return defaults
	}
	suffix := value[split:]
	if len(suffix) > 2 || strings.IndexFunc(suffix, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z')
	}) >= 0 {
		return defaults
	}
	if suffix == "" {
		suffix = "K"
	}
	totalThreshold := threshold * kib
	if threshold == 0 {
		totalThreshold = kib
	}
	return dosDirectorySizes{threshold * kib, totalThreshold, suffix}
}

func (s dosDirectorySizes) format(language string, size uint64, total bool) string {
	threshold := s.fileThreshold
	if total {
		threshold = s.totalThreshold
	}
	if threshold != 0 && size >= threshold {
		kib := size / 1024
		if size%1024 >= 512 {
			kib++
		}
		return strconv.FormatUint(kib, 10) + s.suffix
	}
	result := strconv.FormatUint(size, 10)
	if total {
		return localize.Format(language, "%s bytes", result)
	}
	return result
}

type dosDirectoryTotals struct {
	files, directories int
	size               uint64
}

func (t *dosDirectoryTotals) add(entries []dosEntry) error {
	for _, entry := range entries {
		if entry.info.IsDir() {
			t.directories++
			continue
		}
		if entry.info.Size > sn.MaxUint64-t.size {
			return localize.New("Total file size exceeds 64 bits")
		}
		t.files++
		t.size += entry.info.Size
	}
	return nil
}

func (f dosDirectoryFormat) summary(view dosFileView, drive int, totals dosDirectoryTotals) (string, error) {
	language := view.language()
	files := localize.Text(language, "files")
	if totals.files == 1 {
		files = localize.Text(language, "file")
	}
	report := localize.Format(language, "%s in %d %s", f.sizes.format(language, totals.size, true), totals.files, files)
	if totals.directories != 0 {
		noun := localize.Text(language, "directories")
		if totals.directories == 1 {
			noun = localize.Text(language, "directory")
		}
		report += localize.Format(language, ", %d %s", totals.directories, noun)
	}
	report += "\r\n"
	free, err := view.files.FreeBytes(view.ctx, drive)
	if errors.Is(err, diskfs.ErrNotSupported) {
		return report, nil
	}
	if err != nil {
		return "", err
	}
	return report + localize.Format(language, "%s free\r\n", f.sizes.format(language, free, true)), nil
}

func directoryListing(view dosFileView, words []string, format dosDirectoryFormat, order dosDirectoryOrder) (string, byte, error) {
	if len(words) == 0 {
		words = []string{""}
	}
	var output strings.Builder
	status := byte(dosSuccess)
	for _, word := range words {
		entries, err := view.selectFiles(word, format.flags["A"], true)
		if format.cpm && errors.Is(err, fs.ErrNotExist) {
			// A user area has no backing directory until its first write.
			err = nil
		}
		if err != nil {
			return "", dosFailure, err
		}
		if format.cpm {
			entries = slices.DeleteFunc(entries, func(entry dosEntry) bool { return entry.info.IsDir() })
		}
		var drive int
		if len(entries) != 0 {
			drive = entries[0].location.drive
		} else {
			var emptyDirectory bool
			if !format.cpm && !format.flags["B"] && !view.ranges.active() && !strings.ContainsAny(word, "*?") {
				// A successful exact lookup yields no entries only for an
				// empty listing or an excluded path.
				resolved, name, err := view.resolve(word)
				if err != nil {
					return "", dosFailure, err
				}
				drive, emptyDirectory = resolved, !view.excludes(dosLocation{resolved, name})
			}
			if !emptyDirectory {
				status = dosFailure
				output.WriteString(localize.Text(view.language(), "File not found") + "\r\n")
				continue
			}
		}
		order.sort(entries)
		output.WriteString(format.entries(view, entries))
		if !format.flags["B"] {
			var totals dosDirectoryTotals
			if err := totals.add(entries); err != nil {
				return "", dosFailure, err
			}
			summary, err := format.summary(view, drive, totals)
			if err != nil {
				return "", dosFailure, err
			}
			output.WriteString(summary)
		}
	}
	return output.String(), status, nil
}

func (f dosDirectoryFormat) entries(view dosFileView, entries []dosEntry) string {
	var output, row strings.Builder
	descriptions := make(map[dosLocation]map[string]string)
	columns := 1
	if f.flags["W"] && !f.flags["B"] {
		columns = max(1, f.width/14)
	}
	for i, entry := range entries {
		name := path.Base(entry.location.name)
		switch {
		case f.flags["B"] && f.flags["S"]:
			row.WriteString(entry.location.String())
		case f.flags["B"]:
			row.WriteString(name)
		case f.flags["W"]:
			if entry.info.IsDir() {
				name = "[" + name + "]"
			}
			fmt.Fprintf(&row, "%-14s", name)
		default:
			f.writeDetails(&row, name, entry.info, view.displayDescription(entry.location, descriptions))
		}
		if (i+1)%columns == 0 || i+1 == len(entries) {
			output.WriteString(strings.TrimRight(row.String(), " "))
			output.WriteString("\r\n")
			row.Reset()
		}
	}
	return output.String()
}

func (f dosDirectoryFormat) writeDetails(row *strings.Builder, name string, info diskfs.Info, description string) {
	size := "<DIR>"
	if !info.IsDir() {
		size = f.sizes.format("", info.Size, false)
	}
	layout, sizeWidth := "2006-01-02 15:04", 9
	if f.width < 40 {
		layout = "06-01-02 15:04"
		sizeWidth = max(1, f.width-14-len(layout))
	}
	fmt.Fprintf(row, "%-12s %*s", name, sizeWidth, size)
	if !info.ModTime.IsZero() {
		f.writeField(row, " ", info.ModTime.UTC().Format(layout))
	}
	if description != "" {
		f.writeField(row, "  ", description)
	}
}

func (f dosDirectoryFormat) writeField(row *strings.Builder, gap, field string) {
	line := row.String()[strings.LastIndexByte(row.String(), '\n')+1:]
	if utf8.RuneCountInString(line)+len(gap)+utf8.RuneCountInString(field) > f.width {
		gap = "\r\n  "
	}
	row.WriteString(gap)
	row.WriteString(field)
}
