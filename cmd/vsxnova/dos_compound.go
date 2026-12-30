package main

import (
	"iter"
	"maps"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

const maxCompoundDepth = 32

// Yield syntax outside quotes, function arguments and parenthesized text.
// The outer parentheses themselves are visible to callers.
func dosLineSyntax(line string) iter.Seq2[int, byte] {
	return func(yield func(int, byte) bool) {
		var quote byte
		depth, commandStart := 0, 0
		for i := 0; i < len(line); i++ {
			ch := line[i]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
				continue
			}
			switch ch {
			case '"', '`':
				quote = ch
				continue
			case '%':
				tail := line[i+1:]
				if _, prefix := dosFunctionPrefix(tail); prefix != 0 {
					if _, rest, err := cutDOSFunction(tail[prefix:]); err == nil {
						i = len(line) - len(rest) - 1
						continue
					}
				}
				// The ampersand of an argument tail is part of the substitution.
				j := 0
				for j < len(tail) && tail[j] >= '0' && tail[j] <= '9' {
					j++
				}
				if j < len(tail) && tail[j] == '&' {
					i += 1 + j
					continue
				}
			case '(':
				if depth > 0 || dosParenthesizedCommand(line[commandStart:i]) {
					depth++
					if depth == 1 && !yield(i, ch) {
						return
					}
					continue
				}
			case '^', '|':
				if depth == 0 {
					commandStart = i + 1
				}
			case '&':
				if depth == 0 && i > 0 && (line[i-1] == '&' || line[i-1] == '|') {
					commandStart = i + 1
				}
			case ')':
				if depth > 0 {
					depth--
				}
			}
			if depth == 0 && !yield(i, ch) {
				return
			}
		}
	}
}

// Ordinary command tails can contain parentheses. These commands also use
// them as syntax, either for a group or a list of items.
func dosParenthesizedCommand(prefix string) bool {
	prefix = strings.TrimPrefix(strings.TrimSpace(prefix), "@")
	switch name, _ := cutBatchControlWord(prefix); name {
	case "", "IF", "IFF", "ELSEIFF", "ELSE", "THEN", "ENDIFF", "FOR", "GLOBAL", "EXCEPT", "ON", "SELECT":
		return true
	default:
		return false
	}
}

type dosCommandStep struct {
	line string
	when byte // '^' or zero always runs, '&' and '|' test the previous status.
}

func splitDOSSequence(line string, separator bool) ([]dosCommandStep, error) {
	var steps []dosCommandStep
	start := 0
	var when byte
	for i, ch := range dosLineSyntax(line) {
		if i < start {
			continue
		}
		width := 0
		switch {
		case ch == '^' && separator:
			width = 1
		case (ch == '&' || ch == '|') && i+1 < len(line) && line[i+1] == ch:
			width = 2
		}
		if width == 0 {
			continue
		}
		part := strings.TrimSpace(line[start:i])
		name, _ := cutBatchControlWord(strings.TrimPrefix(part, "@"))
		if name == "REM" {
			break
		}
		if part == "" {
			return nil, localize.New("Command separator requires a command on both sides")
		}
		steps = append(steps, dosCommandStep{part, when})
		start, when = i+width, ch
	}
	if len(steps) == 0 {
		return nil, nil
	}
	last := strings.TrimSpace(line[start:])
	if last == "" {
		return nil, localize.New("Command separator requires a command on both sides")
	}
	return append(steps, dosCommandStep{last, when}), nil
}

func splitDOSGroup(line string) (body, tail string, ok bool) {
	if !strings.HasPrefix(line, "(") {
		return "", "", false
	}
	for i, ch := range dosLineSyntax(line) {
		if ch == ')' {
			return line[1:i], line[i+1:], true
		}
	}
	return "", "", false
}

func (d *dosShell) splitSequence(line string) ([]dosCommandStep, error) {
	return splitDOSCommandSequence(line, d.lookupVariable)
}

func splitDOSCommandSequence(line string, lookup func(string) (string, error)) ([]dosCommandStep, error) {
	if !strings.ContainsAny(line, "^&|") {
		return nil, nil
	}
	separator := true
	if strings.ContainsRune(line, '^') {
		mode, err := lookup("SEPAR")
		if err != nil {
			return nil, err
		}
		separator = !strings.EqualFold(mode, "OFF")
	}
	return splitDOSSequence(line, separator)
}

