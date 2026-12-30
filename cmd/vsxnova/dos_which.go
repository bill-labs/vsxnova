package main

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const dosWhichNotFound = 2

func (d *dosShell) whichCommand(tail string) msx.TrapDisposition {
	if strings.TrimSpace(tail) == "" {
		return d.commandError(localize.New("Use WHICH command [command ...]"))
	}
	var output strings.Builder
	status := byte(dosSuccess)
	var search *dosProgramSearch
	var next func() msx.TrapDisposition
	next = func() msx.TrapDisposition {
		for tail != "" {
			word, rest, err := nextDOSWord(tail)
			if err != nil {
				return d.commandError(err)
			}
			if word == "" {
				break
			}
			tail = rest
			word, bypass := strings.CutPrefix(word, "*")
			key := strings.ToUpper(word)
			if d.batch != nil {
				switch key {
				case "ELSEIFF", "ELSE", "THEN", "ENDIFF", "DO", "ENDDO", "SWITCH", "CASE", "DEFAULT", "ENDSWITCH", "TEXT", "ENDTEXT":
					// These words are recognized by the batch reader before alias expansion.
					bypass = true
				}
			}
			name := strings.ReplaceAll(word, `"`, "")
			if body, ok := d.commandAlias(key, bypass); ok {
				fmt.Fprint(&output, d.format("%s is an alias: %s\r\n", name, body))
				continue
			}
			if _, ok := vbdosDrive(strings.ToUpper(name)); ok {
				fmt.Fprint(&output, d.format("%s selects a drive\r\n", name))
				continue
			}
			if d.hasDOSBuiltin(strings.ToUpper(name)) {
				fmt.Fprint(&output, d.format("%s is an internal command\r\n", name))
				continue
			}
			if search == nil {
				snapshot := d.programSearch()
				search = &snapshot
			}
			var program dosProgramFile
			return d.AwaitHostIO(func() {
				program, err = search.lookup(name)
			}, func() msx.TrapDisposition {
				switch {
				case errors.Is(err, fs.ErrNotExist), errors.Is(err, errBadDOSCommand):
					fmt.Fprint(&output, d.format("%s is an unknown command\r\n", name))
					status = dosWhichNotFound
				case err != nil:
					return d.commandError(localize.Errorf("%s: %w", name, err))
				case programExtension(program.name) == ".COM":
					fmt.Fprint(&output, d.format("%s is an external: %s\r\n", name, program.entry.location))
				default:
					fmt.Fprint(&output, d.format("%s is a batch file: %s\r\n", name, program.entry.location))
				}
				return next()
			})
		}
		return d.commandResult(output.String(), status)
	}
	return next()
}
