package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/vsx"
)

func splitDOSInput(line string) (prompt, target string) {
	line = strings.TrimLeftFunc(line, unicode.IsSpace)
	text := strings.TrimRightFunc(line, unicode.IsSpace)
	at := strings.LastIndexFunc(text, unicode.IsSpace)
	if at < 0 {
		return "", line
	}
	word := strings.TrimLeftFunc(text[at:], unicode.IsSpace)
	start := len(text) - len(word)
	return line[:start], line[start:]
}

func dosInputName(target string) (string, bool) {
	name, percent := strings.CutPrefix(strings.TrimSpace(target), "%")
	name = strings.TrimPrefix(name, "%")
	return name, percent && !strings.ContainsRune(name, '%') && validDOSVariableName(name)
}

// %%name is a destination. Keep it literal even when a FOR variable has the
// same name, and still expand the prompt and trailing redirections.
func dosInputLiteral(command, tail string) (string, string) {
	end, quoted := len(tail), false
	for i, c := range tail {
		if c == '"' {
			quoted = !quoted
		} else if !quoted && strings.ContainsRune("<>|", c) {
			end = i
			break
		}
	}
	_, target, flags := splitDOSInputTarget(command, tail[:end])
	if _, ok := dosInputName(target); ok {
		return target, flags + tail[end:]
	}
	return "", ""
}

func splitDOSInputTarget(command, tail string) (prompt, target, flags string) {
	prompt, target = splitDOSInput(tail)
	if _, ok := dosInputName(target); ok || command != "INKEY" || prompt == "" {
		return prompt, target, ""
	}
	// The last word can be flags if the preceding word is a destination.
	before, name := splitDOSInput(prompt)
	if _, ok := dosInputName(name); ok {
		trimmed := strings.TrimRightFunc(name, unicode.IsSpace)
		return before, trimmed, name[len(trimmed):] + target
	}
	return prompt, target, ""
}

func (d *dosShell) inputCommand(command, tail string) msx.TrapDisposition {
	prompt, target, rawFlags := splitDOSInputTarget(command, strings.TrimSpace(tail))
	name, ok := dosInputName(target)
	var flags uint64
	var err error
	if rawFlags != "" {
		flags, err = strconv.ParseUint(strings.TrimSpace(rawFlags), 10, 3)
	}
	if !ok || err != nil {
		return d.commandError(errors.New(dosFileHelp[command]))
	}
	if _, err := d.lookupVariable(name); err != nil {
		return d.commandError(err)
	}
	text := strings.TrimRightFunc(prompt, unicode.IsSpace)
	prompt = unquoteDOSValue(text) + prompt[len(text):]
	line := command == "INPUT"
	limit := 1
	if line {
		limit = vsx.DOSCommandTailLimit
	}
	return d.message(prompt, func() msx.TrapDisposition {
		return d.ReadRedirectedInput(limit, line, func(data []byte, redirected bool, err error) msx.TrapDisposition {
			if err != nil {
				return d.reportCommandError(err, false)
			}
			if redirected {
				if line {
					return d.finishInputLine(name, data, true)
				}
				if len(data) == 0 {
					return d.setVariable(name, "")
				}
				return d.finishInputKey(name, data, flags)
			}
			if line {
				return d.ReadCommand(vsx.CommandInput{EscapeClears: true}, func(data []byte) msx.TrapDisposition {
					if data == nil {
						return d.cancelInput()
					}
					return d.finishInputLine(name, data, false)
				})
			}
			read := d.ReadKey
			if flags&1 != 0 {
				read = d.ReadPendingKey
			} else if flags == 0 {
				read = d.ReadFreshKey
			}
			return d.readInputKey(read, func(data []byte) msx.TrapDisposition {
				if flags&2 != 0 && data[0] != 0 {
					d.DiscardKeys()
				}
				return d.finishInputKey(name, data, flags)
			})
		})
	})
}

func (d *dosShell) readInputKey(read func(func(byte) msx.TrapDisposition) msx.TrapDisposition, done func([]byte) msx.TrapDisposition) msx.TrapDisposition {
	return read(func(key byte) msx.TrapDisposition {
		if key == 1 { // GRAPH prefixes one logical keyboard character.
			return d.ReadKey(func(glyph byte) msx.TrapDisposition {
				return done([]byte{key, glyph})
			})
		}
		return done([]byte{key})
	})
}

