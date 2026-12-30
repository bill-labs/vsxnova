package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/guestenv"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
	"go.one-one.info/vsxnova/vsx"
)

const (
	maxBatchSize = 64 * 1024
	dosSuccess   = 0
	dosFailure   = 1
)

var errBadDOSCommand = localize.New("Bad command or file name")

type dosShell struct {
	vsx.DOSConsole
	ctx                 context.Context
	files               *dosfs.Files
	codec               *msxtext.Codec
	listing             func() error
	batch               *dosBatch
	submit              *cpmSubmission
	loop                *dosLoop
	excluded            map[dosLocation]bool
	exceptDepth         int
	commandRedirect     dosRestorations
	storage             *vsxStorage
	history             *commandHistory
	escape              *escapeMode
	aliases             map[string]string
	commandScope        *dosCommandScope
	started             bool
	bootDrive           byte
	errorLevel          byte
	commandStatus       byte
	programStatus       byte
	internalStatus      byte
	transfer            *dosTransfer
	delay               *dosDelay
	timers              [3]dosTimer
	previousDOSLocation string
	commandFinished     func(byte) msx.TrapDisposition
}

func attachVSX(ctx context.Context, m *msx.Machine, roms msx.ROMSet, opts vsx.Options) (*vsx.Service, error) {
	return attachVSXWithStorage(ctx, m, roms, opts, nil, &commandHistory{}, nil)
}

func attachVSXWithStorage(ctx context.Context, m *msx.Machine, roms msx.ROMSet, opts vsx.Options, storage *vsxStorage, history *commandHistory, escape *escapeMode) (*vsx.Service, error) {
	if storage != nil && storage.shellFiles != nil {
		opts.Roots = storage
	}
	if escape != nil {
		opts.StartConsole = escape.startConsole
	}
	opts.BasicCommand = func(basic vsx.BASICCommandContext, line string, done func(error) msx.TrapDisposition) msx.TrapDisposition {
		output, err := basicCommand(basic, opts.Codec, line)
		if err != nil {
			return done(err)
		}
		data, err := opts.Codec.EncodeUTF8(output)
		if err != nil {
			return done(err)
		}
		return pageConsoleOutput(basic, opts.Codec, bytes.NewReader(data), func(err error) msx.TrapDisposition {
			if errors.Is(err, errOutputStopped) {
				err = nil
			}
			return done(err)
		})
	}
	shell := func(console vsx.DOSConsole) vsx.DOSShell {
		return &dosShell{DOSConsole: console, ctx: ctx, files: console.DriveFiles(), codec: opts.Codec,
			storage: storage, history: history, escape: escape}
	}
	if roms.VSX == nil {
		opts.FallbackShell = shell
		return vsx.Attach(ctx, m, roms.Disk, opts)
	}
	if roms.CBIOS != nil {
		opts.BootROMEntry = roms.CBIOS.DOSBoot
		opts.CBIOS = roms.CBIOS
	}
	return vsx.AttachStandalone(ctx, m, opts, shell)
}

func (d *dosShell) Close() error {
	err := errors.Join(d.closeListing(), d.takeCommandRestorations().close())
	if d.transfer != nil {
		err = errors.Join(err, d.transfer.cleanup())
	}
	for d.batch != nil {
		err = errors.Join(err, d.batchRestorations().close())
	}
	restore := append(d.detachBatchScopes(0), d.loopRestorations(nil)...)
	return errors.Join(err, restore.close())
}

func (d *dosShell) Run() msx.TrapDisposition {
	if d.delay != nil {
		return d.runDelay()
	}
	if scope := d.commandScope; scope != nil && scope.batch == d.batch &&
		scope.loop == d.loop && scope.subDepth == d.batch.subDepth() {
		return d.runCommandScope(scope)
	}
	if loop := d.loop; loop != nil && loop.do == nil && loop.batch == d.batch && loop != d.batch.suspendedLoop() {
		return d.runFor(loop)
	}
	if d.batch != nil {
		if handler := d.batchBreakHandler(); handler != "" && d.batch.position < len(d.batch.lines) {
			return d.PollBreak(false, func(key byte) msx.TrapDisposition {
				if key == 3 {
					return d.consoleMessage("^C\r\n", func() msx.TrapDisposition {
						return d.handleKeyboardBreak(key, nil, d.runBatchLine)
					})
				}
				return d.runBatchLine()
			})
		}
		return d.runBatchLine()
	}
	if !d.started {
		return d.startInteractive()
	}
	if d.commandFinished != nil {
		done := d.commandFinished
		d.commandFinished = nil
		return done(d.commandStatus)
	}
	if d.submit != nil {
		return d.runCPMSubmit()
	}
	return d.readPrompt(func(prompt []byte) msx.TrapDisposition {
		options := vsx.CommandInput{Prompt: prompt, History: d.history.entries, Complete: d.complete}
		return d.ReadCommand(options, func(line []byte) msx.TrapDisposition {
			text, err := d.codec.DecodeBIOS(line)
			if err != nil {
				return d.commandError(err)
			}
			d.history.add(text)
			return d.execute(text)
		})
	})
}

