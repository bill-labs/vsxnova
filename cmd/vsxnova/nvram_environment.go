package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"go.one-one.info/vsxnova/internal/guestenv"
	"go.one-one.info/vsxnova/internal/localize"
)

func (s *nvramStore) readEnvironment() error {
	// Machine settings and room for comments.
	data, err := readImage(s.envPath, 4096)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	settings := make(map[string]string)
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		name, value = strings.ToUpper(strings.TrimSpace(name)), strings.TrimSpace(value)
		if !ok || !guestenv.Persistent(name) {
			return localize.Errorf("%s:%d: expected a persistent VSX setting in NAME=value form", s.envPath, i+1)
		}
		if err := guestenv.Validate(name, value); err != nil {
			return localize.Errorf("%s:%d: %s: %w", s.envPath, i+1, name, err)
		}
		if value == "" {
			delete(settings, name)
		} else {
			settings[name] = value
		}
	}
	s.environment = settings
	return nil
}

func (s *nvramStore) setEnvironment(name, value string) error {
	if s.environment[name] == value {
		return nil
	}
	settings := make(map[string]string, len(s.environment)+1)
	maps.Copy(settings, s.environment)
	if value == "" {
		delete(settings, name)
	} else {
		settings[name] = value
	}
	if s.envPath != "" {
		var data strings.Builder
		for _, key := range slices.Sorted(maps.Keys(settings)) {
			fmt.Fprintf(&data, "%s=%s\n", key, settings[key])
		}
		if err := writeNVRAM(s.envPath, []byte(data.String())); err != nil {
			return localize.Errorf("save %s: %w", s.envPath, err)
		}
	}
	s.environment = settings
	return nil
}
