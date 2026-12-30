package main

import (
	"maps"
	"slices"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/guestenv"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

const maxLocalDepth = 8

type dosLocalState struct {
	restoreLocation vsx.DOSRestore
	variables       []dos2.EnvironmentEntry
	aliases         map[string]string
	previous        string
}

func (d *dosShell) localCommand(name string, args []string) msx.TrapDisposition {
	if d.batch == nil || len(args) != 0 || d.directPipeStage() {
		return d.commandError(localize.New("Use SETLOCAL and ENDLOCAL in a batch file"))
	}
	if name == "ENDLOCAL" {
		if len(d.batch.locals) == 0 {
			return d.commandError(localize.New("ENDLOCAL without SETLOCAL"))
		}
		return d.localRestorations(d.batch, 1).run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
			if err != nil {
				return d.commandError(err)
			}
			return d.completeCommand(dosSuccess)
		})
	}
	if len(d.batch.locals) >= maxLocalDepth {
		return d.commandError(localize.New("Too many nested SETLOCAL scopes"))
	}
	environment, err := d.Environment()
	if err != nil {
		return d.commandError(err)
	}
	entries, err := environment.Entries()
	if err != nil {
		return d.commandError(err)
	}
	restore, err := d.SaveLocation()
	if err != nil {
		return d.commandError(err)
	}
	// Machine settings use the persistent machine environment and timebase.
	entries = slices.DeleteFunc(entries, machineEnvironmentEntry)
	d.batch.locals = append(d.batch.locals, dosLocalState{restore, entries, maps.Clone(d.aliases), d.previousDOSLocation})
	return d.completeCommand(dosSuccess)
}

func machineEnvironmentEntry(entry dos2.EnvironmentEntry) bool {
	return guestenv.Persistent(strings.ToUpper(entry.Name))
}

func (d *dosShell) restoreLocal(batch *dosBatch, state dosLocalState) error {
	batch.locals = batch.locals[:len(batch.locals)-1]
	d.aliases, d.previousDOSLocation = state.aliases, state.previous
	environment, err := d.Environment()
	if err != nil {
		return err
	}
	current, err := environment.Entries()
	if err != nil {
		return err
	}
	entries := append(state.variables, slices.DeleteFunc(current, func(entry dos2.EnvironmentEntry) bool {
		return !machineEnvironmentEntry(entry)
	})...)
	return environment.ReplaceEntries(entries)
}

func (d *dosShell) localRestorations(batch *dosBatch, count int) dosRestorations {
	var restore dosRestorations
	for _, state := range slices.Backward(batch.locals[len(batch.locals)-count:]) {
		restore = append(restore, state.restoreLocation, restoreShellState(func() error {
			return d.restoreLocal(batch, state)
		}))
	}
	return restore
}