func (d *dosShell) runBatchLine() msx.TrapDisposition {
	if line, ok := d.batch.next(); ok {
		return d.executeBatchLine(line)
	}
	return d.batchRestorations().run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		if err != nil {
			return d.reportCommandError(err, false)
		}
		return d.ResumeShell()
	})
}

func (d *dosShell) startInteractive() msx.TrapDisposition {
	d.started = true
	d.bootDrive = d.DefaultDrive()
	version := "DOS1"
	if d.DOS2() {
		version = "DOS2"
	}
	if d.Compatibility() == "CPM22" {
		version = "CP/M 2.2"
	}
	banner := "\r\nVirtual System Executive\r\n\r\n" + d.format("%s compatibility mode\r\n\r\n", version)
	startup, err := d.lookupVariable(guestenv.AutoStart)
	if err != nil {
		return d.message(banner, func() msx.TrapDisposition { return d.commandError(err) })
	}
	if startup != "" {
		return d.message(banner, func() msx.TrapDisposition {
			return d.loadProgram(startup, nil, "", false, func(err error) msx.TrapDisposition {
				return d.commandError(localize.Errorf("%s %s: %w", guestenv.AutoStart, startup, err))
			})
		})
	}
	date, err := calendarCommand(d.Clock(), d.Columns(), consoleCalendarObserver(d.DOSConsole), d.codec, "DATE", nil)
	if err != nil {
		date = d.errorText(err) + "\r\n"
	}
	return d.message(banner+date, d.ResumeShell)
}

func (d *dosShell) RunCommand(line []byte, finished func(byte) msx.TrapDisposition) msx.TrapDisposition {
	d.started, d.bootDrive, d.commandFinished = true, d.DefaultDrive(), finished
	text, err := d.codec.DecodeBIOS(line)
	if err != nil {
		return d.commandError(err)
	}
	return d.execute(text)
}

func (d *dosShell) message(text string, next func() msx.TrapDisposition) msx.TrapDisposition {
	return d.writeOutput(d.encodeMessage(text), next)
}

func (d *dosShell) consoleMessage(text string, next func() msx.TrapDisposition) msx.TrapDisposition {
	return d.Output(d.encodeMessage(text), next)
}

func (d *dosShell) encodeMessage(text string) []byte {
	return encodeConsoleMessage(d.codec, text)
}

func (d *dosShell) text(source string) string {
	return msxtext.MessagePunctuation(localize.Text(string(d.codec.Locale()), source))
}

func (d *dosShell) format(source string, args ...any) string {
	return fmt.Sprintf(d.text(source), args...)
}

func (d *dosShell) errorText(err error) string {
	return msxtext.MessagePunctuation(localize.ErrorText(string(d.codec.Locale()), err))
}

func encodeConsoleMessage(codec *msxtext.Codec, text string) []byte {
	data, err := codec.EncodeUTF8(text)
	if err != nil {
		fallback := localize.Text(string(codec.Locale()), "Invalid text\r\n")
		data, err = codec.EncodeUTF8(fallback)
		if err != nil {
			return []byte("Invalid text\r\n")
		}
	}
	return data
}

func (d *dosShell) commandError(err error) msx.TrapDisposition {
	return d.reportCommandError(err, true)
}

func (d *dosShell) reportCommandError(err error, handle bool) msx.TrapDisposition {
	message := d.errorText(err)
	status := dos2.Status(dosFailure)
	switch {
	case errors.Is(err, errBadDOSCommand):
		status = dos2.BadCommand
	case errors.Is(err, fs.ErrNotExist):
		status = dos2.NoFile
		message = d.text("File not found")
		if errors.Unwrap(err) != nil {
			message += ": " + d.errorText(err)
		}
	default:
		errors.As(err, &status)
	}
	var handler dosBatchErrorHandler
	if handle && status != dos2.ControlC {
		handler = d.batchErrorHandler()
	}
	done := func() msx.TrapDisposition {
		d.errorLevel = dosFailure
		return d.finishDOSCommand(byte(status), handler.command)
	}
	if handler.quiet {
		return done()
	}
	data := d.encodeMessage(message + "\r\n")
	return d.WriteRedirectedError(data, func(redirected bool, redirectErr error) msx.TrapDisposition {
		if redirectErr != nil {
			d.stopPipeline()
			handler = dosBatchErrorHandler{}
			return d.consoleMessage(d.errorText(err)+"\n"+d.errorText(redirectErr)+"\r\n", done)
		}
		if redirected {
			return done()
		}
		return d.Output(data, done)
	})
}

func (d *dosShell) completeCommand(status byte) msx.TrapDisposition {
	d.errorLevel = status
	return d.completeDOSCommand(status)
}

