// SPDX-License-Identifier: GPL-3.0-or-later

// Package pcal parses and renders proleptic calendar and date queries.
//
// Calendar arithmetic, calendar conversion, Easter and holidays
// come from the calendar module. The caller supplies the wall clock,
// time-zone database and the few pieces of host state the renderer needs, so
// the package performs no ambient clock, environment or filesystem reads.
package pcal

import (
	"errors"
	"time"

	"go.one-one.info/calendar/i18n"
	"go.one-one.info/clock"
	"go.one-one.info/clock/timezone"
)

// ErrNoClock reports a missing wall-clock dependency. A query takes exactly
// one reading from the supplied Clock, then uses that snapshot throughout.
var ErrNoClock = errors.New("pcal: a wall clock is required")

// ErrUnknownProfile reports a command profile not defined by this package.
var ErrUnknownProfile = errors.New("pcal: unknown command profile")

// Profile selects the command-line contract layered over the shared parser
// and renderer.
type Profile uint8

const (
	// ProfileCal shows today's day card by default. -d forces the day view.
	ProfileCal Profile = iota
	// ProfileDate supplies date defaults and keeps -d DATE as a date source.
	ProfileDate
)

// Runtime contains the clock, time-zone data and presentation settings for one query.
type Runtime struct {
	Clock     clock.Clock
	ReadRTC   func() (time.Time, error)
	SyncRTC   func() error
	Zones     timezone.Zones
	LocalZone *time.Location
	Locale    i18n.Locale
	Observer  *Observer

	// Columns is the width of the terminal standard output reaches, or 0
	// when it is unknown (80 is assumed). Multi-month views put as many
	// months on a row as fit, and the day card stacks its panels when
	// they do not fit side by side.
	Columns int
}

// Result is one completed query. Failed means Text is a localized diagnostic
// for stderr; otherwise Text is the command's stdout.
type Result struct {
	Text   string
	Failed bool
}

// ExecuteProfile runs one query under the selected command profile.
func ExecuteProfile(runtime Runtime, profile Profile, args ...string) (Result, error) {
	if profile > ProfileDate {
		return Result{}, ErrUnknownProfile
	}
	if runtime.Clock == nil {
		return Result{}, ErrNoClock
	}
	now := runtime.Clock.Now()
	local := runtime.LocalZone
	if local == nil {
		local = now.Location()
	}
	now = now.In(local)
	env := envDefaults{
		lang: i18n.Resolve(string(runtime.Locale)), columns: runtime.Columns,
		zones: runtime.Zones, localZone: local, observer: runtime.Observer,
	}
	cfg, specs, parseErr := parseArgs(profile, args, env)
	if parseErr != nil {
		return Result{Text: parseErr.message(profile, cfg.lang) + "\n", Failed: true}, nil
	}
	if cfg.help {
		help := profileHelpText(profile, cfg.lang, env.lang)
		if runtime.Columns > 0 {
			help = wrapProse(help, runtime.Columns)
		}
		return Result{Text: help}, nil
	}
	if cfg.readRTC || cfg.syncRTC {
		if runtime.ReadRTC == nil || cfg.syncRTC && runtime.SyncRTC == nil {
			return Result{}, errors.New("MSX RTC is unavailable")
		}
		if cfg.syncRTC {
			if err := runtime.SyncRTC(); err != nil {
				return Result{}, err
			}
		}
		reading, err := runtime.ReadRTC()
		if err != nil {
			return Result{}, err
		}
		now = reading.In(local)
	}
	text, failed := renderQuery(profile, now, cfg, specs)
	return Result{Text: text, Failed: failed}, nil
}