// A compound command is suspended while a child batch, loop or subroutine
// runs. Its redirection, if any, remains open until that scope is left.
type dosCommandScope struct {
	parent        *dosCommandScope
	batch         *dosBatch
	loop          *dosLoop
	subDepth      int
	steps         []dosCommandStep
	pipeline      *dosPipeline
	restore       dosRestorations
	excluded      map[dosLocation]bool
	aliases       map[string]bool
	silent        bool
	handlingEvent bool
	resume        func() msx.TrapDisposition
}

func (d *dosShell) pushCommandScope(scope *dosCommandScope) bool {
	depth := 0
	for parent := d.commandScope; parent != nil; parent = parent.parent {
		depth++
	}
	if depth >= maxCompoundDepth {
		return false
	}
	scope.parent = d.commandScope
	scope.batch, scope.loop = d.batch, d.loop
	scope.subDepth = d.batch.subDepth()
	scope.excluded = d.fileExclusions()
	d.commandScope = scope
	return true
}

func (d *dosShell) startSequence(steps []dosCommandStep, redirects vsx.DOSRedirection, aliases map[string]bool, silent bool) msx.TrapDisposition {
	scope := &dosCommandScope{steps: steps, aliases: aliases, silent: silent}
	if !d.pushCommandScope(scope) {
		return d.commandError(localize.New("Too many nested command groups"))
	}
	if redirects.Active() {
		return d.openRedirection(redirects, func(restore vsx.DOSRestore, err error) msx.TrapDisposition {
			if err != nil {
				d.commandScope = scope.parent
				return d.pipelineError(err)
			}
			scope.restore = dosRestorations{restore}
			return d.DOSConsole.ResumeShell()
		})
	}
	return d.DOSConsole.ResumeShell()
}

func (d *dosShell) runCommandScope(scope *dosCommandScope) msx.TrapDisposition {
	if scope.pipeline != nil {
		return d.runPipelineStage()
	}
	for len(scope.steps) != 0 {
		step := scope.steps[0]
		scope.steps = scope.steps[1:]
		if step.when == '&' && d.commandStatus != dosSuccess || step.when == '|' && d.commandStatus == dosSuccess {
			continue
		}
		return d.PollBreak(true, func(key byte) msx.TrapDisposition {
			if key != 0 {
				return d.consoleMessage("^C\r\n", func() msx.TrapDisposition { return d.stopOutput(key) })
			}
			return d.executeLine(step.line, scope.silent)
		})
	}
	return d.finishCommandScope(scope)
}

func (d *dosShell) finishCommandScope(scope *dosCommandScope) msx.TrapDisposition {
	d.commandScope = scope.parent
	return d.scopeRestorations(scope).run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		if scope.resume != nil {
			return scope.resume()
		}
		return d.DOSConsole.ResumeShell()
	})
}

func (d *dosShell) stopCommandSequence() {
	for scope := d.commandScope; scope != nil && scope.batch == d.batch && scope.subDepth == d.batch.subDepth(); scope = scope.parent {
		scope.steps = nil
	}
	d.stopPipeline()
}

func (d *dosShell) scopeRestorations(scope *dosCommandScope) dosRestorations {
	if scope.pipeline != nil {
		p := scope.pipeline
		return dosRestorations{d.pipeRemoval(p.consumed, p.produced)}
	}
	return scope.restore
}

// Take the current batch's scopes off the scheduler. A direct batch chain
// keeps their streams until the replacement batch returns, like a batch redirect.
func (d *dosShell) detachBatchScopes(depth int) dosRestorations {
	var restore dosRestorations
	outer := d.commandScope
	for outer != nil && outer.batch == d.batch && outer.subDepth >= depth {
		restore = append(restore, d.scopeRestorations(outer)...)
		outer = outer.parent
	}
	d.commandScope = outer
	return restore
}

func (b *dosBatch) subDepth() int {
	if b == nil {
		return 0
	}
	return len(b.subroutines)
}

func (d *dosShell) commandAliases() map[string]bool {
	if d.commandScope != nil {
		return maps.Clone(d.commandScope.aliases)
	}
	return nil
}
