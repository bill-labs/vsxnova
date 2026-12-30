package main

import (
	"go.one-one.info/vsxnova/internal/localize"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxDOSFunctionDepth = 32

func dosIdentifierStart(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_'
}

func dosIdentifierByte(c byte) bool {
	return dosIdentifierStart(c) || dosDecimalDigit(c)
}

func dosDecimalDigit(c byte) bool { return c >= '0' && c <= '9' }

func dosFunctionPrefix(text string) (name string, length int) {
	if len(text) < 3 || text[0] != '@' {
		return "", 0
	}
	i := 1
	for ; i < len(text) && dosIdentifierByte(text[i]); i++ {
	}
	if i == 1 || i == len(text) || text[i] != '[' {
		return "", 0
	}
	return strings.ToUpper(text[1:i]), i + 1
}

// The caller passes the text after the opening bracket. Preserve quoted
// delimiters and nested calls until their arguments are expanded.
func cutDOSFunction(text string) (argument, rest string, err error) {
	depth := 1
	var quote byte
	for i := range len(text) {
		c := text[i]
		if quote != 0 {
			if quote == c {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '`':
			quote = c
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return text[:i], text[i+1:], nil
			}
		}
	}
	return "", "", localize.New("Unterminated shell function")
}

func evalDOSFunction(name, argument string) (string, error) {
	switch name {
	case "EVAL":
		return evalDOSExpression(argument)
	case "LEN":
		return strconv.Itoa(utf8.RuneCountInString(argument)), nil
	case "UPPER":
		return strings.ToUpper(argument), nil
	case "LOWER":
		return strings.ToLower(argument), nil
	case "SUBSTR":
		return dosSubstring(argument)
	case "INDEX":
		return dosIndex(argument)
	case "WORD":
		return dosWord(argument)
	case "FILENAME", "NAME", "EXT", "PATH":
		file := unquoteDOSValue(strings.TrimSpace(argument))
		leafStart := strings.LastIndexAny(file, `:\/`) + 1
		leaf := file[leafStart:]
		if name == "PATH" {
			return file[:leafStart], nil
		}
		if name == "FILENAME" {
			return leaf, nil
		}
		dot := strings.LastIndexByte(leaf, '.')
		if name == "EXT" {
			if dot < 0 {
				return "", nil
			}
			return leaf[dot+1:], nil
		}
		if dot >= 0 {
			leaf = leaf[:dot]
		}
		return leaf, nil
	default:
		return "", localize.Errorf("Unknown shell function @%s", name)
	}
}

func cutDOSFunctionArgument(text string) (argument, rest string, comma bool) {
	var quote rune
	for i, c := range text {
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '`':
			quote = c
		case ',':
			return text[:i], text[i+1:], true
		}
	}
	return text, "", false
}

func dosSubstring(argument string) (string, error) {
	text, indices, comma := cutDOSFunctionArgument(argument)
	if !comma {
		return "", localize.New("Use @SUBSTR[text,start[,length]]")
	}
	return sliceDOSString(text, indices)
}

func sliceDOSString(text, indices string) (string, error) {
	startText, lengthText, explicitLength := strings.Cut(indices, ",")
	start, err := strconv.Atoi(strings.TrimSpace(startText))
	if err != nil || start < 0 {
		return "", localize.New("Invalid @SUBSTR start")
	}
	runes := []rune(text)
	length := len(runes)
	if explicitLength && strings.TrimSpace(lengthText) != "" {
		length, err = strconv.Atoi(strings.TrimSpace(lengthText))
		if err != nil {
			return "", localize.New("Invalid @SUBSTR length")
		}
		if length < 0 {
			start = len(runes) - 1 - start
			length = -max(length, -len(runes))
		}
	}
	if start < 0 || start >= len(runes) {
		return "", nil
	}
	return string(runes[start : start+min(length, len(runes)-start)]), nil
}

func dosIndex(argument string) (string, error) {
	text, rest, comma := cutDOSFunctionArgument(argument)
	needle, ordinal, explicit := cutDOSFunctionArgument(rest)
	if !comma || needle == "" {
		return "", localize.New("Use @INDEX[text,needle[,occurrence]]")
	}
	occurrence := 1
	if explicit {
		var err error
		occurrence, err = dosFunctionIndex(ordinal)
		if err != nil {
			return "", localize.New("Invalid @INDEX occurrence")
		}
	}
	return strconv.Itoa(dosSubstringIndex(strings.ToUpper(text), strings.ToUpper(needle), occurrence)), nil
}

func dosSubstringIndex(text, needle string, occurrence int) int {
	if occurrence < 0 {
		for end := len(text); ; {
			at := strings.LastIndex(text[:end], needle)
			if at < 0 {
				return -1
			}
			if occurrence == -1 {
				return utf8.RuneCountInString(text[:at])
			}
			occurrence++
			// Exclude this start position and retain overlapping matches.
			end = at + len(needle) - 1
		}
	}

	matches := 0
	for start := 0; start < len(text); {
		at := strings.Index(text[start:], needle)
		if at < 0 {
			break
		}
		at += start
		matches++
		if matches == occurrence {
			return utf8.RuneCountInString(text[:at])
		}
		start = at + 1
	}
	if occurrence == 0 {
		return matches
	}
	return -1
}

func dosWord(argument string) (string, error) {
	ordinal, text, comma := cutDOSFunctionArgument(argument)
	ordinal = strings.TrimSpace(ordinal)
	separators := " \t,"
	if comma && strings.HasPrefix(ordinal, `"`) {
		separators = unquoteDOSValue(ordinal)
		ordinal, text, comma = cutDOSFunctionArgument(text)
		ordinal = strings.TrimSpace(ordinal)
	}
	if !comma {
		return "", localize.New("Use @WORD[[\"separators\",]index,text]")
	}
	index, err := dosFunctionIndex(ordinal)
	if err != nil {
		return "", localize.New("Invalid @WORD index")
	}
	words, err := splitDOSWords(text, func(r rune) bool { return strings.ContainsRune(separators, r) }, "\"`")
	if err != nil {
		return "", localize.Errorf("@WORD: %w", err)
	}
	if strings.HasPrefix(ordinal, "-") {
		if index <= -len(words) {
			return "", nil
		}
		index += len(words) - 1
	}
	if index < 0 || index >= len(words) {
		return "", nil
	}
	return stripDOSWordBackquotes(words[index]), nil
}

// Backquotes group literal text without becoming part of the selected word.
func stripDOSWordBackquotes(word string) string {
	var quote rune
	return strings.Map(func(r rune) rune {
		switch {
		case quote == r:
			quote = 0
		case quote == 0 && (r == '"' || r == '`'):
			quote = r
		default:
			return r
		}
		if r == '`' {
			return -1
		}
		return r
	}, word)
}

func dosFunctionIndex(text string) (int, error) {
	text = strings.TrimSpace(text)
	digits := strings.TrimLeft(text, "+-")
	if strings.HasPrefix(digits, "0x") || strings.HasPrefix(digits, "0X") {
		value, err := strconv.ParseInt(text, 0, strconv.IntSize)
		return int(value), err
	}
	return strconv.Atoi(text)
}
