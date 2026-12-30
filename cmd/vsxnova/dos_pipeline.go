package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

// Keep the original file open across command scopes. TEMP may be shared
// with another process that renames or replaces a live spool entry.
type pipeFile struct {
	dosLocation
	handle diskfs.Handle
}

type dosPipeline struct {
	stages   []dosPipeStage
	ends     vsx.DOSRedirection
	raw      bool
	temp     dosLocation
	consumed *pipeFile
	produced *pipeFile
}

type dosPipeStage struct {
	line       string
	mergeError bool
	text       *dosTextBlock
}

func hasDOSPipe(line string) bool {
	for _, ch := range dosLineSyntax(line) {
		if ch == '|' {
			return true
		}
	}
	return false
}

// Redirection clauses have already been removed from the whole command line.
// A pipe keeps their input on the first command and output on the last.
func splitDOSPipeline(line string) ([]dosPipeStage, error) {
	var stages []dosPipeStage
	start := 0
	for i, ch := range dosLineSyntax(line) {
		if ch == '|' {
			merge := i+1 < len(line) && line[i+1] == '&'
			stages = append(stages, dosPipeStage{line: strings.TrimSpace(line[start:i]), mergeError: merge})
			start = i + 1
			if merge {
				start++
			}
		}
	}
	if len(stages) == 0 {
		return nil, nil
	}
	stages = append(stages, dosPipeStage{line: strings.TrimSpace(line[start:])})
	for _, stage := range stages {
		words, _, err := splitDOSCommand(stage.line)
		if err != nil {
			return nil, err
		}
		if len(words) == 0 || words[0] == "" || words[0] == "*" && len(words) == 1 {
			return nil, localize.New("Pipe requires a command on both sides")
		}
	}
	return stages, nil
}

func (d *dosShell) startPipeline(stages []dosPipeStage, ends vsx.DOSRedirection, aliases map[string]bool, raw bool) msx.TrapDisposition {
	temp, err := d.lookupVariable("TEMP")
	if err != nil {
		return d.commandError(err)
	}
	if temp == "" {
		temp = fmt.Sprintf("%c:\\", 'A'+d.bootDrive)
	}
	drive, name, err := d.resolve(temp)
	if err != nil {
		return d.commandError(err)
	}
	ctx, files, excluded := d.ctx, d.files, d.fileExclusions()
	var info diskfs.Info
	return d.AwaitHostIO(func() {
		info, err = files.Stat(ctx, drive, name)
	}, func() msx.TrapDisposition {
		if err != nil {
			return d.commandError(localize.Errorf("TEMP %s: %w", temp, err))
		}
		if !info.IsDir() {
			return d.commandError(localize.Errorf("TEMP %s is not a directory", temp))
		}
		pipeline := &dosPipeline{stages: stages, ends: ends, raw: raw, temp: dosLocation{drive, name}}
		scope := &dosCommandScope{pipeline: pipeline, aliases: aliases}
		if !d.pushCommandScope(scope) {
			return d.commandError(localize.New("Too many nested command groups"))
		}
		scope.excluded = excluded
		return d.DOSConsole.ResumeShell()
	})
}

func (d *dosShell) runPipelineStage() msx.TrapDisposition {
	p := d.commandScope.pipeline
	if len(p.stages) == 0 {
		return d.finishCommandScope(d.commandScope)
	}
	if p.produced == nil {
		return d.runNextPipelineStage(p)
	}
	advance := func(err error) msx.TrapDisposition {
		if err != nil {
			return d.pipelineError(err)
		}
		p.consumed, p.produced = p.produced, nil
		return d.runNextPipelineStage(p)
	}
	if p.consumed == nil {
		return advance(nil)
	}
	return dosRestorations{d.pipeRemoval(p.consumed)}.run(d.AwaitHostIO, advance)
}

func (d *dosShell) runNextPipelineStage(p *dosPipeline) msx.TrapDisposition {
	return d.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return d.consoleMessage("^C\r\n", func() msx.TrapDisposition { return d.stopOutput(key) })
		}
		stage := p.stages[0]
		p.stages = p.stages[1:]
		streams := p.ends
		if !p.raw {
			return d.runExpandedPipelineStage(p, stage, streams)
		}
		var targets []*string
		if len(p.stages) == 0 {
			targets = append(targets, &streams.Output, &streams.Error)
		}
		if p.consumed == nil {
			targets = append(targets, &streams.Input)
		}
		hostIO := dosExpansionUsesFiles(stage.line)
		for _, target := range targets {
			hostIO = hostIO || dosExpansionUsesFiles(*target)
		}
		return withDOSExpansion(d, hostIO, func(options dosExpandOptions) (string, error) {
			line, err := options.part(stage.line)
			if err != nil {
				return "", err
			}
			for _, target := range targets {
				if *target == "" {
					continue
				}
				expanded, err := options.values(*target)
				if err != nil {
					return "", err
				}
				words, _, err := splitDOSCommand(expanded)
				if err != nil || len(words) != 1 || words[0] == "" {
					return "", localize.New("Redirection requires one filename")
				}
				*target = words[0]
			}
			return line, nil
		}, func(line string, err error) msx.TrapDisposition {
			if err != nil {
				return d.pipelineError(err)
			}
			stage.line = line
			return d.runExpandedPipelineStage(p, stage, streams)
		})
	})
}

