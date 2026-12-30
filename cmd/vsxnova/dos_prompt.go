package main

import (
	"strings"
	"unicode"

	msx "go.one-one.info/vsxnova/core"
)

const dosPromptRoom = 8

func (d *dosShell) promptDirectory(drive int) string {
	if d.DOS2() {
		return d.dosDriveView(drive)
	}
	return string(rune('A' + drive))
}

func (d *dosShell) readPrompt(done func([]byte) msx.TrapDisposition) msx.TrapDisposition {
	drive := int(d.DefaultDrive())
	text := d.promptDirectory(drive) + ">"
	setting, _ := d.lookupVariable("PROMPT")
	switch strings.ToUpper(setting) {
	case "", "ON":
		return done(d.formatPrompt(text))
	case "OFF":
		return done(d.formatPrompt(string(rune('A'+drive)) + ">"))
	}
	return withDOSExpansion(d, dosExpansionUsesFiles(setting), func(options dosExpandOptions) (string, error) {
		return expandDOSValues(setting, nil, nil, options.env)
	}, func(expanded string, err error) msx.TrapDisposition {
		if err == nil {
			text = expanded
		}
		return done(d.formatPrompt(text))
	})
}

func (d *dosShell) formatPrompt(text string) []byte {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, text)
	runes := []rune(text)
	limit := max(7, d.Columns()-dosPromptRoom)
	if len(runes) > limit {
		prefix := "..."
		if runes[0] == '[' {
			prefix = "[..."
		} else if runes[1] == ':' && runes[2] == '\\' {
			prefix = string(runes[:3]) + "..."
		}
		text = prefix + string(runes[len(runes)-(limit-len(prefix)):])
	}
	data, _ := d.codec.EncodeUTF8(text)
	return data
}

// MSX-DOS accepts a space or an equals sign after PROMPT. Keep the value a
// suffix of the input so the expansion pass can leave quoted templates intact.
func cutPromptAssignment(tail string) (string, bool) {
	const name = "PROMPT"
	tail = strings.TrimLeftFunc(tail, unicode.IsSpace)
	if len(tail) <= len(name) || !strings.EqualFold(tail[:len(name)], name) {
		return "", false
	}
	suffix := tail[len(name):]
	value := strings.TrimLeftFunc(suffix, unicode.IsSpace)
	if value, ok := strings.CutPrefix(value, "="); ok {
		return value, true
	}
	return value, value != "" && len(value) < len(suffix)
}

func quotedPromptAssignment(tail string) (raw, template string, ok bool) {
	raw, assigned := cutPromptAssignment(tail)
	value := strings.TrimSpace(raw)
	if !assigned || len(value) < 2 {
		return "", "", false
	}
	quote := value[0]
	if (quote != '"' && quote != '\'') || value[len(value)-1] != quote {
		return "", "", false
	}
	template = value[1 : len(value)-1]
	if strings.ContainsRune(template, rune(quote)) {
		return "", "", false
	}
	return raw, template, true
}
