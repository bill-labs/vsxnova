package main

import (
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

type dosBatchErrorHandler struct {
	command string
	quiet   bool
}

func (d *dosShell) setBatchHandler(tail string, redirects vsx.DOSRedirection) msx.TrapDisposition {
	if redirects.Active() || d.directPipeStage() {
		return d.pipelineError(localize.New("ON cannot register a handler with redirected streams"))
	}
	event, command := cutBatchControlWord(tail)
	switch event {
	case "ERROR":
		d.batch.onError = command
	case "ERRORMSG":
		d.batch.onErrorMsg = command
	case "BREAK":
		d.batch.onBreak = command
	default:
		return d.commandError(localize.New("Use ON BREAK, ON ERROR or ON ERRORMSG followed by an optional command"))
	}
	return d.completeDOSCommand(dosSuccess)
}

func (d *dosShell) batchErrorHandler() dosBatchErrorHandler {
	batch := d.batch
	if batch == nil || d.handlingBatchEvent() {
		return dosBatchErrorHandler{}
	}
	if batch.onError != "" {
		return dosBatchErrorHandler{command: batch.onError, quiet: true}
	}
	return dosBatchErrorHandler{command: batch.onErrorMsg}
}

func (d *dosShell) batchBreakHandler() string {
	if d.batch == nil || d.batch.onBreak == "" || d.handlingBatchEvent() {
		return ""
	}
	return d.batch.onBreak
}

func (d *dosShell) handlingBatchEvent() bool {
	for scope := d.commandScope; scope != nil && scope.batch == d.batch; scope = scope.parent {
		if scope.handlingEvent {
			return true
		}
	}
	return false
}

func (d *dosShell) handleKeyboardBreak(key byte, resume, fallback func() msx.TrapDisposition) msx.TrapDisposition {
	if key == 3 {
		if handler := d.batchBreakHandler(); handler != "" {
			d.errorLevel, d.commandStatus = dosFailure, byte(dos2.ControlC)
			return d.runBatchHandler(handler, resume)
		}
	}
	return fallback()
}

// Keep summaries for operations that report how much work completed before
// an error, with the same handler semantics as other shell failures.
func (d *dosShell) commandFailure(summary string) msx.TrapDisposition {
	return d.pagedCommandFailure(summary, false)
}

func (d *dosShell) pagedCommandFailure(summary string, paged bool) msx.TrapDisposition {
	handler := d.batchErrorHandler()
	done := func() msx.TrapDisposition {
		d.errorLevel = dosFailure
		return d.finishDOSCommand(dosFailure, handler.command)
	}
	if handler.quiet {
		return done()
	}
	return d.builtinOutput(summary, paged, done)
}

func (d *dosShell) runBatchHandler(command string, resume func() msx.TrapDisposition) msx.TrapDisposition {
	restore := d.takeScopedRestorations(d.batch.subDepth())
	return restore.run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		if err != nil {
			return d.reportCommandError(err, false)
		}
		return d.startBatchHandler(command, resume)
	})
}

func (d *dosShell) startBatchHandler(command string, resume func() msx.TrapDisposition) msx.TrapDisposition {
	batch := d.batch
	// The interrupted line can leave an inactive IFF on the stack. Give
	// the handler its own branches and restore the interrupted branches
	// when it returns to the saved position.
	branches, resumeAt := batch.branches, batch.position
	scope := &dosCommandScope{
		steps:         []dosCommandStep{{line: command}},
		handlingEvent: true,
		silent:        true,
		resume:        resume,
		restore: dosRestorations{restoreShellState(func() error {
			if batch.position == resumeAt {
				batch.branches = branches
			}
			return nil
		})},
	}
	if !d.pushCommandScope(scope) {
		return d.reportCommandError(localize.New("Too many nested command groups"), false)
	}
	batch.branches = nil
	return d.DOSConsole.ResumeShell()
}
