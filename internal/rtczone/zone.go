// Package rtczone resolves the time zone settings accepted by VSXNova.
package rtczone

import (
	"regexp"
	"strings"
	"time"

	"go.one-one.info/clock/timezone"
	"go.one-one.info/vsxnova/internal/localize"
)

var fixedSyntax = regexp.MustCompile(`(?i)^UTC[+-][0-9]{2}(?::[0-9]{2})?$`)
var errInvalidZone = localize.New("use SYSTEM, an IANA zone, a UTC offset or POSIX TZ rules")

const System = "SYSTEM"

// Fixed accepts a UTC offset in the east-positive notation used by VSXNova.
func Fixed(value string) (*time.Location, bool) {
	spec := strings.ToUpper(value)
	if spec == "UTC" {
		return timezone.UTC, true
	}
	if !fixedSyntax.MatchString(spec) {
		return nil, false
	}
	zone, ok := timezone.Offset(spec[3:])
	if !ok {
		return nil, false
	}
	_, seconds := time.Unix(0, 0).In(zone).Zone()
	return time.FixedZone(spec, seconds), true
}

const (
	posixName   = `(?:[A-Za-z]{3,}|<[A-Za-z0-9+-]{3,}>)`
	posixOffset = `[+-]?(?:[01]?[0-9]|2[0-4])(?::[0-5]?[0-9](?::[0-5]?[0-9])?)?`
	posixRule   = `(?:J?[0-9]{1,3}|M[0-9]{1,2}\.[0-9]\.[0-9])(?:/[+-]?[0-9]{1,3}(?::[0-5]?[0-9](?::[0-5]?[0-9])?)?)?`
)

var posixSyntax = regexp.MustCompile("^" + posixName + posixOffset +
	"(?:" + posixName + "(?:" + posixOffset + ")?(?:," + posixRule + "," + posixRule + ")?)?$")

func posix(value string) (*time.Location, bool) {
	if !posixSyntax.MatchString(value) {
		return nil, false
	}
	// Go applies the POSIX footer of a TZif file after its last transition.
	// With no explicit transitions the footer supplies the rules for all years.
	// The fallback designation lets us detect a footer rejected by the reader.
	var header [44]byte
	copy(header[:], "TZif3")
	header[39], header[43] = 1, 2 // one local time type and two designation bytes
	block := append(header[:], 0, 0, 0, 0, 0, 0, '?', 0)
	data := append(append([]byte{}, block...), block...)
	data = append(data, '\n')
	data = append(data, value...)
	data = append(data, '\n')
	zone, err := timezone.FromTZif(value, data)
	if err != nil {
		return nil, false
	}
	name, _ := time.Unix(0, 0).In(zone).Zone()
	return zone, name != "?"
}

// Resolve accepts the same zone descriptions in the CLI and the DOS environment.
func Resolve(value string) (*time.Location, error) {
	if strings.EqualFold(value, System) {
		return timezone.Local(), nil
	}
	if zone, ok := Fixed(value); ok {
		return zone, nil
	}
	if fixedSyntax.MatchString(value) || value == "" || value == "Local" {
		return nil, errInvalidZone
	}
	if zone, ok := posix(value); ok {
		return zone, nil
	}
	if zone, err := timezone.System().Load(value); err == nil {
		return zone, nil
	}
	return nil, errInvalidZone
}
