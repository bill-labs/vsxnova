package main

import (
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
)

// Read only the IF prefix. The nested command still needs its original text
// for quotes, program command tails and another IF.
func cutBatchWord(line string) (word, tail string) {
	line = strings.TrimLeftFunc(line, unicode.IsSpace)
	if at := strings.IndexFunc(line, unicode.IsSpace); at >= 0 {
		return line[:at], strings.TrimLeftFunc(line[at:], unicode.IsSpace)
	}
	return line, ""
}

type batchCondition struct {
	predicates []batchPredicate
	command    string
}

type batchPredicate struct {
	operator, left, right string
	join                  string // logical operator between this predicate and the rest
	negated               bool
}

func parseBatchCondition(line string, block bool) (batchCondition, error) {
	var c batchCondition
	for {
		predicate, rest, err := cutBatchPredicate(line)
		if err != nil {
			return c, err
		}
		keyword, tail := cutBatchWord(rest)
		keyword = strings.ToUpper(keyword)
		switch keyword {
		case "AND", "OR", "XOR", ".AND.", ".OR.", ".XOR.":
			predicate.join = keyword
		}
		c.predicates = append(c.predicates, predicate)
		if predicate.join != "" {
			line = tail
			continue
		}
		// A standalone IF ERRORLEVEL historically passes its entire tail
		// to the command dispatcher.
		standaloneStatus := !block && len(c.predicates) == 1 && predicate.operator == "ERRORLEVEL"
		c.command = strings.TrimLeftFunc(rest, unicode.IsSpace)
		if !standaloneStatus && keyword == "THEN" {
			c.command = tail
		}
		if !block && c.command == "" {
			if standaloneStatus {
				return c, errors.New(dosErrorLevelUsage)
			}
			return c, localize.New("IF requires a command")
		}
		return c, nil
	}
}

func cutBatchPredicate(line string) (batchPredicate, string, error) {
	var c batchPredicate
	keyword, tail := cutBatchWord(line)
	if strings.EqualFold(keyword, "NOT") {
		c.negated = true
		line = tail
		keyword, tail = cutBatchWord(tail)
	}

	c.operator = strings.ToUpper(keyword)
	switch c.operator {
	case "ERRORLEVEL":
		c.left, tail = cutBatchWord(tail)
		if c.left == "" {
			return c, "", errors.New(dosErrorLevelUsage)
		}
	case "EXIST", "ISDIR", "DIREXIST":
		spec, command, err := nextDOSWord(tail)
		if err != nil {
			return c, "", err
		}
		c.left, tail = strings.ReplaceAll(spec, `"`, ""), command
		if c.left == "" {
			return c, "", localize.Errorf("Specify a path for %s", c.operator)
		}
	default:
		var ok bool
		c.left, tail, ok = cutComparisonOperand(line)
		if !ok {
			return c, "", errDOSComparison
		}
		tail = strings.TrimLeftFunc(tail, unicode.IsSpace)
		if rest, compact := strings.CutPrefix(tail, "=="); compact {
			c.operator, tail = "==", rest
		} else {
			c.operator, tail = cutBatchWord(tail)
			c.operator = strings.ToUpper(c.operator)
			switch c.operator {
			case "EQ", "EQC", "NE", "LT", "LE", "GT", "GE":
			default:
				return c, "", errDOSComparison
			}
		}
		c.right, tail, ok = cutComparisonOperand(tail)
		if !ok || tail != "" && strings.TrimLeftFunc(tail, unicode.IsSpace) == tail {
			return c, "", errDOSComparison
		}
	}
	return c, tail, nil
}

const dosErrorLevelUsage = "Use IF [NOT] ERRORLEVEL number command (0-255)"

var errDOSComparison = localize.New("Use IF [NOT] left ==|EQ|EQC|NE|LT|LE|GT|GE right [THEN] command")

func cutComparisonOperand(line string) (value, tail string, ok bool) {
	line = strings.TrimLeftFunc(line, unicode.IsSpace)
	if strings.HasPrefix(line, "{") {
		return strings.Cut(line[1:], "}")
	}
	end, quoted := len(line), false
	for i, r := range line {
		if r == '"' {
			quoted = !quoted
		} else if !quoted && (r == '=' || unicode.IsSpace(r)) {
			end = i
			break
		}
	}
	if quoted || end == 0 {
		return "", "", false
	}
	return strings.ReplaceAll(line[:end], `"`, ""), line[end:], true
}

type dosBranch uint8