func (d *dosShell) completeProgram(result vsx.ProgramExit) msx.TrapDisposition {
	d.programStatus, d.errorLevel = result.Status, result.Status
	if result.CPMSubmit && d.batch == nil && d.commandFinished == nil {
		location, err := d.cpmQueueLocation()
		if err != nil {
			return d.commandError(err)
		}
		d.submit = &cpmSubmission{location, d.files.VolumeRevision(location.drive)}
	}
	if result.Interrupted {
		return d.handleKeyboardBreak(3, nil, func() msx.TrapDisposition { return d.finishCommand(result.Status, "") })
	}
	if result.Status == byte(dos2.ControlC) {
		d.commandStatus = result.Status
		return d.ResumeShell()
	}
	return d.finishCommand(result.Status, "")
}

// Keep IF ERRORLEVEL's existing rules while recording the status exposed by
// the DOS2 command processor, including successful ECHO and DOS2 errors.
func (d *dosShell) completeDOSCommand(status byte) msx.TrapDisposition {
	return d.finishDOSCommand(status, "")
}

func (d *dosShell) finishDOSCommand(status byte, handler string) msx.TrapDisposition {
	d.internalStatus = status
	return d.finishCommand(status, handler)
}

func (d *dosShell) finishCommand(status byte, handler string) msx.TrapDisposition {
	d.commandStatus = status
	switch dos2.Status(status) {
	case dos2.ControlC, dos2.DiskError, dos2.InputError, dos2.OutputError:
		d.stopPipeline()
	}
	resume := func() msx.TrapDisposition {
		if handler != "" {
			return d.runBatchHandler(handler, nil)
		}
		return d.ResumeShell()
	}
	if dos2.Status(status) != dos2.ControlC {
		return resume()
	}
	restore := d.takeScopedRestorations(d.batch.subDepth())
	return restore.run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		return d.cancelLoopRestorations().run(d.AwaitHostIO, func(loopErr error) msx.TrapDisposition {
			if err := errors.Join(err, loopErr); err != nil {
				return d.commandError(err)
			}
			return resume()
		})
	})
}

func (d *dosShell) commandResult(text string, status byte) msx.TrapDisposition {
	return d.builtinOutput(text, false, func() msx.TrapDisposition { return d.completeCommand(status) })
}

func (d *dosShell) pagesConsole(explicit bool) bool {
	return !d.CommandOutputRedirected() && (explicit || d.batch == nil)
}

func (d *dosShell) builtinOutput(text string, explicit bool, next func() msx.TrapDisposition) msx.TrapDisposition {
	if text == "" || !d.pagesConsole(explicit) {
		return d.message(text, next)
	}
	return pageConsoleOutput(d.DOSConsole, d.codec, bytes.NewReader(d.encodeMessage(text)), func(err error) msx.TrapDisposition {
		if errors.Is(err, errOutputStopped) {
			return d.stopPagedOutput(err)
		}
		if err != nil {
			return d.commandError(err)
		}
		return next()
	})
}

func (d *dosShell) stopOutput(key byte) msx.TrapDisposition {
	return d.handleKeyboardBreak(key, nil, func() msx.TrapDisposition {
		d.errorLevel = dosFailure
		return d.completeDOSCommand(byte(dos2.ControlC))
	})
}

func (d *dosShell) execute(line string) msx.TrapDisposition {
	return d.executeLine(line, false)
}

func (d *dosShell) executeLine(line string, silent bool) msx.TrapDisposition {
	line = strings.TrimSpace(line)
	batch := d.batch
	if batch != nil {
		var quiet bool
		line, quiet = strings.CutPrefix(line, "@")
		silent = silent || quiet
		if batch.labelLine(line) {
			return d.ResumeShell()
		}
	}
	steps, err := d.splitSequence(line)
	if err != nil {
		if batch != nil && len(batch.branches) > 0 && batch.branches[len(batch.branches)-1] != branchSelected && batch.branchCommand(line) == "" {
			return d.ResumeShell()
		}
		return d.commandError(err)
	}
	if len(steps) != 0 {
		return d.startSequence(steps, vsx.DOSRedirection{}, d.commandAliases(), silent)
	}
	if batch != nil {
		line = batch.branchCommand(line)
		if line == "" {
			return d.ResumeShell()
		}
		if name, tail := cutBatchControlWord(line); name == "ELSEIFF" {
			return d.elseIfCommand(tail, func(command string, run bool, err error) msx.TrapDisposition {
				if err != nil {
					return d.commandError(err)
				}
				if !run || command == "" {
					return d.ResumeShell()
				}
				return d.executeLine(command, silent)
			})
		}
	}
	if result, ok := d.runRawPipeline(line, silent, nil); ok {
		return result
	}
	return withDOSExpansion(d, dosExpansionUsesFiles(line), func(options dosExpandOptions) (string, error) {
		return options.line(line)
	}, func(expanded string, err error) msx.TrapDisposition {
		if err != nil {
			if batch != nil {
				if name, _ := cutBatchControlWord(line); name == "IFF" {
					batch.branches = append(batch.branches, branchBlocked)
				}
			}
			return d.commandError(err)
		}
		line = expanded
		if batch != nil {
			if !silent {
				line, silent = strings.CutPrefix(strings.TrimSpace(line), "@")
			}
			line = strings.TrimSpace(line)
			if line == "" || batch.labelLine(line) {
				return d.ResumeShell()
			}
			if batch.echo && !silent {
				return d.echoBatchLine(line, func() msx.TrapDisposition {
					return d.dispatch(line, vsx.DOSRedirection{})
				})
			}
		}
		return d.dispatch(line, vsx.DOSRedirection{})

	})
}

