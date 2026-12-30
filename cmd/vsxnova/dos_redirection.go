package main

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

// Keep the spelling and quotes of COM arguments while removing unquoted
// redirection clauses.
func splitDOSRedirections(line string, redirects *vsx.DOSRedirection, raw bool) (string, error) {
	var command strings.Builder
	start := 0
	for i, ch := range dosLineSyntax(line) {
		if i < start || ch != '<' && ch != '>' {
			continue
		}
		command.WriteString(line[start:i])
		i++
		target := &redirects.Input
		if ch == '>' {
			target = &redirects.Output
			appendOutput := i < len(line) && line[i] == '>'
			if appendOutput {
				i++
			}
			if i < len(line) && line[i] == '&' {
				i++
				if i < len(line) && line[i] == '>' {
					i++
					target = &redirects.Error
					redirects.AppendError = appendOutput
				} else {
					if redirects.Error != "" || redirects.ErrorToOutput {
						return "", localize.New("Duplicate standard-stream redirection")
					}
					redirects.ErrorToOutput = true
				}
			}
			if target == &redirects.Output {
				redirects.Append = appendOutput
			} else if redirects.ErrorToOutput {
				return "", localize.New("Duplicate standard-stream redirection")
			}
		}
		if *target != "" {
			return "", localize.New("Duplicate standard-stream redirection")
		}
		path := strings.TrimLeftFunc(line[i:], unicode.IsSpace)
		i = len(line) - len(path)
		end := len(path)
		for at, ch := range dosLineSyntax(path) {
			r, _ := utf8.DecodeRuneInString(path[at:])
			if strings.ContainsRune("<>|", rune(ch)) || unicode.IsSpace(r) {
				end = at
				break
			}
		}
		if end == 0 {
			return "", localize.New("Redirection requires one filename")
		}
		if raw {
			*target = path[:end]
		} else {
			words, _, err := splitDOSCommand(path[:end])
			if err != nil || len(words) != 1 || words[0] == "" {
				return "", localize.New("Redirection requires one filename")
			}
			*target = words[0]
		}
		start = i + end
	}
	if start == 0 {
		return line, nil
	}
	command.WriteString(line[start:])
	result := strings.TrimSpace(command.String())
	if result == "" {
		return "", localize.New("Redirection requires a command")
	}
	return result, nil
}

func (d *dosShell) writeOutput(data []byte, next func() msx.TrapDisposition) msx.TrapDisposition {
	return d.WriteRedirectedOutput(data, func(redirected bool, err error) msx.TrapDisposition {
		if err != nil {
			if d.transfer != nil {
				err = errors.Join(err, d.transfer.cleanup())
				d.transfer = nil
			}
			d.stopPipeline()
			return d.awaitListingClose(func(closeErr error) msx.TrapDisposition {
				return d.reportCommandError(errors.Join(err, closeErr), false)
			})
		}
		if redirected {
			return next()
		}
		return d.Output(data, next)
	})
}

func (d *dosShell) withCommandRedirection(redirects vsx.DOSRedirection, run func() msx.TrapDisposition) msx.TrapDisposition {
	if !redirects.Active() {
		return run()
	}
	return d.openRedirection(redirects, func(restore vsx.DOSRestore, err error) msx.TrapDisposition {
		if err != nil {
			return d.pipelineError(err)
		}
		d.commandRedirect = dosRestorations{restore}
		return run()
	})
}

func (d *dosShell) openRedirection(redirects vsx.DOSRedirection,
	done func(vsx.DOSRestore, error) msx.TrapDisposition) msx.TrapDisposition {
	// EXCEPT releases this override when the dispatch parks for I/O.
	excluded := d.excluded
	return d.RedirectCommand(redirects, func(restore vsx.DOSRestore, err error) msx.TrapDisposition {
		return d.withExclusions(excluded, func() msx.TrapDisposition { return done(restore, err) })
	})
}

type dosRestorations []vsx.DOSRestore

// Restorations run in stack order. Each one prepares its guest state only
// after the previous scope has completed its file operations.
func (steps dosRestorations) run(await func(func(), func() msx.TrapDisposition) msx.TrapDisposition,
	done func(error) msx.TrapDisposition) msx.TrapDisposition {
	var result error
	var next func() msx.TrapDisposition
	next = func() msx.TrapDisposition {
		for len(steps) != 0 {
			step := steps[0]
			steps = steps[1:]
			work, err := step()
			result = errors.Join(result, err)
			if work != nil {
				var apply func()
				var workErr error
				return await(func() { apply, workErr = work() }, func() msx.TrapDisposition {
					if apply != nil {
						apply()
					}
					result = errors.Join(result, workErr)
					return next()
				})
			}
		}
		return done(result)
	}
	return next()
}

// A stopped shell releases the same scopes inline.
func (steps dosRestorations) close() error {
	var err error
	steps.run(func(work func(), finish func() msx.TrapDisposition) msx.TrapDisposition {
		work()
		return finish()
	}, func(result error) msx.TrapDisposition {
		err = result
		return msx.TrapContinue
	})
	return err
}

func restoreShellState(restore func() error) vsx.DOSRestore {
	return func() (vsx.DOSRestoreWork, error) { return nil, restore() }
}

func (d *dosShell) takeCommandRestorations() dosRestorations {
	restore := d.commandRedirect
	d.commandRedirect = nil
	return restore
}

func (d *dosShell) takeScopedRestorations(depth int) dosRestorations {
	return append(d.takeCommandRestorations(), d.detachBatchScopes(depth)...)
}

func (d *dosShell) batchRestorations() dosRestorations {
	batch := d.batch
	restore := d.detachBatchScopes(0)
	restore = append(restore, d.loopRestorations(nil)...)
	restore = append(restore, restoreShellState(func() error {
		d.batch = batch.parent
		return nil
	}))
	restore = append(restore, batch.restore...)
	return append(restore, d.localRestorations(batch, len(batch.locals))...)
}

func (d *dosShell) finishCommandBatches(all bool, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	return d.takeCommandRestorations().run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		var finish func(error) msx.TrapDisposition
		finish = func(batchErr error) msx.TrapDisposition {
			err = errors.Join(err, batchErr)
			if all && d.batch != nil {
				return d.batchRestorations().run(d.AwaitHostIO, finish)
			}
			return done(err)
		}
		if d.batch == nil {
			return done(err)
		}
		return d.batchRestorations().run(d.AwaitHostIO, finish)
	})
}

func (d *dosShell) ResumeShell() msx.TrapDisposition {
	return d.takeCommandRestorations().run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		if err != nil {
			d.stopPipeline()
			d.errorLevel, d.commandStatus = dosFailure, dosFailure
			d.internalStatus = dosFailure
			return d.consoleMessage(d.errorText(err)+"\r\n", d.DOSConsole.ResumeShell)
		}
		return d.DOSConsole.ResumeShell()
	})
}
