package main

import (
	"strings"
	"unicode"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	sn "go.one-one.info/sn-go"
)

type dosSwitchBlock struct {
	end   int
	cases []dosSwitchCase
}

type dosSwitchCase struct {
	line       int
	expression string
	fallback   bool
}

// CASE and DEFAULT are entry points when selecting a branch and exit points
// when reached by normal execution. The jumps need no runtime switch stack.
func (b *dosBatch) switchBlock(at int) *dosSwitchBlock {
	if b.switches == nil {
		b.switches = make(map[int]*dosSwitchBlock)
		var stack []*dosSwitchBlock
		for i, line := range b.lines {
			name, tail := batchBlockCommand(line)
			if name == "SWITCH" {
				block := &dosSwitchBlock{end: -1}
				b.switches[i] = block
				stack = append(stack, block)
				continue
			}
			if len(stack) == 0 {
				continue
			}
			block := stack[len(stack)-1]
			switch name {
			case "CASE", "DEFAULT":
				block.cases = append(block.cases, dosSwitchCase{i, tail, name == "DEFAULT"})
				b.switches[i] = block
			case "ENDSWITCH":
				block.end = i
				b.switches[i] = block
				stack = stack[:len(stack)-1]
			}
		}
	}
	return b.switches[at]
}

func (d *dosShell) openSwitch(line, tail string) msx.TrapDisposition {
	batch := d.batch
	block := batch.switchBlock(batch.position - 1)
	if block.end < 0 {
		batch.position = len(batch.lines)
		return d.commandError(localize.New("SWITCH has no matching ENDSWITCH"))
	}
	if !batch.branchActive() {
		batch.position = block.end + 1
		return d.ResumeShell()
	}
	run := func() msx.TrapDisposition {
		hostIO := dosExpansionUsesFiles(tail)
		for _, branch := range block.cases {
			hostIO = hostIO || dosExpansionUsesFiles(branch.expression)
		}
		return withDOSExpansion(d, hostIO, func(options dosExpandOptions) (int, error) {
			return selectDOSSwitchCase(block, tail, options)
		}, func(position int, err error) msx.TrapDisposition {
			if err != nil {
				batch.position = block.end + 1
				return d.commandError(err)
			}
			batch.position = position
			return d.ResumeShell()
		})
	}
	if line = strings.TrimSpace(line); batch.echo && !strings.HasPrefix(line, "@") {
		return d.echoBatchLine(line, run)
	}
	return run()
}

func selectDOSSwitchCase(block *dosSwitchBlock, expression string, options dosExpandOptions) (int, error) {
	value, err := dosSwitchValue("SWITCH", expression, options)
	if err != nil {
		return 0, err
	}
	for _, branch := range block.cases {
		if branch.fallback {
			if branch.expression != "" {
				return 0, localize.New("DEFAULT takes no arguments")
			}
			return branch.line + 1, nil
		}
		choices, err := dosSwitchValue("CASE", branch.expression, options)
		if err != nil {
			return 0, err
		}
		if matchSwitchCase(value, choices) {
			return branch.line + 1, nil
		}
	}
	return block.end, nil
}

func dosSwitchValue(command, expression string, options dosExpandOptions) (string, error) {
	if expression == "" {
		return "", localize.Errorf("%s requires a value", command)
	}
	steps, err := splitDOSCommandSequence(expression, options.env.expandVariable)
	if err != nil {
		return "", err
	}
	if len(steps) != 0 {
		return "", localize.Errorf("%s requires its own batch line", command)
	}
	text, err := options.values(expression)
	return strings.TrimSpace(text), err
}

func matchSwitchCase(value, choices string) bool {
	start := 0
	for i, ch := range dosLineSyntax(choices) {
		if i < start || ch != '.' || i+4 > len(choices) || !strings.EqualFold(choices[i:i+4], ".OR.") {
			continue
		}
		before, after := choices[:i], choices[i+4:]
		if before != "" && strings.TrimRightFunc(before, unicode.IsSpace) == before ||
			after != "" && strings.TrimLeftFunc(after, unicode.IsSpace) == after {
			continue
		}
		if equalSwitchValues(value, strings.TrimSpace(choices[start:i])) {
			return true
		}
		start = i + 4
	}
	return equalSwitchValues(value, strings.TrimSpace(choices[start:]))
}

func equalSwitchValues(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(a, b) {
		return true
	}
	x, xErr := dosLoopInteger(a)
	y, yErr := dosLoopInteger(b)
	if xErr == nil && yErr == nil {
		return x.compare(y) == 0
	}
	if !strings.ContainsRune(a, '.') && !strings.ContainsRune(b, '.') ||
		strings.ContainsAny(a, "eExX") || strings.ContainsAny(b, "eExX") {
		return false
	}
	var p dosEvalParser
	left, leftErr := p.parseNumber(a, dosEvalFormat)
	right, rightErr := p.parseNumber(b, dosEvalFormat)
	if leftErr != nil || rightErr != nil {
		return false
	}
	equal, status := sn.FCompareIEEEContext(&p.ctx, left.bytes(), right.bytes(), sn.CompareQuietEqual, dosEvalFormat, dosEvalFormat)
	return equal && dosEvalStatus(status) == nil
}
