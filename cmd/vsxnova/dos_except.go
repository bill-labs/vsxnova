package main

import (
	"errors"
	"io/fs"
	"maps"
	"strings"
	"unicode"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

func (d *dosShell) fileExclusions() map[dosLocation]bool {
	if d.excluded != nil {
		return d.excluded
	}
	if scope := d.commandScope; scope != nil && scope.batch == d.batch && scope.loop == d.loop {
		return scope.excluded
	}
	if d.loop != nil && d.loop.batch == d.batch {
		return d.loop.excluded
	}
	if d.batch != nil {
		return d.batch.excluded
	}
	return nil
}

func (d *dosShell) exceptCommand(tail string, redirects vsx.DOSRedirection) msx.TrapDisposition {
	if d.exceptDepth == maxDOSLoopDepth {
		return d.commandError(localize.New("Too many nested EXCEPT commands"))
	}
	d.exceptDepth++
	defer func() { d.exceptDepth-- }()
	tail = strings.TrimLeftFunc(tail, unicode.IsSpace)
	patterns, command, err := splitDOSParenthesized(tail)
	if err != nil {
		return d.commandError(err)
	}
	if strings.TrimSpace(command) == "" {
		return d.commandError(errors.New(dosFileHelp["EXCEPT"]))
	}
	view := d.fileView().snapshotDirectories()
	return withDOSExpansion(d, true, func(options dosExpandOptions) (map[dosLocation]bool, error) {
		expanded, err := options.values(patterns)
		if err != nil {
			return nil, err
		}
		return view.exclusionSet(expanded)
	}, func(excluded map[dosLocation]bool, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		return d.withExclusions(excluded, func() msx.TrapDisposition {
			return withDOSExpansion(d, dosExpansionUsesFiles(command), func(options dosExpandOptions) (string, error) {
				return options.line(command)
			}, func(expanded string, err error) msx.TrapDisposition {
				if err != nil {
					return d.commandError(err)
				}
				return d.dispatch(expanded, redirects)
			})
		})
	})
}

func (view dosFileView) exclusionSet(patterns string) (map[dosLocation]bool, error) {
	specs, _, err := splitDOSCommand(patterns)
	if err != nil {
		return nil, err
	}
	if len(specs) == 0 {
		return nil, errors.New(dosFileHelp["EXCEPT"])
	}
	excluded := maps.Clone(view.excluded)
	if excluded == nil {
		excluded = make(map[dosLocation]bool)
	}
	for _, spec := range specs {
		entries, err := view.selectFiles(spec, true, false)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			excluded[entry.location.folded()] = true
		}
	}
	return excluded, nil
}

func (d *dosShell) withExclusions(excluded map[dosLocation]bool, run func() msx.TrapDisposition) msx.TrapDisposition {
	previous := d.excluded
	d.excluded = excluded
	defer func() { d.excluded = previous }()
	return run()
}