func (d *dosShell) echoBatchLine(line string, run func() msx.TrapDisposition) msx.TrapDisposition {
	return d.consoleMessage(fmt.Sprintf("%c>%s\r\n", 'A'+d.DefaultDrive(), line), run)
}

func (d *dosShell) dispatch(line string, redirects vsx.DOSRedirection) msx.TrapDisposition {
	return d.dispatchWithAliases(line, redirects, d.commandAliases())
}

func (d *dosShell) dispatchWithAliases(line string, redirects vsx.DOSRedirection, aliases map[string]bool) msx.TrapDisposition {
	if d.batch != nil {
		line = d.batch.branchCommand(line)
		if line == "" {
			return d.ResumeShell()
		}
	}
	line = strings.TrimLeftFunc(line, unicode.IsSpace)
	bypass := strings.HasPrefix(line, "*")
	if bypass {
		line = strings.TrimLeftFunc(line[1:], unicode.IsSpace)
	}
	name, tail := cutBatchWord(line)
	key := strings.ToUpper(name)
	block := key == "IFF" && d.batch != nil
	if _, aliased := d.commandAlias(key, bypass); !aliased {
		switch key {
		case "REM":
			return d.completeDOSCommand(dosSuccess)
		case "FOR":
			return d.startFor(tail, redirects)
		case "GLOBAL":
			return d.startGlobal(tail, redirects)
		case "EXCEPT":
			return d.exceptCommand(tail, redirects)
		case "ON":
			if d.batch != nil {
				return d.setBatchHandler(tail, redirects)
			}
		case "IF", "IFF":
			if key == "IFF" && !block {
				break
			}
			return d.conditionalCommand(tail, block, func(command string, run bool, err error) msx.TrapDisposition {
				if err != nil {
					return d.commandError(err)
				}
				if !run || command == "" {
					return d.ResumeShell()
				}
				return d.dispatchWithAliases(command, redirects, aliases)
			})
		case "ALIAS":
			first, _ := cutBatchWord(tail)
			if !strings.EqualFold(unquoteDOSValue(first), "/R") && strings.Contains(tail, "=") {
				return d.aliasCommand(tail)
			}
		case "SET":
			if _, value, ok := quotedPromptAssignment(tail); ok {
				return d.setVariable("PROMPT", value)
			}
		}
	}
	if d.DOS2() && strings.ContainsAny(line, "<>|") {
		mode, err := d.lookupVariable("REDIR")
		if err != nil {
			return d.commandError(err)
		}
		if !strings.EqualFold(mode, "OFF") {
			line, err = splitDOSRedirections(line, &redirects, false)
			if err != nil {
				return d.pipelineError(err)
			}
			if strings.ContainsRune(line, '|') {
				stages, err := splitDOSPipeline(line)
				if err != nil {
					return d.commandError(err)
				}
				if len(stages) != 0 {
					if bypass {
						stages[0].line = "*" + stages[0].line
					}
					return d.startPipeline(stages, redirects, aliases, false)
				}
			}
			name, _ = cutBatchWord(line)
			key = strings.ToUpper(name)
		}
	}
	if strings.HasPrefix(line, "(") {
		body, tail, ok := splitDOSGroup(line)
		if !ok || strings.TrimSpace(tail) != "" || strings.TrimSpace(body) == "" {
			return d.commandError(localize.New("Use (command [^ command ...])"))
		}
		return d.startSequence([]dosCommandStep{{line: body}}, redirects, aliases, true)
	}
	if body, ok := d.commandAlias(key, bypass); ok {
		if aliases[key] || len(aliases) == maxAliasDepth {
			return d.commandError(localize.Errorf("Alias expansion loop or nesting limit: %s", key))
		}
		if aliases == nil {
			aliases = make(map[string]bool)
		}
		aliases[key] = true
		steps, err := d.splitSequence(body)
		if err != nil {
			return d.commandError(err)
		}
		if len(steps) != 0 || strings.HasPrefix(body, "(") || hasDOSPipe(body) {
			bound, err := bindCompoundAlias(body, name, line[len(name):])
			if err != nil {
				return d.commandError(err)
			}
			return d.startSequence([]dosCommandStep{{line: bound}}, redirects, aliases, true)
		}
		return withDOSExpansion(d, dosExpansionUsesFiles(body), func(options dosExpandOptions) (string, error) {
			return expandDOSAlias(body, name, line[len(name):], options.loop, options.env)
		}, func(expanded string, err error) msx.TrapDisposition {
			if err != nil {
				return d.commandError(err)
			}
			return d.dispatchWithAliases(expanded, redirects, aliases)
		})
	}
	words, tail, err := splitDOSCommand(line)
	if err != nil {
		return d.commandError(err)
	}
	if len(words) == 0 {
		return d.ResumeShell()
	}
	return d.withCommandRedirection(redirects, func() msx.TrapDisposition { return d.dispatchCommand(words, tail) })
}

