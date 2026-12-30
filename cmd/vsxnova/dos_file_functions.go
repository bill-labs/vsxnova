package main

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

func isDOSFileFunction(name string) bool {
	switch name {
	case "FILESIZE", "DISKFREE", "FILEDATE", "FILETIME":
		return true
	}
	return false
}

func (d *dosShell) expandFunction(name, argument string) (string, error) {
	return d.fileView().fileExpansion(name, argument, d.timerValue)
}

func (d dosFileView) fileExpansion(name, argument string, timer func(string) (string, error)) (string, error) {
	var value string
	var err error
	switch name {
	case "FILESIZE", "DISKFREE":
		value, err = d.dosFileMeasure(name, argument)
	case "FILEDATE", "FILETIME":
		value, err = d.dosFileTimestamp(name, argument)
	case "TIMER":
		value, err = timer(argument)
	default:
		return evalDOSFunction(name, argument)
	}
	if err != nil {
		return "", localize.Errorf("@%s: %w", name, err)
	}
	return value, nil
}

func (d dosFileView) dosFileMeasure(name, argument string) (string, error) {
	spec, unit, err := dosMeasureArgument(argument)
	if err != nil {
		return "", err
	}
	if name == "FILESIZE" {
		return d.dosFileSize(spec, unit)
	}
	return d.dosDiskFree(spec, unit)
}

func (d dosFileView) dosFileTimestamp(name, argument string) (string, error) {
	spec, options, _ := cutDOSFunctionArgument(argument)
	spec = unquoteDOSValue(strings.TrimSpace(spec))
	if spec == "" {
		return "", localize.New("Specify a filename or mask")
	}
	field, format, _ := strings.Cut(options, ",")
	field = strings.ToUpper(strings.TrimSpace(field))
	format = strings.ToUpper(strings.TrimSpace(format))
	switch field {
	case "", "W", "A", "C":
	default:
		return "", localize.New("Use W, A or C for the modification, access or creation timestamp")
	}
	layout, err := dosFileTimestampLayout(name, format)
	if err != nil {
		return "", err
	}
	if !dosFileSpecHasLeaf(spec) {
		return "", nil
	}
	entries, err := d.selectFiles(spec, true, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if len(entries) == 0 {
		return "", nil
	}
	info := entries[0].info
	stamp := info.ModTime
	switch field {
	case "A":
		stamp = info.AccessTime
	case "C":
		stamp = info.CreateTime
	}
	if stamp.IsZero() {
		return "", nil
	}
	// These are DOS civil fields, stored in UTC by the shared filesystem.
	stamp = stamp.UTC()
	if name == "FILEDATE" && format == "5" {
		year, week := stamp.ISOWeek()
		weekday := (int(stamp.Weekday())+6)%7 + 1
		return fmt.Sprintf("%04d-W%02d-%d", year, week, weekday), nil
	}
	return stamp.Format(layout), nil
}

func dosFileTimestampLayout(name, format string) (string, error) {
	if name == "FILETIME" {
		switch format {
		case "":
			return "15:04", nil
		case "S":
			return "15:04:05", nil
		default:
			return "", localize.New("Use S to include seconds")
		}
	}
	switch format {
	case "", "0", "1":
		return "01/02/06", nil
	case "2":
		return "02/01/06", nil
	case "3":
		return "06/01/02", nil
	case "4":
		return "2006-01-02", nil
	case "5":
		return "", nil // ISO week dates use the week-year.
	default:
		return "", localize.New("Use a date format from 0 to 5")
	}
}

// The unit follows an unquoted comma. Use the decimal DOS reporting scales.
func dosMeasureArgument(argument string) (spec string, unit uint64, err error) {
	spec, scale, quoted := argument, "", false
	for i, ch := range argument {
		if ch == '"' {
			quoted = !quoted
		} else if ch == ',' && !quoted {
			spec, scale = argument[:i], argument[i+1:]
			break
		}
	}
	spec = unquoteDOSValue(strings.TrimSpace(spec))
	switch strings.ToUpper(strings.TrimSpace(scale)) {
	case "", "B":
		return spec, 1, nil
	case "K":
		return spec, 1_000, nil
	case "M":
		return spec, 1_000_000, nil
	case "G":
		return spec, 1_000_000_000, nil
	default:
		return "", 0, localize.New("Use B, K, M or G as the size unit")
	}
}

func (d dosFileView) dosFileSize(spec string, unit uint64) (string, error) {
	if spec == "" {
		return "", localize.New("Specify a filename or mask")
	}
	entries, err := d.selectFiles(spec, true, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var bytes uint64
	found := false
	for _, entry := range entries {
		if entry.info.Type&diskfs.TypeRegular == 0 {
			continue
		}
		found = true
		size := entry.info.Size
		if size > sn.MaxUint64-bytes {
			return "", localize.New("Total file size exceeds 64 bits")
		}
		bytes += size
	}
	if !found {
		return "-1", nil
	}
	// A partial unit still requires a full unit of space.
	units := bytes / unit
	if bytes%unit != 0 {
		units++
	}
	return strconv.FormatUint(units, 10), nil
}

func (d dosFileView) dosDiskFree(spec string, unit uint64) (string, error) {
	if len(spec) == 1 && dosIdentifierStart(spec[0]) && spec[0] != '_' {
		spec += ":"
	}
	drive, _, err := d.resolve(spec)
	if err != nil {
		return "", err
	}
	bytes, err := d.files.FreeBytes(d.ctx, drive)
	if err != nil {
		return "", err
	}
	return strconv.FormatUint(bytes/unit, 10), nil
}