func (d *dosShell) pauseCommand(tail string) msx.TrapDisposition {
	prompt := "Strike a key when ready "
	if d.DOS2() {
		prompt = "Press any key to continue "
		if comment := strings.TrimSpace(tail); comment != "" {
			prompt = comment + "\r\n" + prompt
		}
	}
	return d.message(prompt, func() msx.TrapDisposition {
		return d.ReadRedirectedInput(1, false, func(data []byte, redirected bool, err error) msx.TrapDisposition {
			if err != nil {
				return d.consoleMessage(d.format("Standard input error: %s\r\n", d.errorText(err)), func() msx.TrapDisposition {
					return d.abortInput(dos2.FileStatus(err))
				})
			}
			if !redirected {
				return d.readInputKey(d.ReadFreshKey, func(data []byte) msx.TrapDisposition {
					return d.finishPause(data, false)
				})
			}
			if len(data) == 0 {
				return d.consoleMessage(d.text("Standard input error: End of file\r\n"), func() msx.TrapDisposition {
					return d.abortInput(dos2.EndOfFile)
				})
			}
			return d.finishPause(data, true)
		})
	})
}

func (d *dosShell) finishPause(data []byte, redirected bool) msx.TrapDisposition {
	key := data[0]
	if key == 3 {
		if redirected {
			return d.completeDOSCommand(dosSuccess)
		}
		return d.consoleMessage("^C\r\n", d.cancelInput)
	}
	output := []byte("\r\n")
	printable := key >= 0x20 && key != 0x7f
	graphic := len(data) == 2 && data[1] >= 0x40 && data[1] <= 0x5f
	echoControl := redirected && (key == '\r' || key == '\n' || key == 0x7f)
	if d.DOS2() && (printable || graphic || echoControl) {
		output = append(data, output...)
	}
	return d.writeOutput(output, func() msx.TrapDisposition {
		return d.completeDOSCommand(dosSuccess)
	})
}

func (d *dosShell) finishInputLine(name string, data []byte, echo bool) msx.TrapDisposition {
	value, err := d.codec.DecodeBIOS(data)
	if err != nil {
		return d.commandError(err)
	}
	if echo {
		return d.message(value+"\r\n", func() msx.TrapDisposition { return d.setVariable(name, value) })
	}
	return d.setVariable(name, value)
}

func (d *dosShell) finishInputKey(name string, data []byte, flags uint64) msx.TrapDisposition {
	if flags&4 != 0 {
		switch data[0] {
		case 0:
			return d.setVariable(name, "")
		case 3:
			return d.consoleMessage("^C\r\n", d.cancelInput)
		default:
			return d.setVariable(name, fmt.Sprintf("%X", data))
		}
	}
	if len(data) == 1 {
		switch key := data[0]; {
		case key == 3:
			return d.consoleMessage("^C\r\n", d.cancelInput)
		case key == 0:
			return d.setVariable(name, "")
		case key < 0x20:
			// Keep control keys in the variable without sending them to the display.
			return d.message("\r\n", func() msx.TrapDisposition { return d.setVariable(name, string(data)) })
		}
	}
	return d.finishInputLine(name, data, true)
}

func (d *dosShell) cancelInput() msx.TrapDisposition {
	return d.handleKeyboardBreak(3, nil, func() msx.TrapDisposition { return d.abortInput(dos2.ControlC) })
}

func (d *dosShell) abortInput(status dos2.Status) msx.TrapDisposition {
	d.stopPipeline()
	if d.batch == nil {
		d.errorLevel = dosFailure
		return d.completeDOSCommand(byte(status))
	}
	return d.confirm(d.text("Terminate batch file"), func(answer byte) msx.TrapDisposition {
		if answer == 'Y' {
			return d.finishCommandBatches(false, func(err error) msx.TrapDisposition {
				if err != nil {
					return d.commandError(err)
				}
				d.errorLevel, d.commandStatus = dosFailure, byte(status)
				d.internalStatus = byte(status)
				return d.ResumeShell()
			})
		}
		d.errorLevel = dosFailure
		return d.completeDOSCommand(byte(status))
	})
}
