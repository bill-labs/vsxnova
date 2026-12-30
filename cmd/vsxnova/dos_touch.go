package main

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
)

const dosTouchUsage = "TOUCH [/C] [/D[date]] [/T[time]] [/R file] [/F] [/N] [/Q] file [file ...]"

type dosTouchRequest struct {
	specs                         []string
	reference                     string
	date, clock                   time.Time
	keepDate, keepTime            bool
	create, force, preview, quiet bool
}

func parseDOSTouch(args []string) (dosTouchRequest, error) {
	var request dosTouchRequest
	for len(args) != 0 {
		arg := args[0]
		args = args[1:]
		option := strings.ToUpper(arg)
		switch {
		case option == "/C":
			request.create = true
		case option == "/F":
			request.force = true
		case option == "/N":
			request.preview = true
		case option == "/Q":
			request.quiet = true
		case option == "/R":
			if len(args) == 0 || args[0] == "" {
				return request, localize.New("Specify a reference file after /R")
			}
			request.reference, args = args[0], args[1:]
		case dosTouchTimeOption(option, "/D"):
			value := strings.TrimPrefix(arg[2:], ":")
			request.keepDate = value == ""
			request.date = time.Time{}
			if !request.keepDate {
				date, err := parseDOSTouchDate(value)
				if err != nil {
					return request, err
				}
				request.date = date
			}
		case dosTouchTimeOption(option, "/T"):
			value := strings.TrimPrefix(arg[2:], ":")
			request.keepTime = value == ""
			request.clock = time.Time{}
			if !request.keepTime {
				clock, err := parseDOSTouchClock(value)
				if err != nil {
					return request, err
				}
				request.clock = clock
			}
		case arg == "" || len(arg) == 2 && arg[0] == '/':
			return request, errors.New(dosTouchUsage)
		default:
			request.specs = append(request.specs, arg)
		}
	}
	if len(request.specs) == 0 {
		return request, errors.New(dosTouchUsage)
	}
	return request, nil
}

func dosTouchTimeOption(arg, prefix string) bool {
	if !strings.HasPrefix(arg, prefix) {
		return false
	}
	return len(arg) == 2 || arg[2] == ':' || dosDecimalDigit(arg[2])
}

func parseDOSTouchDate(value string) (time.Time, error) {
	text := strings.ReplaceAll(value, "/", "-")
	for _, layout := range []string{"2006-1-2", "1-2-2006", "1-2-06"} {
		date, err := time.Parse(layout, text)
		if err != nil {
			continue
		}
		if layout == "1-2-06" && date.Year() < 1980 {
			date = date.AddDate(100, 0, 0)
		}
		if _, _, err := dos2.FileTimeWords(date); err == nil {
			return date, nil
		}
	}
	return time.Time{}, localize.Errorf("Invalid DOS date %q", value)
}

func parseDOSTouchClock(value string) (time.Time, error) {
	for _, layout := range []string{"15:04:05", "15:04"} {
		if clock, err := time.Parse(layout, value); err == nil {
			return clock, nil
		}
	}
	return time.Time{}, localize.Errorf("Invalid DOS time %q", value)
}

func (r dosTouchRequest) timestamp(base, previous time.Time) (time.Time, error) {
	date, clock := r.date, r.clock
	if date.IsZero() {
		date = base
	}
	if clock.IsZero() {
		clock = base
	}
	if !previous.IsZero() {
		if r.keepDate {
			date = previous.UTC()
		}
		if r.keepTime {
			clock = previous.UTC()
		}
	}
	stamp := time.Date(date.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), clock.Second(), clock.Nanosecond(), time.UTC)
	_, _, err := dos2.FileTimeWords(stamp)
	return stamp, err
}

type dosTouchTarget struct {
	entry  dosEntry
	stamp  time.Time
	create bool
}

