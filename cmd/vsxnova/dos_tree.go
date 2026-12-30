package main

import (
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

func (d dosFileView) recursiveSearch(spec string) (dosEntry, string, error) {
	drive, name, err := d.resolve(spec)
	if err != nil {
		return dosEntry{}, "", err
	}
	location := dosLocation{drive, name}
	mask := path.Base(name)
	if strings.HasSuffix(spec, "\\") || strings.HasSuffix(spec, "/") {
		root, err := d.directoryRoot(location)
		return root, "*.*", err
	}
	if !strings.ContainsAny(mask, "*?") {
		info, err := d.files.Stat(d.ctx, drive, name)
		if err == nil && info.IsDir() {
			return dosEntry{location, info}, "*.*", nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return dosEntry{}, "", localize.Errorf("%s: %w", location, err)
		}
	}
	root, err := d.directoryRoot(dosLocation{drive, path.Dir(name)})
	return root, mask, err
}

func (d *dosShell) recursiveDirectory(view dosFileView, specs []string, format dosDirectoryFormat, order dosDirectoryOrder) msx.TrapDisposition {
	if len(specs) == 0 {
		specs = []string{""}
	}
	status := byte(dosSuccess)
	var walk dosDirectoryWalk
	var mask string
	var totals dosDirectoryTotals
	var drive int
	var revision uint64
	active, matched := false, false
	next := func() (string, error) {
		if active && view.files.VolumeRevision(drive) != revision {
			return "", diskfs.ErrMediaChanged
		}
		if walk.hasNext() {
			node, entries, err := walk.next()
			if err != nil {
				return "", err
			}
			entries = slices.DeleteFunc(entries, func(entry dosEntry) bool {
				return !view.matches(entry, mask)
			})
			if len(entries) == 0 {
				return "", errOutputPending
			}
			matched = true
			listing := format.entries(view, entries)
			if format.flags["B"] {
				return listing, nil
			}
			if err := totals.add(entries); err != nil {
				return "", err
			}
			return d.format("Directory of %s\r\n\r\n", node.entry.location) + listing + "\r\n", nil
		}
		if active {
			active = false
			if !matched {
				status = dosFailure
				return d.text("File not found") + "\r\n", nil
			}
			if !format.flags["B"] {
				return format.summary(view, drive, totals)
			}
		}
		if len(specs) == 0 {
			return "", io.EOF
		}
		root, pattern, err := view.recursiveSearch(specs[0])
		if err != nil {
			return "", err
		}
		specs = specs[1:]
		walk, mask = walkDOSDirectories(view, root, dosHiddenAttributes(format.flags["A"])), pattern
		walk.order = order
		totals = dosDirectoryTotals{}
		drive = root.location.drive
		revision = view.files.VolumeRevision(drive)
		active, matched = true, false
		return "", errOutputPending
	}
	return d.outputDOSListing(next, format.flags["P"], func() msx.TrapDisposition {
		return d.completeCommand(status)
	})
}

func (d *dosShell) tree(args []string) msx.TrapDisposition {
	if len(args) == 1 && args[0] == "/?" {
		return d.commandResult(d.text(dosFileHelp["TREE"])+"\r\n", dosSuccess)
	}
	words, flags, err := dosFileOptions(args, "AP")
	if err != nil {
		return d.commandError(err)
	}
	if len(words) > 1 {
		return d.commandError(errors.New(dosFileHelp["TREE"]))
	}
	spec := ""
	if len(words) == 1 {
		spec = words[0]
	}
	view := d.fileView().snapshotDirectories()
	drive, name, err := view.resolve(spec)
	if err != nil {
		return d.commandError(err)
	}
	location := dosLocation{drive, name}
	if view.excludes(location) {
		return d.commandError(fs.ErrNotExist)
	}
	var walk dosDirectoryWalk
	var revision uint64
	started := false
	var branches []string
	next := func() (string, error) {
		if !started {
			root, err := view.directoryRoot(location)
			if err != nil {
				return "", err
			}
			walk = walkDOSDirectories(view, root, dosHiddenAttributes(flags["A"]))
			revision = view.files.VolumeRevision(drive)
			started = true
		}
		if view.files.VolumeRevision(drive) != revision {
			return "", diskfs.ErrMediaChanged
		}
		node, _, err := walk.next()
		if err != nil {
			return "", err
		}
		if node.depth == 0 {
			return node.entry.location.String() + "\r\n", nil
		}
		branches = branches[:node.depth-1]
		prefix, branch, continuation := strings.Join(branches, ""), "+--", "|  "
		if node.last {
			branch, continuation = "`--", "   "
		}
		branches = append(branches, continuation)
		return prefix + branch + path.Base(node.entry.location.name) + "\r\n", nil
	}
	return d.outputDOSListing(next, flags["P"], func() msx.TrapDisposition {
		return d.completeCommand(dosSuccess)
	})
}

func (d *dosShell) outputDOSListing(next func() (string, error), paged bool, done func() msx.TrapDisposition) msx.TrapDisposition {
	codec := d.codec
	input := &consoleOutputReader{await: d.AwaitHostIO, next: func() ([]byte, error) {
		text, err := next()
		if err != nil {
			return nil, err
		}
		return encodeConsoleMessage(codec, text), nil
	}}
	finish := func(err error) msx.TrapDisposition {
		return d.awaitListingClose(func(closeErr error) msx.TrapDisposition {
			if closeErr != nil {
				return d.commandError(errors.Join(err, closeErr))
			}
			if errors.Is(err, errOutputStopped) {
				return d.stopPagedOutput(err)
			}
			if err != nil {
				return d.commandError(err)
			}
			return done()
		})
	}
	if d.pagesConsole(paged) {
		return pageConsoleOutput(d.DOSConsole, d.codec, input, finish)
	}
	buffer := make([]byte, 1024)
	var writePage func() msx.TrapDisposition
	writePage = func() msx.TrapDisposition {
		return d.PollBreak(true, func(key byte) msx.TrapDisposition {
			if key != 0 {
				return d.consoleMessage("^C\r\n", func() msx.TrapDisposition { return finish(pagerStop(key)) })
			}
			n, err := input.Read(buffer)
			switch {
			case errors.Is(err, io.EOF):
				return finish(nil)
			case errors.Is(err, errOutputPending):
				return input.refillOutput(writePage)
			case err != nil:
				return finish(err)
			default:
				return d.writeOutput(buffer[:n], writePage)
			}
		})
	}
	return writePage()
}
