package main

import (
	"errors"
	"iter"
	"strings"
	"unicode"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

var errDOSForSyntax = localize.New("Use FOR [/A:attributes] %variable IN (items) [DO] command")

func cutDOSFor(line string) (variable, set, command string, selection dosLoopSelection, err error) {
	word, tail := cutBatchWord(line)
	if len(word) >= 2 && strings.EqualFold(word[:2], "/A") {
		var ok bool
		selection, ok = parseDOSLoopSelection(word)
		if !ok {
			return "", "", "", selection, errDOSForSyntax
		}
		word, tail = cutBatchWord(tail)
	}
	variable, ok := strings.CutPrefix(word, "%")
	variable = strings.TrimPrefix(variable, "%")
	if !ok || len(variable) == 0 || len(variable) > 80 || !dosIdentifierStart(variable[0]) {
		return "", "", "", selection, errDOSForSyntax
	}
	for i := range len(variable) {
		if !dosIdentifierByte(variable[i]) {
			return "", "", "", selection, errDOSForSyntax
		}
	}
	keyword, tail := cutBatchWord(tail)
	if !strings.EqualFold(keyword, "IN") {
		return "", "", "", selection, errDOSForSyntax
	}
	set, command, err = splitDOSParenthesized(tail)
	if err != nil {
		return "", "", "", selection, errors.Join(errDOSForSyntax, err)
	}
	if keyword, rest := cutBatchWord(command); strings.EqualFold(keyword, "DO") {
		command = rest
	}
	if command == "" {
		return "", "", "", selection, errDOSForSyntax
	}
	return variable, set, command, selection, nil
}

func splitDOSParenthesized(tail string) (set, command string, err error) {
	if !strings.HasPrefix(tail, "(") {
		return "", "", localize.New("Expected a parenthesized file or item list")
	}
	tail = tail[1:]
	quoted := false
	for i := 0; i < len(tail); i++ {
		c := tail[i]
		if c == '%' {
			if _, prefix := dosFunctionPrefix(tail[i+1:]); prefix != 0 {
				_, rest, err := cutDOSFunction(tail[i+1+prefix:])
				if err != nil {
					return "", "", err
				}
				i = len(tail) - len(rest) - 1
				continue
			}
		}
		if c == '"' {
			quoted = !quoted
		} else if c == ')' && !quoted {
			return tail[:i], strings.TrimLeftFunc(tail[i+1:], unicode.IsSpace), nil
		}
	}
	return "", "", localize.New("Unterminated parenthesized list")
}

func (d dosFileView) forItems(set string, selection dosLoopSelection) ([]string, error) {
	words, err := splitDOSList(set, ",")
	if err != nil {
		return nil, err
	}
	var items []string
	for _, word := range words {
		spec := strings.ReplaceAll(word, `"`, "")
		if !strings.ContainsAny(spec, "*?") {
			lines, list, err := d.forListItems(word, spec)
			if err != nil {
				return nil, err
			}
			if list {
				items = append(items, lines...)
			} else {
				items = append(items, word)
			}
			continue
		}
		items, err = d.appendLoopFiles(items, spec, selection, false)
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (d *dosShell) startFor(line string, redirects vsx.DOSRedirection) msx.TrapDisposition {
	if d.directPipeStage() {
		return d.pipelineError(localize.New("FOR cannot be a pipeline stage"))
	}
	if d.loopDepth() >= maxDOSLoopDepth {
		return d.commandError(localize.New("Too many nested shell loops"))
	}
	variable, set, command, selection, err := cutDOSFor(line)
	if err != nil {
		return d.commandError(err)
	}
	view := d.fileView().snapshotDirectories()
	return withDOSExpansion(d, true, func(options dosExpandOptions) ([]string, error) {
		expanded, err := options.values(set)
		if err != nil {
			return nil, err
		}
		return view.forItems(expanded, selection)
	}, func(items []string, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		if len(items) != 0 {
			d.loop = &dosLoop{parent: d.loop, batch: d.batch, variable: variable,
				command: loopRedirection(command, redirects), items: items, excluded: d.fileExclusions()}
		}
		return d.ResumeShell()
	})
}

func (d *dosShell) runFor(loop *dosLoop) msx.TrapDisposition {
	if loop.global != nil {
		return d.runGlobal(loop)
	}
	if loop.next == len(loop.items) {
		d.loop = loop.parent
		return d.ResumeShell()
	}
	return d.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return d.consoleMessage("^C\r\n", func() msx.TrapDisposition { return d.stopOutput(key) })
		}
		loop.next++
		return d.execute(loop.command)
	})
}

// A redirect parsed before alias expansion belongs to each iteration.
func loopRedirection(command string, redirects vsx.DOSRedirection) string {
	if redirects.Input != "" {
		command += ` <"` + redirects.Input + `"`
	}
	if redirects.Output != "" {
		operator := ">"
		if redirects.Append {
			operator = ">>"
		}
		if redirects.ErrorToOutput {
			operator += "&"
		}
		command += " " + operator + `"` + redirects.Output + `"`
	}
	if redirects.Error != "" {
		operator := ">&>"
		if redirects.AppendError {
			operator = ">>&>"
		}
		command += " " + operator + `"` + redirects.Error + `"`
	}
	return command
}

// Loop bindings follow CALL and nested loops without modifying the environment.
// An explicit %NAME% uses the whole name, while %x and %%x also accept a suffix.
type dosLoopBinding struct{ name, value string }

func (d *dosShell) loopBindings() iter.Seq[dosLoopBinding] {
	return func(yield func(dosLoopBinding) bool) {
		for loop := d.loop; loop != nil; loop = loop.parent {
			if loop.next != 0 && loop.global == nil && !yield(dosLoopBinding{loop.variable, loop.items[loop.next-1]}) {
				return
			}
		}
	}
}

func (d *dosShell) forVariable(key string) (string, int) {
	return expandDOSLoopVariable(key, d.loopBindings())
}

func expandDOSLoopVariable(key string, bindings iter.Seq[dosLoopBinding]) (string, int) {
	key, doubled := strings.CutPrefix(key, "%")
	name, _, closed := strings.Cut(key, "%")
	explicit := !doubled && closed && validDOSVariableName(name)
	for binding := range bindings {
		size := len(binding.name)
		if explicit {
			if strings.EqualFold(name, binding.name) {
				return binding.value, size + 1
			}
			continue
		}
		if len(key) < size || !strings.EqualFold(key[:size], binding.name) ||
			size > 1 && len(key) > size && dosIdentifierByte(key[size]) {
			continue
		}
		if doubled {
			size++
		}
		return binding.value, size
	}
	return "", 0
}
