package main

import (
	"strings"
	"unicode"
	"unicode/utf8"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

type dosTextBlock struct {
	data []byte
	err  error
}

func hasTextBlockWord(line, word string) bool {
	if len(line) < len(word) || !strings.EqualFold(line[:len(word)], word) {
		return false
	}
	tail := line[len(word):]
	if tail == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(tail)
	return unicode.IsSpace(r) || strings.ContainsRune("<>|^", r) || strings.HasPrefix(tail, "&&")
}

// The body is already in the guest's encoding. Keep its bytes and use DOS
// line endings without passing any of its lines through the batch parser.
func readDOSBatchText(text string) (*dosTextBlock, string) {
	block := &dosTextBlock{}
	for text != "" {
		line, rest := cutDOSBatchLine(text)
		if closer := strings.TrimSpace(line); hasTextBlockWord(closer, "ENDTEXT") {
			if !strings.EqualFold(closer, "ENDTEXT") {
				block.err = localize.New("ENDTEXT takes no arguments")
			}
			return block, rest
		}
		block.data = append(block.data, line...)
		block.data = append(block.data, '\r', '\n')
		text = rest
	}
	block.err = localize.New("TEXT has no matching ENDTEXT")
	return block, ""
}

func (d *dosShell) executeBatchText(line string, block *dosTextBlock) msx.TrapDisposition {
	if !d.batch.branchActive() {
		return d.ResumeShell()
	}
	if block.err != nil {
		return d.commandError(block.err)
	}
	line, quiet := strings.CutPrefix(strings.TrimSpace(line), "@")
	line = strings.TrimSpace(line)
	steps, err := d.splitSequence(line)
	if err != nil {
		return d.commandError(err)
	}
	if len(steps) != 0 {
		return d.commandError(localize.New("TEXT requires its own batch line"))
	}
	if result, ok := d.runRawPipeline(line, quiet, block); ok {
		return result
	}
	return withDOSExpansion(d, dosExpansionUsesFiles(line), func(options dosExpandOptions) (string, error) {
		return options.part(line)
	}, func(line string, err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		run := func() msx.TrapDisposition { return d.dispatchBatchText(line, block) }
		if d.batch.echo && !quiet {
			return d.echoBatchLine(line, run)
		}
		return run()
	})
}

func (d *dosShell) dispatchBatchText(line string, block *dosTextBlock) msx.TrapDisposition {
	var streams vsx.DOSRedirection
	if d.DOS2() && strings.ContainsAny(line, "<>|") {
		mode, err := d.lookupVariable("REDIR")
		if err != nil {
			return d.commandError(err)
		}
		if !strings.EqualFold(mode, "OFF") {
			line, err = splitDOSRedirections(line, &streams, false)
			if err != nil {
				return d.commandError(err)
			}
			stages, err := splitDOSPipeline(line)
			if err != nil {
				return d.commandError(err)
			}
			if len(stages) != 0 {
				stages[0].text = block
				return d.startPipeline(stages, streams, d.commandAliases(), false)
			}
		}
	}
	return d.writeBatchText(line, streams, block)
}

func (d *dosShell) writeBatchText(line string, streams vsx.DOSRedirection, block *dosTextBlock) msx.TrapDisposition {
	name, tail := batchBlockCommand(line)
	if name != "TEXT" || tail != "" {
		return d.pipelineError(localize.New("TEXT takes only redirection or a pipe"))
	}
	return d.withCommandRedirection(streams, func() msx.TrapDisposition { return d.writeBatchTextChunk(block.data) })
}

func (d *dosShell) writeBatchTextChunk(data []byte) msx.TrapDisposition {
	if len(data) == 0 {
		return d.completeDOSCommand(dosSuccess)
	}
	return d.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return d.consoleMessage("^C\r\n", func() msx.TrapDisposition { return d.stopOutput(key) })
		}
		end := min(len(data), 1024)
		return d.writeOutput(data[:end], func() msx.TrapDisposition { return d.writeBatchTextChunk(data[end:]) })
	})
}
