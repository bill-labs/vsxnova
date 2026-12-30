// Package guestenv describes the VSX variables backed by the machine store.
package guestenv

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/internal/rtczone"
)

const (
	Latitude  = "LATITUDE"
	Longitude = "LONGITUDE"
	TimeZone  = "TZ"
	AutoStart = "VSXAUTO"
)

var decimalDegrees = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)$`)
var persistentNames = [...]string{Latitude, Longitude, TimeZone, AutoStart}

// Persistent identifies variables with machine-wide storage.
func Persistent(name string) bool {
	return slices.Contains(persistentNames[:], name)
}

// Names lists the settings shared by the machine's DOS environments.
func Names() []string { return slices.Clone(persistentNames[:]) }

// Coordinate reads signed decimal degrees within geographic bounds.
func Coordinate(name, value string) (float64, error) {
	limit := 90.0
	if name == Longitude {
		limit = 180
	}
	value = strings.TrimSpace(value)
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || !decimalDegrees.MatchString(value) || number < -limit || number > limit {
		return 0, localize.Errorf("enter %s in decimal degrees between %g and %g", name, -limit, limit)
	}
	return number, nil
}

func Validate(name, value string) error {
	if name == AutoStart {
		if !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return localize.Errorf("invalid %s program path", name)
		}
		// The guest environment checks the precise length after OEM encoding.
		if utf8.RuneCountInString(value) > dos2.EnvironmentMaxString {
			return dos2.EnvironmentTooLong
		}
		return nil
	}
	if len(value) > dos2.EnvironmentMaxString {
		return dos2.EnvironmentTooLong
	}
	if value == "" {
		return nil // clear the setting
	}
	if name == TimeZone {
		_, err := rtczone.Resolve(value)
		return err
	}
	_, err := Coordinate(name, value)
	return err
}
