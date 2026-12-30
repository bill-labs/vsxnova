package main

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/guestenv"
	"go.one-one.info/vsxnova/internal/localize"
)

func (d *dosShell) expandVariable(name string) (string, error) {
	switch strings.ToUpper(name) {
	case "?":
		return strconv.Itoa(int(d.programStatus)), nil
	case "_?":
		return strconv.Itoa(int(d.internalStatus)), nil
	case "_ERROR":
		if d.DOS2() {
			return strconv.Itoa(int(d.commandStatus)), nil
		}
	case "_DISK":
		return string(rune('A' + d.DefaultDrive())), nil
	case "_CWD":
		return d.promptDirectory(int(d.DefaultDrive())), nil
	case "_HOSTPATH":
		return d.hostDirectoryName(int(d.DefaultDrive())), nil
	}
	return d.lookupVariable(name)
}

func (d *dosShell) lookupVariable(name string) (string, error) {
	env, err := d.Environment()
	if err != nil {
		return "", err
	}
	value, err := env.Lookup(name)
	if err != nil {
		return "", localize.Errorf("%s: %w", name, err)
	}
	return value, nil
}

func (d *dosShell) setVariable(name, value string) msx.TrapDisposition {
	if err := d.assignEnvironment(name, value); err != nil {
		return d.commandError(err)
	}
	return d.completeCommand(dosSuccess)
}

func (d *dosShell) assignEnvironment(name, value string) error {
	if name == "" {
		return localize.New("Specify an environment variable name")
	}
	if err := d.SetEnvironment(name, value); err != nil {
		return localize.Errorf("%s: %w", name, err)
	}
	if d.batch != nil && strings.EqualFold(name, "ECHO") {
		d.batch.echo = strings.EqualFold(value, "ON")
	}
	return nil
}

func (d *dosShell) setCommand(tail string) msx.TrapDisposition {
	text := strings.TrimSpace(tail)
	if text == "" {
		env, err := d.Environment()
		if err != nil {
			return d.commandError(err)
		}
		items, err := env.Entries()
		if err != nil {
			return d.commandError(err)
		}
		slices.SortFunc(items, func(a, b dos2.EnvironmentEntry) int { return strings.Compare(a.Name, b.Name) })
		var output strings.Builder
		for _, item := range items {
			fmt.Fprintf(&output, "%s=%s\r\n", item.Name, item.Value)
		}
		return d.commandResult(output.String(), dosSuccess)
	}
	if _, value, ok := quotedPromptAssignment(text); ok {
		return d.setVariable("PROMPT", value)
	}
	if value, ok := cutPromptAssignment(text); ok {
		return d.setVariable("PROMPT", strings.TrimSpace(value))
	}
	text = unquoteDOSValue(text)
	name, tail := cutBatchWord(text)
	if !strings.ContainsRune(name, '=') && tail != "" && !strings.HasPrefix(tail, "=") {
		return d.assignDOSVariable(name, tail)
	}
	if name, value, ok := strings.Cut(text, "="); ok {
		return d.assignDOSVariable(strings.TrimSpace(name), value)
	}
	return d.showVariable(name)
}

func (d *dosShell) assignDOSVariable(name, value string) msx.TrapDisposition {
	if guestenv.Persistent(strings.ToUpper(name)) {
		value = unquoteDOSValue(strings.TrimSpace(value))
	}
	return d.setVariable(name, value)
}

const dosUnsetNotFound = 2

type dosUnsetMissing string

func (e dosUnsetMissing) Error() string {
	return string(e)
}

func (e dosUnsetMissing) Unwrap() error { return dos2.Status(dosUnsetNotFound) }

func (d *dosShell) unsetCommand(args []string) msx.TrapDisposition {
	patterns, flags, err := dosFileOptions(args, "Q")
	if err != nil {
		return d.commandError(err)
	}
	if len(patterns) == 0 {
		return d.commandError(localize.New("Use UNSET [/Q] name [name ...]"))
	}
	env, err := d.Environment()
	if err != nil {
		return d.commandError(err)
	}
	entries, err := env.Entries()
	if err != nil {
		return d.commandError(err)
	}

	var missing []string
	var remove []string
	for _, pattern := range patterns {
		before := len(remove)
		if validDOSVariableName(pattern) {
			folded := strings.ToUpper(pattern)
			entries = slices.DeleteFunc(entries, func(entry dos2.EnvironmentEntry) bool {
				match, _ := path.Match(folded, strings.ToUpper(entry.Name))
				if match {
					remove = append(remove, entry.Name)
				}
				return match
			})
		}
		if len(remove) == before {
			missing = append(missing, pattern)
		}
	}
	for _, name := range remove {
		if err := d.assignEnvironment(name, ""); err != nil {
			return d.commandError(err)
		}
	}
	if len(missing) == 0 {
		return d.completeCommand(dosSuccess)
	}
	if flags["Q"] {
		d.errorLevel = dosFailure
		return d.completeDOSCommand(dosUnsetNotFound)
	}
	return d.commandError(dosUnsetMissing(d.format("Not in environment: %s", strings.Join(missing, ", "))))
}

