package main

import (
	"errors"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const maxSubroutineDepth = 8

type dosSubroutine struct {
	position int
	loop     *dosLoop
}

func (b *dosBatch) suspendedLoop() *dosLoop {
	if b == nil || len(b.subroutines) == 0 {
		return nil
	}
	return b.subroutines[len(b.subroutines)-1].loop
}

func (d *dosShell) missingBatchLabel() msx.TrapDisposition {
	err := localize.New("Label not found")
	if d.batchErrorHandler().command != "" {
		return d.commandError(err)
	}
	return d.finishCommandBatches(false, func(closeErr error) msx.TrapDisposition {
		return d.reportCommandError(errors.Join(err, closeErr), false)
	})
}

func (d *dosShell) gosub(label string) msx.TrapDisposition {
	if d.directPipeStage() {
		return d.pipelineError(localize.New("GOSUB cannot be a pipeline stage"))
	}
	batch := d.batch
	if len(batch.subroutines) >= maxSubroutineDepth {
		return d.commandError(localize.New("Too many nested GOSUB calls"))
	}
	position := batch.position
	if !batch.jump(label) {
		return d.missingBatchLabel()
	}
	batch.subroutines = append(batch.subroutines, dosSubroutine{position: position, loop: d.loop})
	return d.ResumeShell()
}

func (d *dosShell) returnFromSubroutine(args []string) msx.TrapDisposition {
	if d.directPipeStage() {
		return d.pipelineError(localize.New("RETURN cannot be a pipeline stage"))
	}
	batch := d.batch
	depth := len(batch.subroutines)
	if depth == 0 {
		return d.ResumeShell()
	}
	if len(args) == 0 {
		batch.position = batch.subroutines[depth-1].position
	} else if !batch.jump(args[0]) {
		return d.missingBatchLabel()
	}
	restore := append(d.takeScopedRestorations(depth), d.loopRestorations(batch.suspendedLoop())...)
	return restore.run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		batch.subroutines = batch.subroutines[:depth-1]
		if len(args) == 0 {
			if err != nil {
				return d.commandError(err)
			}
			return d.completeDOSCommand(dosSuccess)
		}
		// A return to an explicit label leaves the caller's loop like GOTO.
		restore := append(d.detachBatchScopes(depth-1), d.loopRestorationsForJump()...)
		return restore.run(d.AwaitHostIO, func(closeErr error) msx.TrapDisposition {
			if err := errors.Join(err, closeErr); err != nil {
				return d.commandError(err)
			}
			return d.completeDOSCommand(dosSuccess)
		})
	})
}
