package main

import (
	"bytes"
	"errors"
	"slices"
	"strconv"
	"strings"

	"go.one-one.info/calendar/i18n"
	"go.one-one.info/clock"
	"go.one-one.info/clock/timezone"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/guestenv"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/pcal"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/vsxnova/vsx"
)

const (
	modeUsage  = "MODE 32|40|80 or MODE -g [64|80]"
	colorUsage = "COLOR foreground background border\r\nEach color is 0 to 15."
)

func consoleBuiltin(console vsx.CommandConsole, codec *msxtext.Codec, name string, args []string, tail string,
	complete func(string, error) msx.TrapDisposition) (msx.TrapDisposition, bool) {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		switch name {
		case "MODE":
			return complete(localize.Text(string(codec.Locale()), modeUsage)+"\r\n", nil), true
		case "COLOR":
			return complete(localize.Text(string(codec.Locale()), colorUsage)+"\r\n", nil), true
		}
	}
	switch name {
	case "CALL":
		text := strings.TrimSpace(tail)
		if len(text) >= 2 && text[0] == '\'' && text[len(text)-1] == '\'' {
			text = text[1 : len(text)-1]
		}
		return console.Call(text, func(values []string, err error) msx.TrapDisposition {
			if err != nil {
				return complete("", localize.Errorf("CALL: %w", err))
			}
			if len(values) != 0 {
				return complete(strings.Join(values, "\r\n")+"\r\n", nil)
			}
			return complete("", nil)
		}), true
	case "MODE":
		var width int
		raster := len(args) > 0 && strings.EqualFold(args[0], "-g")
		if raster {
			switch {
			case len(args) == 1, len(args) == 2 && args[1] == "80":
				width = 80
			case len(args) == 2 && args[1] == "64":
				width = 64
			}
		} else if len(args) == 1 {
			switch args[0] {
			case "32", "40", "80":
				width, _ = strconv.Atoi(args[0])
			}
		}
		if width == 0 {
			return complete("", errors.New("Use "+modeUsage)), true
		}
		return console.Mode(width, raster, func(err error) msx.TrapDisposition {
			if err != nil {
				return complete("", localize.Errorf("MODE: %w", err))
			}
			return complete("", nil)
		}), true
	case "COLOR":
		var colors [3]byte
		if len(args) != len(colors) {
			return complete("", errors.New("Use "+colorUsage)), true
		}
		for i, arg := range args {
			color, err := strconv.ParseUint(arg, 10, 4)
			if err != nil {
				return complete("", errors.New("Use "+colorUsage)), true
			}
			colors[i] = byte(color)
		}
		return console.Color(colors[0], colors[1], colors[2], func() msx.TrapDisposition {
			return complete("", nil)
		}), true
	case "CAL", "DATE":
		result, err := calendarCommand(console.Clock(), console.Columns(), consoleCalendarObserver(console), codec, name, args)
		return complete(result, err), true
	}
	return msx.TrapUnhandled, false
}

func calendarCommand(rtc *msx.RTC, columns int, observer *pcal.Observer, codec *msxtext.Codec, name string, args []string) (string, error) {
	profile := pcal.ProfileCal
	if name == "DATE" {
		profile = pcal.ProfileDate
	}
	result, err := pcal.ExecuteProfile(pcal.Runtime{
		Clock: clock.System(), ReadRTC: rtc.Time, SyncRTC: rtc.SyncToHost,
		Zones: timezone.System(), LocalZone: rtc.TimeZone(), Locale: i18n.Locale(codec.Locale()),
		Columns: columns, Observer: observer,
	}, profile, args...)
	if err != nil {
		return "", localize.Errorf("%s: %w", name, err)
	}
	text := msxtext.MessagePunctuation(result.Text)
	if result.Failed {
		return "", localize.Errorf("%s: %s", name, strings.TrimSuffix(text, "\n"))
	}
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n"), nil
}