func (d *dosShell) showVariable(name string) msx.TrapDisposition {
	value, err := d.lookupVariable(name)
	if err != nil {
		return d.commandError(err)
	}
	return d.commandResult(strings.ToUpper(name)+"="+value+"\r\n", dosSuccess)
}

func (d *dosShell) pathCommand(tail string) msx.TrapDisposition {
	text := strings.TrimSpace(tail)
	if text == "" {
		return d.showVariable("PATH")
	}
	if text == ";" {
		text = ""
	}
	return d.setVariable("PATH", text)
}

func unquoteDOSValue(text string) string {
	if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
		return text[1 : len(text)-1]
	}
	return text
}

// Expansion uses the active shell for variables and functions that refer to
// its drives. Pure callers can supply variables without a filesystem.
type dosExpansion interface {
	expandVariable(name string) (string, error)
	expandFunction(name, argument string) (string, error)
}

type dosExpansionSnapshot struct {
	files    dosFileView
	values   map[string]string
	hostPath func() string
	lookup   dosVariableLookup
	timers   [3]dosTimer
	tick     uint64
}

func (s dosExpansionSnapshot) expandVariable(name string) (string, error) {
	key := strings.ToUpper(name)
	if key == "_HOSTPATH" {
		return s.hostPath(), nil
	}
	if value, ok := s.values[key]; ok {
		return value, nil
	}
	return s.lookup.expandVariable(name)
}

func (s dosExpansionSnapshot) expandFunction(name, argument string) (string, error) {
	return s.files.fileExpansion(name, argument, func(argument string) (string, error) {
		return dosTimerValue(s.timers, s.tick, argument)
	})
}

func (d *dosShell) snapshotExpansion() dosExpansionSnapshot {
	env, envErr := d.Environment()
	if envErr == nil {
		env = env.Snapshot()
	}
	values := make(map[string]string, 5)
	for _, name := range []string{"?", "_?", "_DISK", "_CWD"} {
		values[name], _ = d.expandVariable(name)
	}
	if d.DOS2() {
		values["_ERROR"], _ = d.expandVariable("_ERROR")
	}
	return dosExpansionSnapshot{
		files: d.fileView().snapshotDirectories(), values: values,
		hostPath: d.hostDirectoryLookup(int(d.DefaultDrive())), timers: d.timers, tick: d.MasterTicks(),
		lookup: func(name string) (string, error) {
			if envErr != nil {
				return "", envErr
			}
			value, err := env.Lookup(name)
			if err != nil {
				return "", localize.Errorf("%s: %w", name, err)
			}
			return value, nil
		},
	}
}

// The expansion parser still determines which references are active. This
// scan only decides whether its evaluation might need host storage.
func dosExpansionUsesFiles(text string) bool {
	for text != "" {
		_, rest, found := strings.Cut(text, "%")
		if !found {
			return false
		}
		if name, _ := dosFunctionPrefix(rest); isDOSFileFunction(name) {
			return true
		}
		if name, _ := cutDOSVariable(rest); strings.EqualFold(name, "_HOSTPATH") {
			return true
		}
		text = rest
	}
	return false
}

type dosExpandOptions struct {
	env        dosExpansion
	parameters dosParameter
	loop       dosParameter
}

func withDOSExpansion[T any](d *dosShell, hostIO bool, evaluate func(dosExpandOptions) (T, error), done func(T, error) msx.TrapDisposition) msx.TrapDisposition {
	if !hostIO {
		value, err := evaluate(dosExpandOptions{d, d.batch.parameters(), d.forVariable})
		return done(value, err)
	}
	options := dosExpandOptions{env: d.snapshotExpansion()}
	if batch := d.batch; batch != nil {
		snapshot := dosBatch{btm: batch.btm, args: slices.Clone(batch.args), rawArgs: slices.Clone(batch.rawArgs)}
		options.parameters = snapshot.parameters()
	}
	bindings := slices.Collect(d.loopBindings())
	options.loop = func(key string) (string, int) { return expandDOSLoopVariable(key, slices.Values(bindings)) }
	return awaitDOSFileIO(d, func() (T, error) { return evaluate(options) }, done)
}

func (o dosExpandOptions) values(text string) (string, error) {
	return expandDOSValues(text, o.parameters, o.loop, o.env)
}

func (o dosExpandOptions) line(text string) (string, error) {
	return expandDOSLine(text, o.parameters, o.loop, o.env)
}

