package main

import (
	"strings"

	msxtext "go.one-one.info/vsxnova/text"
)

// The batch cursor, label lookup and block indexes all use logical lines.
// Build them before any command expansion so skipped lines stay inert.
type dosBatchSource struct {
	lines      []string
	textBlocks map[int]*dosTextBlock
}

func decodeDOSBatchLines(data []byte, btm bool, codec *msxtext.Codec) (dosBatchSource, error) {
	batch := dosBatch{btm: btm}
	var source dosBatchSource
	for text := string(data); text != ""; {
		raw, rest := batch.readLogicalLine(text)
		text = rest
		if raw == "" {
			continue
		}
		line, err := codec.DecodeBIOS([]byte(raw))
		if err != nil {
			return dosBatchSource{}, err
		}
		header := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "@"))
		header = strings.TrimSpace(strings.TrimPrefix(header, "*"))
		if hasTextBlockWord(header, "TEXT") {
			var block *dosTextBlock
			block, text = readDOSBatchText(text)
			if source.textBlocks == nil {
				source.textBlocks = make(map[int]*dosTextBlock)
			}
			source.textBlocks[len(source.lines)] = block
		}
		source.lines = append(source.lines, line)
	}
	return source, nil
}

func (b *dosBatch) readLogicalLine(text string) (line, rest string) {
	line, rest = cutDOSBatchLine(text)
	part, continued := cutDOSContinuation(line)
	if !continued {
		return line, rest
	}
	name, _ := batchBlockCommand(line)
	if name == "REM" || b.labelLine(strings.TrimPrefix(strings.TrimSpace(line), "@")) {
		return strings.TrimSuffix(line, "\x18"), rest
	}

	var joined strings.Builder
	for continued {
		joined.WriteString(part)
		line, rest = cutDOSBatchLine(rest)
		part, continued = cutDOSContinuation(line)
	}
	joined.WriteString(line)
	return joined.String(), rest
}

// Keep empty physical lines until continuations have been resolved.
func cutDOSBatchLine(text string) (line, rest string) {
	end := strings.IndexAny(text, "\r\n")
	if end < 0 {
		return text, ""
	}
	rest = text[end+1:]
	if text[end] == '\r' {
		rest = strings.TrimPrefix(rest, "\n")
	}
	return text[:end], rest
}

func cutDOSContinuation(line string) (string, bool) {
	if prefix, ok := strings.CutSuffix(line, "%="); ok {
		return prefix, true
	}
	return strings.CutSuffix(line, "\x18") // 4DOS Ctrl+X escape
}
