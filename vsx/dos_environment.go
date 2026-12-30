package vsx

import (
	"maps"
	"slices"
	"strings"
	"time"

	"go.one-one.info/oem"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/guestenv"
	"go.one-one.info/vsxnova/internal/rtczone"
)

func (d *dosSession) initGuestEnvironment(settings map[string]string) error {
	if len(settings) == 0 {
		return nil
	}
	env, err := d.Environment()
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		if err := env.Set(name, settings[name]); err != nil {
			return err
		}
	}
	return nil
}

func (d *dosSession) inheritMachineEnvironment(shell *dosSession) error {
	env, err := shell.Environment()
	if err != nil {
		return err
	}
	names := guestenv.Names()
	settings := make(map[string]string, len(names))
	for _, name := range names {
		value, err := env.Lookup(name)
		if err != nil {
			return err
		}
		settings[name] = value
	}
	return d.initGuestEnvironment(settings)
}

func (d *dosSession) lookupEnvironment(name string) (string, error) {
	env, err := d.Environment()
	if err != nil {
		return "", err
	}
	return env.Lookup(name)
}

func (d *dosSession) setMachineEnvironmentFromDOS(name string, value []byte) error {
	codec, err := oem.Lookup(d.DriveFiles().Codepage())
	if err != nil {
		return err
	}
	decoded, err := codec.Decode(value)
	if err != nil {
		return invalidMachineVariable{err}
	}
	return d.SetEnvironment(name, string(decoded))
}

func (d *dosSession) SetEnvironment(name, value string) error {
	env, err := d.Environment()
	if err != nil {
		return err
	}
	key := strings.ToUpper(name)
	if !guestenv.Persistent(key) {
		return env.Set(name, value)
	}
	owner, other := d.service.dos, d.service.residentDOS2
	if owner == nil {
		owner = d
	}
	if d != owner {
		other = owner
	}

	value = strings.TrimSpace(value)
	effective, isZone := value, key == guestenv.TimeZone
	var location *time.Location
	if value != "" {
		if isZone {
			location, err = rtczone.Resolve(value)
		} else {
			err = guestenv.Validate(key, value)
		}
		if err != nil {
			return invalidMachineVariable{err}
		}
	} else if isZone {
		effective = owner.defaultTimeZone
	}

	// Validate both tables before I/O. The machine is stopped during this
	// call, so the prepared assignments are infallible after the save.
	apply, err := env.PrepareSet(key, effective)
	if err != nil {
		return err
	}
	var applyOther func()
	if other != nil {
		otherEnv, err := other.Environment()
		if err != nil {
			return err
		}
		applyOther, err = otherEnv.PrepareSet(key, effective)
		if err != nil {
			return err
		}
	}
	if owner.saveVariable != nil {
		if err := owner.saveVariable(key, value); err != nil {
			return err
		}
	}
	apply()
	if applyOther != nil {
		applyOther()
	}
	if isZone {
		d.Clock().SetTimeZone(location)
		return d.Clock().SyncToHost()
	}
	return nil
}

type invalidMachineVariable struct{ error }

func (invalidMachineVariable) Unwrap() error { return dos2.InvalidSubfunction }