func (o dosExpandOptions) part(text string) (string, error) {
	return expandDOSLinePart(text, o.parameters, o.loop, o.env)
}

type dosVariableLookup func(string) (string, error)

func (lookup dosVariableLookup) expandVariable(name string) (string, error) {
	return lookup(name)
}

func (dosVariableLookup) expandFunction(name, argument string) (string, error) {
	return evalDOSFunction(name, argument)
}

// Expand once, preserving DOS batch parameters and doubled percent signs.
func expandDOSCommand(line string, args []string, loopVariable dosParameter, lookup func(string) (string, error)) (string, error) {
	return expandDOSLine(line, (&dosBatch{args: args, rawArgs: args}).parameters(), loopVariable, dosVariableLookup(lookup))
}

func (b *dosBatch) parameters() dosParameter {
	if b == nil || b.args == nil {
		return nil
	}
	return func(key string) (string, int) {
		i := 0
		for i < len(key) && key[i] >= '0' && key[i] <= '9' {
			i++
			if !b.btm {
				break
			}
		}
		if i < len(key) && key[i] == '&' {
			at := uint64(1)
			if i != 0 {
				var err error
				at, err = strconv.ParseUint(key[:i], 10, 8)
				if err != nil {
					return "", i + 1
				}
			}
			if at >= uint64(len(b.rawArgs)) {
				return "", i + 1
			}
			return strings.Join(b.rawArgs[at:], " "), i + 1
		}
		if i == 0 {
			return "", 0
		}
		at, err := strconv.ParseUint(key[:i], 10, 8)
		if err != nil || at >= uint64(len(b.args)) {
			return "", i
		}
		return b.args[at], i
	}
}

// A positional parameter starts just after %. Zero bytes means that this
// percent sign still needs ordinary environment-variable processing.
type dosParameter func(string) (value string, used int)

func expandDOSLine(line string, parameter, loopVariable dosParameter, env dosExpansion) (string, error) {
	literal, rest := dosLiteralValue(line)
	if strings.ContainsRune(line, '|') {
		// Protect the deferred input destination or group body of every
		// stage. A FOR, GLOBAL or EXCEPT tail can include the whole pipe.
		var joined strings.Builder
		start := 0
		literalEnd := len(line) - len(rest)
		literalStart := literalEnd - len(literal)
		for i, ch := range dosLineSyntax(line) {
			if ch != '|' || i >= literalStart && i < literalEnd {
				continue
			}
			part, err := expandDOSLinePart(line[start:i], parameter, loopVariable, env)
			if err != nil {
				return "", err
			}
			joined.WriteString(part)
			joined.WriteByte(ch)
			start = i + 1
			if i+1 < len(line) && line[i+1] == '&' {
				joined.WriteByte('&')
				start++
			}
		}
		if start != 0 {
			part, err := expandDOSLinePart(line[start:], parameter, loopVariable, env)
			if err != nil {
				return "", err
			}
			if joined.Len()+len(part) > maxBatchSize {
				return "", localize.New("Expanded command is too long")
			}
			joined.WriteString(part)
			return joined.String(), nil
		}
	}
	return expandDOSLinePart(line, parameter, loopVariable, env)
}

func expandDOSLinePart(line string, parameter, loopVariable dosParameter, env dosExpansion) (string, error) {
	literal, rest := dosLiteralValue(line)
	expanded, err := expandDOSValues(line[:len(line)-len(literal)-len(rest)], parameter, loopVariable, env)
	if err != nil {
		return "", err
	}
	ending, err := expandDOSValues(rest, parameter, loopVariable, env)
	if err != nil {
		return "", err
	}
	if len(expanded)+len(literal)+len(ending) > maxBatchSize {
		return "", localize.New("Expanded command is too long")
	}
	return expanded + literal + ending, nil
}

func expandDOSValues(line string, parameter, loopVariable dosParameter, env dosExpansion) (string, error) {
	return expandDOSValuesAtDepth(line, parameter, loopVariable, env, 0)
}