func basicCommand(basic vsx.BASICCommandContext, codec *msxtext.Codec, line string) (string, error) {
	words, _, err := splitDOSCommand(line)
	if err != nil {
		return "", err
	}
	if len(words) == 0 {
		return "", localize.New("Enter a VSX command")
	}
	name, args := strings.ToUpper(words[0]), words[1:]
	switch name {
	case "DATE", "CAL":
		return calendarCommand(basic.Clock, basic.Columns(), calendarObserver(basic.LookupEnvironment), codec, name, args)
	case "DIR", "DIRB":
		words, flags, order, err := dosDirectoryOptions(args, "ABPW")
		if err != nil {
			return "", err
		}
		format, err := newDOSDirectoryFormat(basic.Columns(), flags, name == "DIRB", basic.LookupEnvironment)
		if err != nil {
			return "", err
		}
		view := dosFileView{ctx: basic.Context, files: basic.Files, directories: basic.Directories, drive: basic.Drive, codec: codec}
		text, _, err := directoryListing(view, words, format, order)
		return text, err
	default:
		return "", localize.Errorf("%s is unavailable from BASIC", name)
	}
}

func consoleCalendarObserver(console vsx.CommandConsole) *pcal.Observer {
	shell, ok := console.(vsx.DOSConsole)
	if !ok {
		return nil
	}
	env, err := shell.Environment()
	if err != nil {
		return nil
	}
	return calendarObserver(env.Lookup)
}

func calendarObserver(lookup func(string) (string, error)) *pcal.Observer {
	if lookup == nil {
		return nil
	}
	latitude, err := lookup(guestenv.Latitude)
	if err != nil {
		return nil
	}
	longitude, err := lookup(guestenv.Longitude)
	if err != nil {
		return nil
	}
	lat, latErr := guestenv.Coordinate(guestenv.Latitude, latitude)
	lon, lonErr := guestenv.Coordinate(guestenv.Longitude, longitude)
	if latErr != nil || lonErr != nil {
		return nil
	}
	return &pcal.Observer{Latitude: lat, Longitude: lon}
}

func servicePrompt(console vsx.CommandConsole, codec *msxtext.Codec, history *commandHistory) msx.TrapDisposition {
	resume := func() msx.TrapDisposition { return servicePrompt(console, codec, history) }
	message := func(text string) msx.TrapDisposition {
		data, err := codec.EncodeUTF8(text)
		if err != nil {
			data = []byte("Invalid text\r\n")
		}
		return pageConsoleOutput(console, codec, bytes.NewReader(data), func(error) msx.TrapDisposition { return resume() })
	}
	names := slices.Clone(consoleCommandNames)
	native, _ := console.(*vsx.ServiceConsole)
	if native != nil && native.CanReturnToBASIC() {
		names = append(names, "BASIC")
	}
	options := vsx.CommandInput{Prompt: []byte("-> "), History: history.entries,
		Complete: func(line string, cursor int, done func(vsx.Completion) msx.TrapDisposition) msx.TrapDisposition {
			return done(completeServiceCommand(names, line, cursor))
		}}
	return console.ReadCommand(options, func(input []byte) msx.TrapDisposition {
		line, err := codec.DecodeBIOS(input)
		if err != nil {
			return message(msxtext.MessagePunctuation(localize.ErrorText(string(codec.Locale()), err)) + "\r\n")
		}
		history.add(line)
		words, tail, err := splitDOSCommand(line)
		if err != nil {
			return message(msxtext.MessagePunctuation(localize.ErrorText(string(codec.Locale()), err)) + "\r\n")
		}
		if len(words) == 0 {
			return resume()
		}
		name := strings.ToUpper(words[0])
		if name == "BASIC" && len(words) == 1 && native != nil && native.CanReturnToBASIC() {
			return native.ReturnToBASIC()
		}
		if result, ok := consoleBuiltin(console, codec, name, words[1:], tail, func(text string, err error) msx.TrapDisposition {
			if err != nil {
				return message(msxtext.MessagePunctuation(localize.ErrorText(string(codec.Locale()), err)) + "\r\n")
			}
			return message(text)
		}); ok {
			return result
		}
		return message(localize.Format(string(codec.Locale()), "Commands: %s\r\n", strings.Join(names, ", ")))
	})
}