const (
	branchSelected dosBranch = iota
	branchPending            // no condition has matched yet
	branchBlocked            // earlier match, inactive ancestor, or invalid condition
	maxBranchDepth = 16
)

func cutBatchControlWord(line string) (string, string) {
	name, tail := cutBatchWord(strings.TrimPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "*"))
	return strings.ToUpper(name), tail
}

func (b *dosBatch) branchActive() bool {
	return len(b.branches) == 0 || b.branches[len(b.branches)-1] == branchSelected
}

// Return the command to expand and dispatch. In an inactive branch, only the
// literal control words can change the stack. In particular, ELSE IFF can open
// a nested block even when its condition must be skipped.
func (b *dosBatch) branchCommand(line string) string {
	for {
		name, tail := cutBatchControlWord(line)
		depth := len(b.branches)
		active := b.branchActive()
		switch name {
		case "ELSE":
			if depth != 0 {
				switch b.branches[depth-1] {
				case branchSelected:
					b.branches[depth-1] = branchBlocked
				case branchPending:
					b.branches[depth-1] = branchSelected
				}
			}
		case "ELSEIFF":
			if depth == 0 || b.branches[depth-1] == branchPending {
				return line
			}
			b.branches[depth-1] = branchBlocked
			return ""
		case "ENDIFF":
			if depth != 0 {
				b.branches = b.branches[:depth-1]
			}
		case "THEN":
			if !active {
				return ""
			}
		case "IFF":
			if active {
				return line
			}
			b.branches = append(b.branches, branchBlocked)
			return ""
		default:
			if active {
				return line
			}
			return ""
		}
		line = tail
	}
}

type dosConditionResult func(command string, run bool, err error) msx.TrapDisposition

func (d *dosShell) conditionalCommand(tail string, block bool, done dosConditionResult) msx.TrapDisposition {
	if block {
		if len(d.batch.branches) >= maxBranchDepth {
			return done("", false, localize.New("Too many nested IFF blocks"))
		}
		// Leave both branches disabled if parsing or evaluation fails.
		d.batch.branches = append(d.batch.branches, branchBlocked)
	}
	c, err := parseBatchCondition(tail, block)
	if err != nil {
		return done("", false, err)
	}
	return d.evaluateCommandCondition(c, block, done)
}

func (d *dosShell) elseIfCommand(tail string, done dosConditionResult) msx.TrapDisposition {
	batch := d.batch
	if len(batch.branches) == 0 {
		return done("", false, localize.New("ELSEIFF requires an open IFF block"))
	}
	batch.branches[len(batch.branches)-1] = branchBlocked
	return withDOSExpansion(d, dosExpansionUsesFiles(tail), func(options dosExpandOptions) (batchCondition, error) {
		return parseElseIf(tail, options)
	}, func(condition batchCondition, err error) msx.TrapDisposition {
		if err != nil {
			return done("", false, err)
		}
		return d.evaluateCommandCondition(condition, true, done)
	})
}

func parseElseIf(tail string, options dosExpandOptions) (batchCondition, error) {
	// THEN separates the expression from a command whose expansion is
	// deferred until the branch runs. Quotes, functions and braces may
	// themselves contain this word.
	braced := false
	for i, ch := range dosLineSyntax(tail) {
		switch ch {
		case '{':
			braced = true
		case '}':
			braced = false
		case 't', 'T':
			word, command := cutBatchWord(tail[i:])
			previous, _ := utf8.DecodeLastRuneInString(tail[:i])
			if braced || !unicode.IsSpace(previous) || !strings.EqualFold(word, "THEN") {
				continue
			}
			text, err := options.values(strings.TrimSpace(tail[:i]))
			if err != nil {
				return batchCondition{}, err
			}
			condition, err := parseBatchCondition(text, true)
			if err != nil || condition.command != "" {
				// This THEN may be a comparison operand.
				continue
			}
			condition.command = command
			return condition, nil
		}
	}
	return batchCondition{}, localize.New("Use ELSEIFF condition THEN [command]")
}

func (d *dosShell) evaluateCommandCondition(c batchCondition, block bool, done dosConditionResult) msx.TrapDisposition {
	return d.awaitBatchCondition(c, false, func(run bool, err error) msx.TrapDisposition {
		if err != nil {
			return done("", false, err)
		}
		if block {
			state := branchPending
			if run {
				state = branchSelected
			}
			d.batch.branches[len(d.batch.branches)-1] = state
		}
		return done(c.command, run, nil)
	})
}

