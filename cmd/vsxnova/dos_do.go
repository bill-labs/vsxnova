package main

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

type dosDoKind uint8

const (
	dosDoForever dosDoKind = iota
	dosDoCount
	dosDoRange
	dosDoItems
	dosDoWhile
	dosDoUntil
)

var errDOSDoSyntax = localize.New("Use DO count, FOREVER, variable = start TO end [BY step], variable IN items, WHILE condition or UNTIL condition")

type dosDoBlock struct {
	kind                 dosDoKind
	start, end           int
	branches             []dosBranch
	variable, condition  string
	counter, limit, step dosEvalInteger
	items                []string
	next                 int
}

func batchBlockCommand(line string) (name, tail string) {
	return cutBatchControlWord(strings.TrimPrefix(strings.TrimSpace(line), "@"))
}

func (b *dosBatch) doEnd(at int) (int, bool) {
	if b.doEnds == nil {
		b.doEnds = make(map[int]int)
		var starts []int
		for i, line := range b.lines {
			name, _ := batchBlockCommand(line)
			switch name {
			case "DO":
				starts = append(starts, i)
			case "ENDDO":
				if n := len(starts); n != 0 {
					b.doEnds[starts[n-1]] = i
					starts = starts[:n-1]
				}
			}
		}
	}
	end, ok := b.doEnds[at]
	return end, ok
}

func (d *dosShell) executeBatchLine(line string) msx.TrapDisposition {
	if block := d.batch.textBlocks[d.batch.position-1]; block != nil {
		return d.executeBatchText(line, block)
	}
	name, tail := batchBlockCommand(line)
	switch name {
	case "DO":
		return d.openDo(line, tail)
	case "ENDDO":
		loop := d.loop
		if loop != nil && loop.do != nil && loop.batch == d.batch &&
			loop != d.batch.suspendedLoop() && loop.do.end == d.batch.position-1 {
			if tail != "" {
				return d.finishDo(loop, localize.New("ENDDO takes no arguments"))
			}
			return d.advanceDo(loop, false)
		}
		return d.commandError(localize.New("ENDDO without an active DO"))
	case "SWITCH":
		return d.openSwitch(line, tail)
	case "CASE", "DEFAULT", "ENDSWITCH":
		if block := d.batch.switchBlock(d.batch.position - 1); block != nil && block.end >= 0 {
			if name != "ENDSWITCH" {
				d.batch.position = block.end
			} else if tail != "" {
				return d.commandError(localize.New("ENDSWITCH takes no arguments"))
			}
			return d.ResumeShell()
		}
		return d.execute(line)
	default:
		return d.execute(line)
	}
}

func (d *dosShell) openDo(line, tail string) msx.TrapDisposition {
	batch := d.batch
	end, matched := batch.doEnd(batch.position - 1)
	if !matched {
		batch.position = len(batch.lines)
		return d.commandError(localize.New("DO has no matching ENDDO"))
	}
	if !batch.branchActive() {
		batch.position = end + 1
		return d.ResumeShell()
	}
	finish := func(block dosDoBlock, err error) msx.TrapDisposition {
		if err == nil && d.loopDepth() >= maxDOSLoopDepth {
			err = localize.New("Too many nested shell loops")
		}
		if err != nil {
			batch.position = end + 1
			return d.commandError(err)
		}
		block.start, block.end = batch.position, end
		block.branches = slices.Clone(batch.branches)
		loop := &dosLoop{parent: d.loop, batch: batch, do: &block, excluded: d.fileExclusions()}
		d.loop = loop
		return d.advanceDo(loop, true)
	}
	start := func() msx.TrapDisposition { return d.parseDo(tail, finish) }
	if line = strings.TrimSpace(line); batch.echo && !strings.HasPrefix(line, "@") {
		return d.echoBatchLine(line, start)
	}
	return start()
}