func (view dosFileView) touchTargets(request dosTouchRequest, base time.Time) ([]dosTouchTarget, error) {
	if request.reference != "" {
		var err error
		base, err = view.touchReferenceTime(request.reference)
		if err != nil {
			return nil, err
		}
	}
	var targets []dosTouchTarget
	seen := make(map[dosLocation]bool)
	for _, spec := range request.specs {
		entries, err := view.selectFiles(spec, true, false)
		create := request.create && errors.Is(err, fs.ErrNotExist) && !strings.ContainsAny(spec, "*?")
		if create {
			drive, path, err := view.resolve(spec)
			if err != nil {
				return nil, err
			}
			location := dosLocation{drive, path}
			if !view.excludes(location) {
				entries = []dosEntry{{location: location}}
			}
		} else if err != nil {
			return nil, err
		}
		matched := false
		for _, entry := range entries {
			if !create && entry.info.Type&diskfs.TypeRegular == 0 {
				continue
			}
			matched = true
			location := entry.location
			key := (dosLocation{view.files.PhysicalDrive(location.drive), location.name}).folded()
			if seen[key] {
				continue
			}
			seen[key] = true
			if !request.force && entry.info.Attributes&diskfs.AttributeReadOnly != 0 {
				return nil, localize.Errorf("%s: %w", location, fs.ErrPermission)
			}
			stamp, err := request.timestamp(base, entry.info.ModTime)
			if err != nil {
				return nil, localize.Errorf("%s: invalid DOS timestamp: %w", location, err)
			}
			targets = append(targets, dosTouchTarget{entry: entry, stamp: stamp, create: create})
		}
		if !matched {
			return nil, localize.Errorf("%s: %w", spec, fs.ErrNotExist)
		}
	}
	return targets, nil
}

func (d dosFileView) touchReferenceTime(reference string) (time.Time, error) {
	drive, name, err := d.resolve(reference)
	if err != nil {
		return time.Time{}, err
	}
	location := dosLocation{drive, name}
	if d.excludes(location) {
		return time.Time{}, localize.Errorf("%s: %w", location, fs.ErrNotExist)
	}
	info, err := d.files.Stat(d.ctx, drive, name)
	if err != nil {
		return time.Time{}, localize.Errorf("%s: %w", location, err)
	}
	if info.ModTime.IsZero() {
		return time.Time{}, localize.Errorf("%s has no modification time", location)
	}
	return info.ModTime.UTC(), nil
}

func (d *dosShell) touchCommand(args []string) msx.TrapDisposition {
	if len(args) == 1 && args[0] == "/?" {
		return d.commandResult(d.text(dosFileHelp["TOUCH"])+"\r\n", dosSuccess)
	}
	request, err := parseDOSTouch(args)
	if err != nil {
		return d.commandError(err)
	}
	var base time.Time
	if request.reference == "" && (request.date.IsZero() || request.clock.IsZero()) {
		base, err = d.Clock().Time()
		if err != nil {
			return d.commandError(err)
		}
		base = base.UTC()
	}
	view := d.fileView().snapshotDirectories()
	return awaitDOSFileIO(d, func() ([]dosTouchTarget, error) {
		view.rememberMedia()
		return view.touchTargets(request, base)
	}, func(targets []dosTouchTarget, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		var output strings.Builder
		var next func() msx.TrapDisposition
		next = func() msx.TrapDisposition {
			if len(targets) == 0 {
				return d.commandResult(output.String(), dosSuccess)
			}
			return d.PollBreak(true, func(key byte) msx.TrapDisposition {
				if key != 0 {
					return d.stopOutput(key)
				}
				target := targets[0]
				targets = targets[1:]
				complete := func(err error) msx.TrapDisposition {
					if err != nil {
						return d.commandError(localize.Errorf("%s: %w", target.entry.location, err))
					}
					if !request.quiet {
						fmt.Fprintf(&output, "%s  %s\r\n", target.stamp.Format("2006-01-02 15:04:05"), target.entry.location)
					}
					return next()
				}
				if request.preview {
					return complete(nil)
				}
				return d.awaitFileChange(func() error { return view.applyTouch(target) }, complete)
			})
		}
		return next()
	})
}

func (d dosFileView) applyTouch(target dosTouchTarget) error {
	location := target.entry.location
	if err := d.checkMedia(location.drive); err != nil {
		return err
	}
	update := diskfs.AttrUpdate{ModTime: &target.stamp}
	if !target.create {
		info, err := d.files.Stat(d.ctx, location.drive, location.name)
		if err != nil {
			return err
		}
		if !sameFileVersion(info, target.entry.info) {
			return localize.New("file changed before its timestamp was updated")
		}
		if info.ModTime.Equal(target.stamp) {
			return nil
		}
		return d.files.SetAttr(d.ctx, location.drive, location.name, update)
	}
	stage, err := d.files.Stage(d.ctx, location.drive, location.name, nil, diskfs.OpenOptions{Mode: 0o666})
	if err != nil {
		return err
	}
	return stage.Commit(d.ctx, update)
}