func expandDOSValuesAtDepth(line string, parameter, loopVariable dosParameter, env dosExpansion, depth int) (string, error) {
	var result strings.Builder
	for len(line) > 0 {
		prefix, rest, found := strings.Cut(line, "%")
		result.WriteString(prefix)
		if !found {
			break
		}
		line = rest
		var value string
		var used int
		if parameter != nil && line != "" {
			value, used = parameter(line)
		}
		if used == 0 && loopVariable != nil && line != "" {
			value, used = loopVariable(line)
		}
		name, functionPrefix := dosFunctionPrefix(line)
		switch {
		case line == "":
			result.WriteByte('%')
		case used != 0:
			result.WriteString(value)
			line = line[used:]
		case strings.HasPrefix(line, "%"):
			result.WriteByte('%')
			if parameter == nil {
				result.WriteByte('%')
			}
			line = line[1:]
		case functionPrefix != 0:
			if depth >= maxDOSFunctionDepth {
				return "", localize.New("Shell functions are nested too deeply")
			}
			expression, tail, err := cutDOSFunction(line[functionPrefix:])
			if err != nil {
				return "", err
			}
			expression, err = expandDOSValuesAtDepth(expression, parameter, loopVariable, env, depth+1)
			if err != nil {
				return "", err
			}
			value, err := env.expandFunction(name, expression)
			if err != nil {
				return "", err
			}
			result.WriteString(value)
			line = tail
		default:
			key, used := cutDOSVariable(line)
			if used == 0 {
				result.WriteByte('%')
			} else {
				value, err := env.expandVariable(key)
				if err != nil {
					return "", err
				}
				result.WriteString(value)
				line = line[used:]
			}
		}
		if result.Len() > maxBatchSize {
			return "", localize.New("Expanded command is too long")
		}
	}
	return result.String(), nil
}

// Closed names keep the existing DOS syntax. A bare 4DOS name stops at
// punctuation or whitespace so that expressions such as %N-1 stay usable.
func cutDOSVariable(line string) (name string, used int) {
	if name, _, closed := strings.Cut(line, "%"); closed && validDOSVariableName(name) {
		return name, len(name) + 1
	}
	switch {
	case strings.HasPrefix(line, "_?"):
		return "_?", 2
	case strings.HasPrefix(line, "?"):
		return "?", 1
	}
	if line == "" || !dosIdentifierStart(line[0]) {
		return "", 0
	}
	end := 1
	for end < len(line) && dosIdentifierByte(line[end]) {
		end++
	}
	return line[:end], end
}

func validDOSVariableName(key string) bool {
	return key != "" && !strings.ContainsAny(key, `:;.,=+\<>|/"[]`) &&
		strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// Keep definitions, input destinations and commands with deferred expansion literal.
func dosLiteralValue(line string) (literal, rest string) {
	command := strings.TrimPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "@")
	for {
		if body, _, ok := splitDOSGroup(command); ok {
			return body, command[1+len(body):]
		}
		name, tail := cutBatchControlWord(command)
		switch name {
		case "ALIAS":
			_, value, ok := strings.Cut(tail, "=")
			quoted := strings.TrimSpace(value)
			if ok && len(quoted) >= 2 && quoted[0] == '`' && quoted[len(quoted)-1] == '`' {
				return value, ""
			}
		case "SET":
			if raw, _, ok := quotedPromptAssignment(tail); ok {
				return raw, ""
			}
		case "DATE":
			return dosDateLayoutLiteral(tail)
		case "INPUT", "INKEY":
			return dosInputLiteral(name, tail)
		case "FOR":
			if _, _, _, _, err := cutDOSFor(tail); err == nil {
				return tail, ""
			}
		case "GLOBAL", "EXCEPT", "ON":
			return tail, ""
		case "THEN", "ELSE", "ENDIFF":
			command = tail
			continue
		case "IF", "IFF":
			condition, err := parseBatchCondition(tail, name == "IFF")
			if err != nil {
				return "", ""
			}
			command = condition.command
			continue
		}
		return "", ""
	}
}

// DATE's +FORMAT argument owns its percent directives. Leave a format
// supplied entirely through a closed variable available for DOS expansion.
func dosDateLayoutLiteral(tail string) (literal, rest string) {
	start, redirect := 0, false
	for i, ch := range dosLineSyntax(tail) {
		r, width := utf8.DecodeRuneInString(tail[i:])
		if !unicode.IsSpace(r) && !strings.ContainsRune("<>|", rune(ch)) {
			continue
		}
		word := tail[start:i]
		if word != "" {
			if !redirect && isDOSDateLayout(word) {
				return word, tail[i:]
			}
			redirect = false
		}
		if ch == '|' {
			return "", ""
		}
		if ch == '<' || ch == '>' {
			redirect = true
		}
		start = i + width
	}
	if !redirect && isDOSDateLayout(tail[start:]) {
		return tail[start:], ""
	}
	return "", ""
}

func isDOSDateLayout(word string) bool {
	format, plus := strings.CutPrefix(strings.ReplaceAll(word, `"`, ""), "+")
	if !plus || format == "" || dosDecimalDigit(format[0]) {
		return false
	}
	if name, percent := strings.CutPrefix(format, "%"); percent {
		if name, closed := strings.CutSuffix(name, "%"); closed &&
			!strings.ContainsRune(name, '%') && validDOSVariableName(name) {
			return false
		}
	}
	return true
}