func (d *dosShell) parseDo(tail string, done func(dosDoBlock, error) msx.TrapDisposition) msx.TrapDisposition {
	var block dosDoBlock
	steps, err := d.splitSequence(tail)
	if err != nil {
		return done(block, err)
	}
	if len(steps) != 0 {
		return done(block, errDOSDoSyntax)
	}
	keyword, condition := cutBatchWord(tail)
	if strings.EqualFold(keyword, "WHILE") || strings.EqualFold(keyword, "UNTIL") {
		if condition == "" {
			return done(block, errDOSDoSyntax)
		}
		block.kind, block.condition = dosDoWhile, condition
		if strings.EqualFold(keyword, "UNTIL") {
			block.kind = dosDoUntil
		}
		return done(block, nil)
	}
	return withDOSExpansion(d, dosExpansionUsesFiles(tail), func(options dosExpandOptions) (string, error) {
		return options.values(tail)
	}, func(text string, err error) msx.TrapDisposition {
		if err != nil {
			return done(block, err)
		}
		text = strings.TrimSpace(text)
		if strings.EqualFold(text, "FOREVER") {
			return done(block, nil)
		}
		name, rest := cutBatchWord(text)
		keyword, set := cutBatchWord(rest)
		if strings.EqualFold(keyword, "IN") {
			if !validDoVariable(name) {
				return done(block, errDOSDoSyntax)
			}
			block.kind, block.variable = dosDoItems, name
			view := d.fileView().snapshotDirectories()
			return awaitDOSFileIO(d, func() ([]string, error) { return view.parseDoItems(set) },
				func(items []string, err error) msx.TrapDisposition {
					block.items = items
					return done(block, err)
				})
		}
		if name, span, assignment := strings.Cut(text, "="); assignment {
			return done(parseDoRange(strings.TrimSpace(name), span))
		}
		block.kind = dosDoCount
		block.counter, err = dosLoopInteger(text)
		if err == nil && block.counter.negative {
			err = localize.New("DO count must be nonnegative")
		}
		return done(block, err)
	})
}

func parseDoRange(name, span string) (dosDoBlock, error) {
	block := dosDoBlock{kind: dosDoRange, variable: name, step: dosSmallInteger(1)}
	if !validDoVariable(name) {
		return block, errDOSDoSyntax
	}
	words := strings.Fields(span)
	if len(words) != 3 && len(words) != 5 || !strings.EqualFold(words[1], "TO") {
		return block, errDOSDoSyntax
	}
	var err error
	block.counter, err = dosLoopInteger(words[0])
	if err != nil {
		return block, err
	}
	block.limit, err = dosLoopInteger(words[2])
	if err != nil {
		return block, err
	}
	if len(words) == 5 {
		if !strings.EqualFold(words[3], "BY") {
			return block, errDOSDoSyntax
		}
		block.step, err = dosLoopInteger(words[4])
		if err != nil {
			return block, err
		}
		if block.step.isZero() {
			return block, localize.New("DO step must be nonzero")
		}
	}
	return block, nil
}

func validDoVariable(name string) bool {
	if name == "" || !dosIdentifierStart(name[0]) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !dosIdentifierByte(name[i]) {
			return false
		}
	}
	return true
}

func dosLoopInteger(text string) (dosEvalInteger, error) {
	text = strings.TrimSpace(text)
	digits, negative := strings.CutPrefix(text, "-")
	if !negative {
		digits = strings.TrimPrefix(digits, "+")
	}
	if digits == "" {
		return dosEvalInteger{}, localize.Errorf("Expected an integer, got %q", text)
	}
	for i := range len(digits) {
		if !dosDecimalDigit(digits[i]) {
			return dosEvalInteger{}, localize.Errorf("Expected an integer, got %q", text)
		}
	}
	value, err := dosParseInteger(digits)
	if negative {
		value = value.negate()
	}
	return value, err
}

func (d *dosShell) advanceDo(loop *dosLoop, first bool) msx.TrapDisposition {
	block := loop.do
	loop.batch.branches = slices.Clone(block.branches)
	step := func() msx.TrapDisposition {
		advance := func(run bool, err error) msx.TrapDisposition {
			if err != nil || !run {
				return d.finishDo(loop, err)
			}
			loop.batch.position = block.start
			return d.ResumeShell()
		}
		if block.kind == dosDoWhile || block.kind == dosDoUntil && !first {
			return d.testDoCondition(block, advance)
		}
		return advance(d.testDo(block, first))
	}
	return d.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return d.consoleMessage("^C\r\n", func() msx.TrapDisposition {
				return d.handleKeyboardBreak(key, step, func() msx.TrapDisposition { return d.stopOutput(0) })
			})
		}
		return step()
	})
}

