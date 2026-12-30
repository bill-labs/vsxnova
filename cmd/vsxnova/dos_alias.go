package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"unicode"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const maxAliasDepth = 32

const dosAliasUsage = "Use ALIAS [name[=command]] or ALIAS /R file [file ...]"

func (d *dosShell) commandAlias(key string, bypass bool) (string, bool) {
	if bypass || key == "IFF" && d.batch != nil {
		return "", false
	}
	value, ok := d.aliases[key]
	return value, ok
}

func (d *dosShell) aliasCommand(tail string) msx.TrapDisposition {
	if tail == "" {
		var output strings.Builder
		for _, name := range slices.Sorted(maps.Keys(d.aliases)) {
			fmt.Fprintf(&output, "%s=%s\r\n", name, d.aliases[name])
		}
		return d.commandResult(output.String(), dosSuccess)
	}

	name, value, assignment := strings.Cut(tail, "=")
	name = strings.ToUpper(strings.TrimSpace(name))
	if !validDOSAliasName(name) {
		return d.commandError(errors.New(dosAliasUsage))
	}
	if !assignment {
		if value, ok := d.aliases[name]; ok {
			return d.commandResult(value+"\r\n", dosSuccess)
		}
		return d.completeCommand(dosSuccess)
	}

	d.aliases = setDOSAlias(d.aliases, name, value)
	return d.completeCommand(dosSuccess)
}

func validDOSAliasName(name string) bool {
	return name != "" && !strings.ContainsAny(name, `*?"%:/\`) && strings.IndexFunc(name, unicode.IsSpace) < 0
}

func setDOSAlias(aliases map[string]string, name, value string) map[string]string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '`' && value[len(value)-1] == '`' {
		value = strings.TrimSpace(value[1 : len(value)-1])
	}
	if value == "" {
		delete(aliases, name)
	} else {
		if aliases == nil {
			aliases = make(map[string]string)
		}
		aliases[name] = value
	}
	return aliases
}

func (d *dosShell) loadAliases(paths []string) msx.TrapDisposition {
	if len(paths) == 0 {
		return d.commandError(errors.New(dosAliasUsage))
	}
	view := d.fileView().snapshotDirectories()
	aliases := maps.Clone(d.aliases)
	return awaitDOSFileIO(d, func() (map[string]string, error) {
		return readDOSAliases(view, paths, aliases)
	}, func(aliases map[string]string, err error) msx.TrapDisposition {
		if err == nil {
			d.aliases = aliases
		}
		return d.finishFileChange(err)
	})
}

func readDOSAliases(view dosFileView, paths []string, aliases map[string]string) (map[string]string, error) {
	for _, spec := range paths {
		drive, name, err := view.resolve(spec)
		if err != nil {
			return nil, localize.Errorf("%s: %w", spec, err)
		}
		location := dosLocation{drive, name}
		if view.excludes(location) {
			return nil, localize.Errorf("%s: %w", location, fs.ErrNotExist)
		}
		info, err := view.files.Stat(view.ctx, drive, name)
		if err != nil {
			return nil, localize.Errorf("%s: %w", location, err)
		}
		if info.Type&diskfs.TypeRegular == 0 {
			return nil, localize.Errorf("%s: expected an alias list file", location)
		}
		err = view.scanTextFile(location, func(_ int, line string) error {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, ":") {
				return nil
			}
			name, value := line, ""
			if at := strings.IndexFunc(line, func(r rune) bool { return r == '=' || unicode.IsSpace(r) }); at >= 0 {
				name = line[:at]
				value = strings.TrimPrefix(strings.TrimSpace(line[at:]), "=")
			}
			name = strings.ToUpper(name)
			if !validDOSAliasName(name) {
				return localize.New("Invalid alias name")
			}
			aliases = setDOSAlias(aliases, name, value)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return aliases, nil
}

func (d *dosShell) unaliasCommand(tail string) msx.TrapDisposition {
	names := strings.Fields(strings.ToUpper(tail))
	if len(names) == 0 {
		return d.commandError(localize.Errorf("Use UNALIAS name [name ...] or UNALIAS *"))
	}
	if len(names) == 1 && names[0] == "*" {
		clear(d.aliases)
		return d.completeCommand(dosSuccess)
	}
	for _, name := range names {
		if _, ok := d.aliases[name]; !ok {
			return d.commandError(localize.Errorf("Alias not defined: %s", name))
		}
	}
	for _, name := range names {
		delete(d.aliases, name)
	}
	return d.completeCommand(dosSuccess)
}

type dosAliasParameters struct {
	args, tails [10]string
	consumed    int
}

func readDOSAliasParameters(name, tail string) (dosAliasParameters, error) {
	var params dosAliasParameters
	params.args[0], params.tails[0] = name, tail
	for i := 1; i < len(params.args); i++ {
		word, rest, err := nextDOSWord(params.tails[i-1])
		if err != nil {
			return params, err
		}
		if word == "" {
			break
		}
		params.args[i], params.tails[i] = word, rest
	}
	return params, nil
}

func (p *dosAliasParameters) next(key string) (string, int) {
	if key[0] == '&' {
		p.consumed = len(p.args)
		return strings.TrimLeftFunc(p.tails[0], unicode.IsSpace), 1
	}
	if key[0] < '0' || key[0] > '9' {
		return "", 0
	}
	n := int(key[0] - '0')
	if len(key) > 1 && key[1] == '&' {
		p.consumed = len(p.args)
		return p.args[n] + p.tails[n], 2
	}
	p.consumed = max(p.consumed, n)
	return p.args[n], 1
}

func (p *dosAliasParameters) remaining() string {
	if p.consumed < len(p.tails) {
		return p.tails[p.consumed]
	}
	return ""
}

func expandDOSAlias(body, name, tail string, loopVariable dosParameter, env dosExpansion) (string, error) {
	params, err := readDOSAliasParameters(name, tail)
	if err != nil {
		return "", err
	}
	line, err := expandDOSLine(body, params.next, loopVariable, env)
	if err != nil {
		return "", err
	}
	return checkDOSAliasLength(line + params.remaining())
}

// Bind positional parameters once. Environment references and functions in
// a compound alias are evaluated later, when each command actually runs.
func bindCompoundAlias(body, name, tail string) (string, error) {
	params, err := readDOSAliasParameters(name, tail)
	if err != nil {
		return "", err
	}
	var bound strings.Builder
	for body != "" {
		prefix, key, found := strings.Cut(body, "%")
		bound.WriteString(prefix)
		if !found {
			break
		}
		if strings.HasPrefix(key, "%") {
			bound.WriteString("%%")
			body = key[1:]
			continue
		}
		if key != "" {
			if value, used := params.next(key); used != 0 {
				bound.WriteString(value)
				body = key[used:]
				continue
			}
			if variable, rest, closed := strings.Cut(key, "%"); closed && validDOSVariableName(variable) {
				bound.WriteString("%" + variable + "%")
				body = rest
				continue
			}
		}
		bound.WriteByte('%')
		body = key
	}
	line, extra := bound.String(), params.remaining()
	if group, rest, ok := splitDOSGroup(line); ok {
		return checkDOSAliasLength("(" + group + extra + ")" + rest)
	}
	return checkDOSAliasLength(line + extra)
}

func checkDOSAliasLength(line string) (string, error) {
	if len(line) > maxBatchSize {
		return "", localize.Errorf("Expanded command is too long")
	}
	return line, nil
}
