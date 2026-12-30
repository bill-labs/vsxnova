// SPDX-License-Identifier: GPL-3.0-or-later

// Package localize renders host and guest messages in the selected language.
package localize

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed locales/*.json
var files embed.FS

var catalogs = loadCatalogs()

// EnvironmentLanguage returns the configured host message language, or an
// empty string when no message locale is set.
func EnvironmentLanguage() string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		value := os.Getenv(key)
		if value == "" {
			continue
		}
		language, _, _ := strings.Cut(value, ".")
		if i := strings.IndexAny(language, "_-@"); i >= 0 {
			language = language[:i]
		}
		language = strings.ToLower(language)
		if _, supported := catalogs[language]; supported {
			return language
		}
		return "en"
	}
	return ""
}

func loadCatalogs() map[string]map[string]string {
	paths, err := fs.Glob(files, "locales/*.json")
	if err != nil {
		panic(err)
	}
	tables := make(map[string]map[string]string, len(paths))
	for _, path := range paths {
		data, err := files.ReadFile(path)
		if err != nil {
			panic(err)
		}
		var messages map[string]string
		if err := json.Unmarshal(data, &messages); err != nil {
			panic(fmt.Errorf("load %s: %w", path, err))
		}
		tables[strings.TrimSuffix(filepath.Base(path), ".json")] = messages
	}
	return tables
}

// Text translates authored text. Values supplied by the user must bypass it.
func Text(language, source string) string {
	if translated := catalogs[language][source]; translated != "" {
		return translated
	}
	return source
}

// Format translates a format before inserting arguments.
func Format(language, source string, args ...any) string {
	return fmt.Sprintf(Text(language, source), args...)
}

type messageError struct {
	source string
	args   []any
	format bool
	error
}

type singleCause struct {
	*messageError
	cause error
}

func (e singleCause) Unwrap() error { return e.cause }

type multipleCauses struct {
	*messageError
	causes []error
}

func (e multipleCauses) Unwrap() []error { return e.causes }

func (e *messageError) localized(language string) string {
	if !e.format {
		return Text(language, e.source)
	}
	args := append([]any(nil), e.args...)
	for i, arg := range args {
		if err, ok := arg.(error); ok && err != nil {
			args[i] = errors.New(ErrorText(language, err))
		}
	}
	return fmt.Errorf(Text(language, e.source), args...).Error()
}

// New constructs an error whose message can be translated when displayed.
func New(source string) error {
	return &messageError{source: source, error: errors.New(source)}
}

// Errorf constructs an error with the same formatting and unwrapping
// semantics as fmt.Errorf. It keeps the source template for translation.
func Errorf(source string, args ...any) error {
	original := fmt.Errorf(source, args...)
	localized := &messageError{source: source, args: args, format: true, error: original}
	switch original := original.(type) {
	case interface{ Unwrap() error }:
		return singleCause{localized, original.Unwrap()}
	case interface{ Unwrap() []error }:
		return multipleCauses{localized, original.Unwrap()}
	default:
		return localized
	}
}

// ErrorText renders an error at the display boundary, preserving the
// diagnostic text supplied by the OS or by other dependencies.
func ErrorText(language string, err error) string {
	if err == nil {
		return ""
	}
	if language == "en" || catalogs[language] == nil {
		return err.Error()
	}
	if known, ok := err.(interface{ localized(string) string }); ok {
		return known.localized(language)
	}
	return Text(language, err.Error())
}