func (d *dosShell) dispatchCommand(words []string, tail string) msx.TrapDisposition {
	name, args := strings.ToUpper(words[0]), words[1:]
	if name == "ERA" && d.Compatibility() == "CPM22" {
		name = "ERASE"
	}
	if name == "CALL" && len(args) > 0 {
		switch programExtension(args[0]) {
		case ".BAT", ".BTM", ".COM":
			_, targetTail, _ := splitDOSCommand(tail)
			return d.program(args[0], args[1:], targetTail, true)
		}
	}
	if result, ok := consoleBuiltin(d.DOSConsole, d.codec, name, args, tail, func(text string, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		return d.commandResult(text, dosSuccess)
	}); ok {
		return result
	}
	if len(args) == 0 {
		if drive, ok := vbdosDrive(name); ok {
			if !d.files.Available(drive) {
				return d.commandError(localize.Errorf("Invalid drive"))
			}
			d.SetDrive(byte(drive))
			return d.completeCommand(dosSuccess)
		}
	}
	if !d.hasDOSBuiltin(name) {
		return d.program(words[0], args, tail, false)
	}
	switch name {
	case "USER":
		if len(args) != 1 {
			return d.commandError(localize.New("Syntax error"))
		}
		user, err := strconv.ParseUint(args[0], 10, 4)
		if err != nil {
			return d.commandError(localize.New("Syntax error"))
		}
		d.SetCPMUser(byte(user))
		return d.completeDOSCommand(dosSuccess)
	case "SAVE":
		return d.saveCPM(args)
	case "ALIAS":
		if len(args) != 0 && strings.EqualFold(args[0], "/R") {
			return d.loadAliases(args[1:])
		}
		return d.aliasCommand(strings.TrimSpace(tail))
	case "UNALIAS":
		return d.unaliasCommand(tail)
	case "REM":
		return d.completeDOSCommand(dosSuccess)
	case "ECHO", "ECHO.":
		finish := func() msx.TrapDisposition { return d.completeDOSCommand(dosSuccess) }
		if d.batch != nil && (strings.EqualFold(strings.TrimSpace(tail), "ON") || strings.EqualFold(strings.TrimSpace(tail), "OFF")) {
			d.batch.echo = strings.EqualFold(strings.TrimSpace(tail), "ON")
			return finish()
		}
		return d.builtinOutput(strings.TrimLeftFunc(tail, unicode.IsSpace)+"\r\n", false, finish)
	case "ECHOS", "ECHOS.":
		// Discard the command separator but keep any additional spaces.
		_, separator := utf8.DecodeRuneInString(tail)
		return d.builtinOutput(tail[separator:], false, func() msx.TrapDisposition { return d.completeDOSCommand(dosSuccess) })
	case "TEXT", "ENDTEXT":
		return d.commandError(localize.New("TEXT and ENDTEXT require their own batch lines"))
	case "PRINT":
		return d.printCommand(tail)
	case "WHICH":
		return d.whichCommand(tail)
	case "HISTORY":
		paged := len(args) == 1 && strings.EqualFold(args[0], "/P")
		if len(args) != 0 && !paged {
			return d.commandError(localize.New("Use HISTORY [/P]"))
		}
		text := ""
		if len(d.history.entries) != 0 {
			text = strings.Join(d.history.entries, "\r\n") + "\r\n"
		}
		return d.builtinOutput(text, paged, func() msx.TrapDisposition {
			return d.completeCommand(dosSuccess)
		})
	case "BASIC":
		if len(args) <= 1 {
			if d.activePipeline() != nil {
				return d.pipelineError(localize.New("BASIC cannot run in a pipeline"))
			}
			var program string
			if len(args) == 1 {
				program = args[0]
			}
			return d.takeCommandRestorations().run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
				if err != nil {
					return d.commandError(err)
				}
				return d.ReturnToBASIC(program)
			})
		}
	case "COMPAT":
		if current := d.Compatibility(); current != "" {
			if len(args) == 0 {
				return d.commandResult(current+"\r\n", dosSuccess)
			}
			if len(args) != 1 {
				return d.commandError(localize.New("Use COMPAT DOS1, DOS2 or CPM22"))
			}
			if d.batch != nil || d.activePipeline() != nil || d.commandRedirect != nil {
				return d.commandError(localize.New("Finish the current command before changing compatibility"))
			}
			return d.SetCompatibility(args[0], func(err error) msx.TrapDisposition {
				if err != nil {
					return d.commandError(err)
				}
				d.files = d.DriveFiles()
				return d.commandResult(d.Compatibility()+"\r\n", dosSuccess)
			})
		}
	case "CLS":
		if len(args) == 0 {
			return d.Output([]byte{12}, func() msx.TrapDisposition { return d.completeDOSCommand(dosSuccess) })
		}
	case "VERIFY":
		switch mode := strings.ToUpper(strings.TrimSpace(tail)); mode {
		case "":
			state := "OFF"
			if d.DiskVerify() {
				state = "ON"
			}
			return d.commandResult(d.format("VERIFY is %s\r\n", state), dosSuccess)
		case "ON", "OFF":
			d.SetDiskVerify(mode == "ON")
			return d.completeDOSCommand(dosSuccess)
		default:
			return d.commandError(errors.New(dosFileHelp["VERIFY"]))
		}
	case "VER":
		if len(args) == 0 {
			return d.commandResult(d.text("MSX-DOS kernel version 2.20\r\nMSX-DOS command version 2.20\r\n"), dosSuccess)
		}
	case "DRVMAP":
		if d.storage != nil {
			text, err := d.storage.drvmap(string(d.codec.Locale()), args)
			if err != nil {
				return d.commandError(err)
			}
			return d.commandResult(text, dosSuccess)
		}
	case "SET":
		return d.setCommand(tail)
	case "UNSET":
		return d.unsetCommand(args)
	case "SETLOCAL", "ENDLOCAL":
		return d.localCommand(name, args)
	case "INPUT", "INKEY":
		return d.inputCommand(name, tail)
	case "PAUSE":
		return d.pauseCommand(tail)
	case "DELAY":
		return d.delayCommand(args)
	case "TIMER":
		return d.timerCommand(args)
	case "PATH":
		return d.pathCommand(tail)
	case "DIR", "DIRB", "COPY", "XCOPY", "MOVE", "DEL", "ERASE":
		return d.fileRangeCommand(name, args, tail)
	case "FREE":
		return d.freeCommand(args)
	case "TOUCH":
		return d.touchCommand(args)
	case "TREE":
		return d.tree(args)
	case "FFIND":
		return d.findFiles(tail)
	case "ATTRIB", "ATDIR":
		return d.attributeFiles(name, tail)
	case "DESCRIBE":
		return d.describeCommand(tail)
	case "TYPE", "LIST":
		if len(args) == 1 {
			return d.typeFile(args[0], name == "LIST")
		}
	case "TEE":
		return d.teeCommand(args)
	case "BLOAD":
		return d.binaryLoad(args)
	case "CONCAT":
		return d.concatCommand(tail)
	case "REN", "RENAME":
		return d.renameFiles(args)
	case "RNDIR", "MVDIR":
		return d.changeDirectories(name, tail)
	case "SELECT":
		return d.selectCommand(tail)
	case "HELP":
		if len(args) == 0 {
			return d.builtinOutput(d.text("Files: DIR COPY MOVE VERIFY REN DEL MD RD TREE FFIND TYPE LIST ATTRIB BLOAD\r\nSELECT marks files for COPY, MOVE or DEL.\r\nSee HELP BATCH and HELP COMPOUND.\r\n"), false, func() msx.TrapDisposition {
				return d.completeDOSCommand(dosSuccess)
			})
		}
		if len(args) == 1 {
			topic := strings.ToUpper(args[0])
			if slices.Contains(cpmCommandNames, topic) && !d.hasDOSBuiltin(topic) {
				return d.commandError(localize.Errorf("No help for %s", args[0]))
			}
			if help, ok := dosFileHelp[topic]; ok {
				return d.builtinOutput(d.text(help)+"\r\n", false, func() msx.TrapDisposition { return d.completeDOSCommand(dosSuccess) })
			}
			return d.commandError(localize.Errorf("No help for %s", args[0]))
		}
	case "CD", "CHDIR":
		return d.navigateDirectory(args, false, d.directoryResult)
	case "MD", "MKDIR":
		if len(args) != 1 || args[0] == "" {
			return d.commandError(localize.Errorf("Specify a directory for %s", name))
		}
		return d.makeDirectory(args[0])
	case "RD", "RMDIR":
		return d.removeDirectory(args)
	case "CDD", "PUSHD", "POPD":
		return d.directoryStackCommand(name, args)
	case "CDPATH":
		return d.cdPathCommand(tail)
	case "DO", "ENDDO", "SWITCH", "ENDSWITCH":
		return d.commandError(localize.Errorf("%s requires its own batch line", name))
	case "LEAVE", "ITERATE":
		return d.controlDo(name, args)
	case "GOTO":
		if label, ok := d.batch.targetLabel(tail, args); ok {
			if d.batch.jump(label) {
				restore := append(d.takeScopedRestorations(d.batch.subDepth()), d.loopRestorationsForJump()...)
				return restore.run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
					if err != nil {
						return d.commandError(err)
					}
					return d.completeDOSCommand(dosSuccess)
				})
			}
			return d.missingBatchLabel()
		}
	case "GOSUB", "RETURN":
		if label, ok := d.batch.targetLabel(tail, args); ok {
			if name == "GOSUB" {
				return d.gosub(label)
			}
			return d.returnFromSubroutine([]string{label})
		}
		if name == "RETURN" && len(args) == 0 {
			return d.returnFromSubroutine(nil)
		}
	case "END", "QUIT", "CANCEL":
		return d.exitBatch(name, args)
	case "SHIFT":
		if d.batch != nil {
			return d.shiftBatch(args)
		}
	default:
		return d.program(words[0], args, tail, false)
	}
	return d.commandError(localize.Errorf("Syntax error"))
}

