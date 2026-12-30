//go:build msxqt

package main

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.one-one.info/vsxnova/internal/midihost"
	"go.one-one.info/vsxnova/internal/midihost/receiver"
)

func (c qtPresetCatalog) describe(specs []soundFontSpec, query string, font int) map[string]any {
	fonts := make([]string, len(specs))
	for i, spec := range specs {
		fonts[i] = filepath.Base(spec.Path)
	}
	return map[string]any{"Presets": c.filter(query, font), "Fonts": fonts}
}

type qtMIDIPreset struct {
	Font       int    `json:"font"`
	Bank       int    `json:"bank"`
	Program    int    `json:"program"`
	Name       string `json:"name"`
	FirstMatch bool   `json:"firstMatch,omitempty"`
	Shadowed   bool   `json:"shadowed,omitempty"`
	OutOfRange bool   `json:"outOfRange,omitempty"`

	lowerName string
}

type qtPresetCatalog struct {
	presets []qtMIDIPreset
	err     error
	banked  bool
}

func newQTPresetCatalog(presets []midihost.SoundFontPreset, err error) qtPresetCatalog {
	if err != nil {
		return qtPresetCatalog{err: err}
	}
	rows := make([]qtMIDIPreset, len(presets))
	for i, preset := range presets {
		rows[i] = qtMIDIPreset{
			Font: preset.Font, Bank: preset.Bank, Program: preset.Program, Name: preset.Name,
			OutOfRange: preset.Bank < 0 || preset.Bank > midihost.MaxMIDIBank || preset.Program < 0 || preset.Program > 127,
			lowerName:  strings.ToLower(preset.Name),
		}
	}
	slices.SortStableFunc(rows, func(a, b qtMIDIPreset) int {
		return cmp.Or(cmp.Compare(a.Bank, b.Bank), cmp.Compare(a.Program, b.Program), cmp.Compare(a.Font, b.Font))
	})
	for i := 1; i < len(rows); i++ {
		prev, row := &rows[i-1], &rows[i]
		if row.OutOfRange || row.Bank != prev.Bank || row.Program != prev.Program {
			continue
		}
		if !prev.Shadowed {
			prev.FirstMatch = true
		}
		row.Shadowed = true
	}
	return qtPresetCatalog{presets: rows, banked: true}
}

func newQTProgramCatalog(programs []receiver.Program) qtPresetCatalog {
	rows := make([]qtMIDIPreset, len(programs))
	for i, program := range programs {
		rows[i] = qtMIDIPreset{Program: program.Number, Name: program.Name, lowerName: strings.ToLower(program.Name)}
	}
	return qtPresetCatalog{presets: rows}
}

func (c qtPresetCatalog) filter(query string, font int) []qtMIDIPreset {
	query = strings.ToLower(strings.TrimSpace(query))
	bankText, programText, colon := strings.Cut(query, ":")
	bank, bankErr := strconv.Atoi(bankText)
	program, programErr := strconv.Atoi(programText)
	address := colon && bankErr == nil && (programText == "" || programErr == nil)
	programOnly := !c.banked && !colon && bankErr == nil
	rows := make([]qtMIDIPreset, 0, len(c.presets))
	for _, entry := range c.presets {
		if c.banked && font >= 0 && entry.Font != font {
			continue
		}
		match := strings.Contains(entry.lowerName, query)
		if address {
			match = entry.Bank == bank && (programText == "" || entry.Program == program)
		} else if programOnly {
			match = entry.Program == bank
		}
		if match {
			rows = append(rows, entry)
		}
	}
	return rows
}