func (d *dosShell) testDo(block *dosDoBlock, first bool) (bool, error) {
	switch block.kind {
	case dosDoCount:
		if block.counter.isZero() {
			return false, nil
		}
		var err error
		block.counter, err = block.counter.add(dosSmallInteger(1).negate())
		return err == nil, err
	case dosDoRange:
		return d.advanceDoCounter(block, first)
	case dosDoItems:
		// Exhaustion removes the variable; an explicit exit keeps its current value.
		run := block.next < len(block.items)
		value := ""
		if run {
			value = block.items[block.next]
			block.next++
		}
		if err := d.SetEnvironment(block.variable, value); err != nil {
			return false, localize.Errorf("%s: %w", block.variable, err)
		}
		return run, nil

	default:
		return true, nil
	}
}

func (d *dosShell) testDoCondition(block *dosDoBlock, done func(bool, error) msx.TrapDisposition) msx.TrapDisposition {
	return withDOSExpansion(d, dosExpansionUsesFiles(block.condition), func(options dosExpandOptions) (batchCondition, error) {
		text, err := options.values(block.condition)
		if err != nil {
			return batchCondition{}, err
		}
		condition, err := parseBatchCondition(text, true)
		if err == nil && condition.command != "" {
			err = errDOSDoSyntax
		}
		return condition, err
	}, func(condition batchCondition, err error) msx.TrapDisposition {
		if err != nil {
			return done(false, err)
		}
		return d.awaitBatchCondition(condition, true, func(match bool, err error) msx.TrapDisposition {
			return done(match == (block.kind == dosDoWhile), err)
		})
	})
}

func (d *dosShell) advanceDoCounter(block *dosDoBlock, first bool) (bool, error) {
	value := block.counter
	if !first {
		text, err := d.lookupVariable(block.variable)
		if err != nil {
			return false, err
		}
		value, err = dosLoopInteger(text)
		if err != nil {
			return false, localize.Errorf("%s: %w", block.variable, err)
		}
		value, err = value.add(block.step)
		if errors.Is(err, errDOSEvalRange) {
			// An unrepresentable next value has passed any reachable bound.
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	if err := d.SetEnvironment(block.variable, value.decimal()); err != nil {
		return false, localize.Errorf("%s: %w", block.variable, err)
	}
	order := value.compare(block.limit)
	return order == 0 || (order > 0) == block.step.negative, nil
}

func (d *dosShell) finishDo(loop *dosLoop, err error) msx.TrapDisposition {
	loop.batch.position = loop.do.end + 1
	return d.loopRestorations(loop.parent).run(d.AwaitHostIO, func(restoreErr error) msx.TrapDisposition {
		if err := errors.Join(err, restoreErr); err != nil {
			return d.commandError(err)
		}
		return d.ResumeShell()
	})
}

func (d *dosShell) controlDo(command string, args []string) msx.TrapDisposition {
	if d.directPipeStage() {
		return d.pipelineError(localize.Errorf("%s cannot be a pipeline stage", command))
	}
	levels := uint64(1)
	switch {
	case len(args) == 0:
	case command == "LEAVE" && len(args) == 1:
		n, err := strconv.ParseUint(args[0], 10, 8)
		if err != nil || n == 0 {
			return d.commandError(localize.New("Use LEAVE [levels]"))
		}
		levels = n
	default:
		return d.commandError(localize.Errorf("%s takes no additional arguments", command))
	}
	loop := d.activeDo(levels)
	if loop == nil {
		return d.commandError(localize.Errorf("%s exceeds the active DO nesting", command))
	}
	restore := append(d.takeScopedRestorations(d.batch.subDepth()), d.loopRestorations(loop)...)
	return restore.run(d.AwaitHostIO, func(err error) msx.TrapDisposition {
		if err != nil {
			return d.finishDo(loop, err)
		}
		if command == "LEAVE" {
			return d.finishDo(loop, nil)
		}
		return d.advanceDo(loop, false)
	})
}

func (d *dosShell) activeDo(levels uint64) *dosLoop {
	suspended := d.batch.suspendedLoop()
	for loop := d.loop; loop != nil && loop.batch == d.batch && loop != suspended; loop = loop.parent {
		if loop.do != nil {
			levels--
			if levels == 0 {
				return loop
			}
		}
	}
	return nil
}