func (d *dosShell) shiftBatch(args []string) msx.TrapDisposition {
	at := 0
	if len(args) != 0 {
		if len(args) != 1 || !strings.HasPrefix(args[0], "/") {
			return d.commandError(localize.New("Use SHIFT [/n]"))
		}
		index, err := strconv.ParseUint(args[0][1:], 10, 8)
		if err != nil {
			return d.commandError(localize.New("Use SHIFT [/n]"))
		}
		at = int(index)
	}
	batch := d.batch
	if at < len(batch.args) && (at > 0 || len(batch.args) > 1) {
		batch.args = slices.Delete(batch.args, at, at+1)
		batch.rawArgs = slices.Delete(batch.rawArgs, at, at+1)
	}
	return d.completeDOSCommand(dosSuccess)
}

func programExtension(name string) string {
	return strings.ToUpper(path.Ext(strings.ReplaceAll(name, "\\", "/")))
}

func (d *dosShell) program(name string, args []string, tail string, nested bool) msx.TrapDisposition {
	return d.loadProgram(name, args, tail, nested, d.programError)
}

func (d *dosShell) launchProgram(program dosProgramFile, data []byte, args []string, tail string, nested bool,
	excluded map[dosLocation]bool) msx.TrapDisposition {
	name := program.name
	if programExtension(name) == ".COM" {
		if tail == "" && len(args) != 0 {
			tail = " " + strings.Join(args, " ")
		}
		return d.startCOM(program.entry.location, data, tail, args)
	}
	if d.directPipeStage() {
		return d.pipelineError(localize.New("Batch files cannot be piped directly"))
	}
	if end := bytes.IndexByte(data, 0x1a); end >= 0 {
		data = data[:end]
	}
	btm := programExtension(name) == ".BTM"
	source, err := decodeDOSBatchLines(data, btm, d.codec)
	if err != nil {
		return d.commandError(err)
	}
	echo, err := d.lookupVariable("ECHO")
	if err != nil {
		return d.commandError(err)
	}
	var parent *dosBatch
	if d.batch != nil {
		parent = d.batch.parent // direct .BAT invocation chains to the next batch
		if nested {
			parent = d.batch
		}
	}
	depth := 0
	for b := parent; b != nil; b = b.parent {
		depth++
	}
	if depth >= 8 {
		return d.commandError(localize.Errorf("Too many nested batch files"))
	}
	rawArgs := []string{name}
	for len(rawArgs) <= len(args) {
		word, rest, err := nextDOSWord(tail)
		if err != nil || word == "" {
			rawArgs = append(rawArgs, args[len(rawArgs)-1:]...)
			break
		}
		rawArgs, tail = append(rawArgs, word), rest
	}
	launch := func(err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		restore := d.takeCommandRestorations()
		var branches []dosBranch
		if d.batch != nil && !nested {
			restore = slices.Concat(restore, d.detachBatchScopes(0), d.batch.restore)
			branches = d.batch.branches // a chained batch continues at the current IFF level
		}
		if excluded == nil {
			excluded = d.fileExclusions()
		}
		d.batch = &dosBatch{
			dosBatchSource: source,
			parent:         parent, args: append([]string{name}, args...), rawArgs: rawArgs,
			btm: btm, echo: strings.EqualFold(echo, "ON") || echo == "" && !btm,
			restore:  restore,
			branches: branches,
			excluded: excluded,
		}
		return d.ResumeShell()
	}
	if d.batch == nil || nested {
		return launch(nil)
	}
	return d.loopRestorations(nil).run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		if err != nil {
			return launch(err)
		}
		return d.localRestorations(d.batch, len(d.batch.locals)).run(d.AwaitHostIO, launch)
	})
}