func (d *dosShell) runExpandedPipelineStage(p *dosPipeline, stage dosPipeStage, streams vsx.DOSRedirection) msx.TrapDisposition {
	if p.consumed != nil {
		streams.Input, streams.PipeInput = p.consumed.String(), p.consumed.handle
	}
	run := func() msx.TrapDisposition {
		if stage.text != nil {
			return d.writeBatchText(stage.line, streams, stage.text)
		}
		return d.dispatch(stage.line, streams)
	}
	if len(p.stages) == 0 {
		return run()
	}
	ctx, files, temp := d.ctx, d.files, p.temp
	var location *pipeFile
	var err error
	return d.AwaitHostIO(func() {
		location, err = createPipeFile(ctx, files, temp)
	}, func() msx.TrapDisposition {
		p.produced = location
		if err != nil {
			return d.pipelineError(err)
		}
		streams.Output, streams.PipeOutput = p.produced.String(), p.produced.handle
		streams.Error, streams.AppendError, streams.ErrorToOutput = "", false, stage.mergeError
		return run()
	})
}

// Controls such as IF and FOR own their command's tail. A plain pipeline
// can be scheduled immediately and substituted one stage at a time.
func (d *dosShell) runRawPipeline(line string, silent bool, block *dosTextBlock) (msx.TrapDisposition, bool) {
	if !d.DOS2() || !strings.ContainsRune(line, '|') {
		return 0, false
	}
	name, _ := cutBatchControlWord(line)
	switch name {
	case "REM", "ALIAS", "IF", "IFF", "FOR", "GLOBAL", "EXCEPT", "ON":
		return 0, false
	}
	if !hasDOSPipe(line) {
		return 0, false
	}
	mode, err := d.lookupVariable("REDIR")
	if err != nil {
		return d.commandError(err), true
	}
	if strings.EqualFold(mode, "OFF") {
		return 0, false
	}
	var streams vsx.DOSRedirection
	commands, err := splitDOSRedirections(line, &streams, true)
	if err != nil {
		return d.pipelineError(err), true
	}
	stages, err := splitDOSPipeline(commands)
	if err != nil {
		return d.commandError(err), true
	}
	if len(stages) == 0 {
		return 0, false
	}
	stages[0].text = block
	start := func() msx.TrapDisposition { return d.startPipeline(stages, streams, d.commandAliases(), true) }
	if d.batch != nil && d.batch.echo && !silent {
		return d.echoBatchLine(line, start), true
	}
	return start(), true
}

func createPipeFile(ctx context.Context, files *dosfs.Files, directory dosLocation) (*pipeFile, error) {
	for suffix := range 1000 {
		location := dosLocation{directory.drive, path.Join(directory.name, fmt.Sprintf("%%PIPE%03d.$$$", suffix))}
		file, err := files.Open(ctx, location.drive, location.name, diskfs.OpenOptions{
			Flags: diskfs.OpenWrite | diskfs.OpenCreate | diskfs.OpenExclusive, Mode: 0o666,
		})
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, localize.Errorf("%s: %w", location, err)
		}
		return &pipeFile{location, file}, nil
	}
	return nil, localize.New("No free pipe filename in TEMP")
}

func (d *dosShell) directPipeStage() bool {
	return d.commandScope != nil && d.commandScope.pipeline != nil
}

func (d *dosShell) activePipeline() *dosPipeline {
	for scope := d.commandScope; scope != nil; scope = scope.parent {
		if scope.pipeline != nil {
			return scope.pipeline
		}
	}
	return nil
}

func (d *dosShell) stopPipeline() {
	if pipeline := d.activePipeline(); pipeline != nil {
		pipeline.stages = nil
	}
}

func (d *dosShell) pipelineError(err error) msx.TrapDisposition {
	d.stopPipeline()
	return d.commandError(err)
}

func (d *dosShell) pipeRemoval(pipes ...*pipeFile) vsx.DOSRestore {
	ctx, files := context.WithoutCancel(d.ctx), d.files
	return func() (vsx.DOSRestoreWork, error) {
		return func() (func(), error) {
			var err error
			for _, pipe := range pipes {
				if pipe != nil && pipe.handle != nil {
					err = errors.Join(err, pipe.remove(ctx, files))
				}
			}
			return nil, err
		}, nil
	}
}

func (p *pipeFile) remove(ctx context.Context, files *dosfs.Files) error {
	original := p.handle
	p.handle = nil
	err := files.RemoveRetained(ctx, p.drive, p.name, original, nil)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, dosfs.ErrSourceChanged) {
		return nil
	}
	return err
}