func (d *dosShell) awaitBatchCondition(c batchCondition, numeric bool, done func(bool, error) msx.TrapDisposition) msx.TrapDisposition {
	errorLevel := d.errorLevel
	for _, predicate := range c.predicates {
		switch predicate.operator {
		case "EXIST", "ISDIR", "DIREXIST":
			view := d.fileView().snapshotDirectories()
			return awaitDOSFileIO(d, func() (bool, error) {
				return view.evaluateBatchCondition(c, numeric, errorLevel)
			}, done)
		}
	}
	run, err := (dosFileView{}).evaluateBatchCondition(c, numeric, errorLevel)
	return done(run, err)
}

func (d dosFileView) evaluateBatchCondition(c batchCondition, numeric bool, errorLevel byte) (bool, error) {
	// Consecutive dotted operators form a left-to-right group. Bare
	// operators join these groups from the right, as in existing scripts.
	// Evaluate every predicate, including file checks that can fail.
	var run bool
	for end := len(c.predicates); end > 0; {
		start := end - 1
		for start > 0 && strings.HasPrefix(c.predicates[start-1].join, ".") {
			start--
		}
		group, err := d.testBatchPredicate(c.predicates[start], numeric, errorLevel)
		if err != nil {
			return false, err
		}
		for i := start + 1; i < end; i++ {
			matched, err := d.testBatchPredicate(c.predicates[i], numeric, errorLevel)
			if err != nil {
				return false, err
			}
			group = joinBatchTests(c.predicates[i-1].join, group, matched)
		}
		run = joinBatchTests(c.predicates[end-1].join, group, run)
		end = start
	}
	return run, nil
}

func joinBatchTests(operator string, left, right bool) bool {
	switch operator {
	case "AND", ".AND.":
		return left && right
	case "OR", ".OR.":
		return left || right
	case "XOR", ".XOR.":
		return left != right
	default:
		return left
	}
}

func (d dosFileView) testBatchPredicate(c batchPredicate, numeric bool, errorLevel byte) (bool, error) {
	var matched bool
	switch c.operator {
	case "ERRORLEVEL":
		threshold, err := strconv.ParseUint(c.left, 10, 8)
		if err != nil {
			return false, errors.New(dosErrorLevelUsage)
		}
		matched = errorLevel >= byte(threshold)
	case "EXIST":
		exists, err := d.exists(c.left)
		if err != nil {
			return false, err
		}
		matched = exists
	case "ISDIR", "DIREXIST":
		exists, err := d.isDirectory(c.left)
		if err != nil {
			return false, err
		}
		matched = exists
	case "==", "EQ", "EQC", "NE", "LT", "LE", "GT", "GE":
		order := strings.Compare(c.left, c.right)
		if numeric && c.operator != "==" && c.operator != "EQC" {
			left, leftErr := dosLoopInteger(c.left)
			right, rightErr := dosLoopInteger(c.right)
			if leftErr == nil && rightErr == nil {
				order = left.compare(right)
			}
		}
		switch c.operator {
		case "==", "EQ", "EQC":
			matched = order == 0
		case "NE":
			matched = order != 0
		case "LT":
			matched = order < 0
		case "LE":
			matched = order <= 0
		case "GT":
			matched = order > 0
		case "GE":
			matched = order >= 0
		}
	}
	return matched != c.negated, nil
}

func (d dosFileView) isDirectory(spec string) (bool, error) {
	if strings.ContainsAny(spec, "*?") {
		return false, nil
	}
	drive, name, err := d.resolve(spec)
	if errors.Is(err, errDOSInvalidDrive) || errors.Is(err, diskfs.ErrInvalidPath) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	info, err := d.files.Stat(d.ctx, drive, name)
	switch dos2.FileStatus(err) {
	case 0:
		return info.IsDir(), nil
	case dos2.NoFile, dos2.NoDirectory, dos2.InvalidPath, dos2.DiskNotReady:
		return false, nil
	default:
		// FAT reports an invalid directory read for a regular path component.
		if errors.Is(err, fs.ErrInvalid) {
			return false, nil
		}
		return false, localize.Errorf("%s: %w", dosLocation{drive, name}, err)
	}
}

func (d dosFileView) exists(spec string) (bool, error) {
	// A bare drive or trailing separator supplies no filename to test.
	if !dosFileSpecHasLeaf(spec) {
		return false, nil
	}
	drive, name, err := d.resolve(spec)
	if err != nil {
		return false, err
	}
	exists, err := dos2.HasFile(d.ctx, d.files, drive, name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, localize.Errorf("%s: %w", dosLocation{drive, name}, err)
	}
	return exists, nil
}