func (d *dosShell) programError(err error) msx.TrapDisposition {
	if errors.Is(err, fs.ErrNotExist) {
		return d.commandError(errBadDOSCommand)
	}
	return d.commandError(err)
}

func (d *dosShell) startCOM(program dosLocation, code []byte, tail string, args []string) msx.TrapDisposition {
	if len(code) == 0 {
		return d.commandError(localize.Errorf("Empty COM program"))
	}
	codec := d.codec
	if !d.DOS2() {
		tail = strings.ToUpper(tail)
	}
	buffer := make([]byte, 0, len(tail))
	for _, r := range tail {
		glyph, ok := codec.Glyph(r)
		if !ok || glyph < 0x20 || glyph == 0x7f {
			return d.commandError(localize.Errorf("Invalid command tail"))
		}
		buffer = append(buffer, glyph)
	}
	if len(buffer) > vsx.DOSCommandTailLimit {
		return d.commandError(localize.Errorf("Command tail exceeds 126 bytes"))
	}
	var fcbs [2][12]byte
	if d.Compatibility() == "CPM22" {
		fcbs = vsx.InitialCPMFCBs(buffer)
	} else {
		for i := range fcbs {
			if i < len(args) {
				fcbs[i] = vsx.InitialFCB(codec, args[i])
			} else {
				fcbs[i] = vsx.InitialFCB(codec, "")
			}
		}
	}
	return d.LaunchCOM(program.String(), code, buffer, fcbs, d.completeProgram)
}

