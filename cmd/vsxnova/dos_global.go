package main

import (
	"errors"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

type dosGlobal struct {
	walk    dosDirectoryWalk
	restore vsx.DOSRestore
	quiet   bool
	ignore  bool
}

func (d *dosShell) startGlobal(line string, redirects vsx.DOSRedirection) msx.TrapDisposition {
	if d.directPipeStage() {
		return d.pipelineError(localize.New("GLOBAL cannot be a pipeline stage"))
	}
	if d.loopDepth() >= maxDOSLoopDepth {
		return d.commandError(localize.New("Too many nested shell loops"))
	}
	var global dosGlobal
	for {
		word, rest := cutBatchWord(line)
		switch strings.ToUpper(word) {
		case "/Q":
			global.quiet = true
		case "/I":
			global.ignore = true
		case "":
			return d.commandError(errors.New(dosFileHelp["GLOBAL"]))
		default:
			return d.beginGlobal(line, redirects, global)
		}
		line = rest
	}
}

func (d *dosShell) beginGlobal(line string, redirects vsx.DOSRedirection, global dosGlobal) msx.TrapDisposition {
	view := d.fileView().snapshotDirectories()
	drive, directory, err := view.resolve("")
	if err != nil {
		return d.commandError(err)
	}
	start := dosLocation{drive, directory}
	if view.excludes(start) {
		return d.completeCommand(dosSuccess)
	}
	global.restore, err = d.SaveLocation()
	if err != nil {
		return d.commandError(err)
	}
	var root dosEntry
	return d.AwaitHostIO(func() {
		root, err = view.directoryRoot(start)
	}, func() msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		global.walk = walkDOSDirectories(view, root, dosHiddenAttributes(false))
		d.loop = &dosLoop{parent: d.loop, batch: d.batch, command: loopRedirection(line, redirects),
			excluded: view.excluded, global: &global}
		return d.ResumeShell()
	})
}

func (d *dosShell) runGlobal(loop *dosLoop) msx.TrapDisposition {
	global := loop.global
	failed := loop.next > 0 && d.commandStatus != dosSuccess
	if !global.walk.hasNext() || failed && (!global.ignore || d.commandStatus == byte(dos2.ControlC)) {
		return d.finishGlobal(loop, nil)
	}
	return d.pollGlobalBreak(func() msx.TrapDisposition {
		if loop.next == 0 {
			return d.advanceGlobal(loop)
		}
		return dosRestorations{global.restore}.run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
			if err != nil {
				return d.finishGlobal(loop, err)
			}
			return d.advanceGlobal(loop)
		})
	})
}

func (d *dosShell) advanceGlobal(loop *dosLoop) msx.TrapDisposition {
	global := loop.global
	var node dosDirectoryNode
	var err error
	return d.AwaitHostIO(func() {
		node, _, err = global.walk.next()
	}, func() msx.TrapDisposition {
		if err != nil {
			return d.finishGlobal(loop, err)
		}
		location := node.entry.location
		if err := d.SetResolvedDirectory(location.drive, location.name); err != nil {
			return d.finishGlobal(loop, err)
		}
		d.SetDrive(byte(location.drive))
		return d.pollGlobalBreak(func() msx.TrapDisposition {
			loop.next++
			run := func() msx.TrapDisposition { return d.execute(loop.command) }
			if global.quiet {
				return run()
			}
			return d.consoleMessage(location.String()+"\r\n", run)
		})
	})
}

func (d *dosShell) pollGlobalBreak(next func() msx.TrapDisposition) msx.TrapDisposition {
	return d.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return d.consoleMessage("^C\r\n", func() msx.TrapDisposition { return d.stopOutput(key) })
		}
		return next()
	})
}

func (d *dosShell) finishGlobal(loop *dosLoop, err error) msx.TrapDisposition {
	return dosRestorations{d.popDOSLoop(loop)}.run(d.AwaitHostIO, func(restoreErr error) msx.TrapDisposition {
		if err := errors.Join(err, restoreErr); err != nil {
			return d.commandError(err)
		}
		return d.ResumeShell()
	})
}