func splitDOSCommand(line string) ([]string, string, error) {
	var words []string
	var tail string
	for {
		word, rest, err := nextDOSWord(line)
		if err != nil {
			return nil, "", err
		}
		if word == "" {
			return words, tail, nil
		}
		if len(words) == 0 {
			tail = rest
		}
		words = append(words, strings.ReplaceAll(word, "\"", ""))
		line = rest
	}
}

// Keep the original quotes in the word and leading spaces in the remainder.
func nextDOSWord(line string) (word, rest string, err error) {
	return nextDOSWordWithSeparators(line, unicode.IsSpace, `"`)
}

func nextDOSWordWithSeparators(line string, separator func(rune) bool, quotes string) (word, rest string, err error) {
	line = strings.TrimLeftFunc(line, separator)
	var quote rune
	for i, r := range line {
		if quote != 0 {
			if r == quote {
				quote = 0
			}
		} else if strings.ContainsRune(quotes, r) {
			quote = r
		} else if separator(r) {
			return line[:i], line[i:], nil
		}
	}
	if quote != 0 {
		return "", "", localize.Errorf("Unterminated quote")
	}
	return line, "", nil
}

func splitDOSList(text, separators string) ([]string, error) {
	return splitDOSWords(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(separators, r)
	}, `"`)
}

func splitDOSWords(text string, separator func(rune) bool, quotes string) ([]string, error) {
	var words []string
	for text != "" {
		word, rest, err := nextDOSWordWithSeparators(text, separator, quotes)
		if err != nil {
			return nil, err
		}
		if word != "" {
			words = append(words, word)
		}
		text = rest
	}
	return words, nil
}

type dosBatch struct {
	dosBatchSource
	parent      *dosBatch
	args        []string
	rawArgs     []string
	doEnds      map[int]int
	switches    map[int]*dosSwitchBlock
	btm         bool
	position    int
	echo        bool
	restore     dosRestorations
	branches    []dosBranch
	subroutines []dosSubroutine
	locals      []dosLocalState
	excluded    map[dosLocation]bool
	onError     string
	onErrorMsg  string
	onBreak     string
}

func (b *dosBatch) next() (string, bool) {
	if b.position >= len(b.lines) {
		return "", false
	}
	line := b.lines[b.position]
	b.position++
	return line, true
}

func (b *dosBatch) targetLabel(tail string, args []string) (string, bool) {
	if b == nil {
		return "", false
	}
	if tail = strings.TrimSpace(tail); b.btm && strings.HasPrefix(tail, "~") {
		return tail, true
	}
	if len(args) == 1 {
		return args[0], args[0] != ""
	}
	return "", false
}

func (b *dosBatch) labelLine(line string) bool {
	return strings.HasPrefix(line, ":") || b.btm && strings.HasPrefix(line, "~")
}

func (b *dosBatch) jump(label string) bool {
	exact := b.btm && strings.HasPrefix(label, "~")
	colon := ":" + strings.TrimPrefix(label, ":")
	for i, line := range b.lines {
		line = strings.TrimSpace(line)
		if exact && line == label || !exact && strings.EqualFold(line, colon) {
			b.position = i + 1
			return true
		}
	}
	return false
}

func vbdosDrive(name string) (int, bool) {
	if len(name) != 2 || name[1] != ':' || name[0] < 'A' || name[0] > 'H' {
		return 0, false
	}
	return int(name[0] - 'A'), true
}
