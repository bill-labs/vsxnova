package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const commandHistoryLimit = 1000

// The JSONL format, leading-space exclusion, and consecutive deduplication
// follow Fosh. VSXNova keeps a separate store for each of its command prompts.
type commandHistory struct {
	path    string
	entries []string
}

func openCommandHistory(name string) *commandHistory {
	dir, err := os.UserConfigDir()
	if err != nil {
		return &commandHistory{}
	}
	return loadCommandHistory(filepath.Join(dir, "vsxnova", name+"-history.jsonl"))
}

func loadCommandHistory(path string) *commandHistory {
	history := &commandHistory{path: path}
	file, err := os.Open(path)
	if err != nil {
		return history
	}
	defer file.Close()

	reader := bufio.NewReader(file)
	for {
		data, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			for err == bufio.ErrBufferFull {
				_, err = reader.ReadSlice('\n')
			}
		} else {
			var entry string
			if json.Unmarshal(data, &entry) == nil {
				history.remember(entry)
			}
		}
		if err != nil {
			return history
		}
	}
}

func (h *commandHistory) remember(entry string) bool {
	if strings.TrimSpace(entry) == "" || strings.HasPrefix(entry, " ") ||
		strings.IndexFunc(entry, unicode.IsControl) >= 0 {
		return false
	}
	if n := len(h.entries); n > 0 && h.entries[n-1] == entry {
		return false
	}
	if len(h.entries) == commandHistoryLimit {
		h.entries = h.entries[1:]
	}
	h.entries = append(h.entries, entry)
	return true
}

func (h *commandHistory) add(entry string) {
	if !h.remember(entry) || h.path == "" {
		return
	}
	if err := h.append(entry); err != nil {
		fmt.Fprintf(os.Stderr, "vsxnova: command history: %v\n", err)
		h.path = ""
	}
}

func (h *commandHistory) append(entry string) error {
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	// A separator before the new entry also terminates a previous partial write.
	record := make([]byte, 0, len(line)+2)
	record = append(record, '\n')
	record = append(record, line...)
	record = append(record, '\n')
	file, err := os.OpenFile(h.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := file.Write(record)
	if err == nil && n != len(record) {
		err = io.ErrShortWrite
	}
	return errors.Join(err, file.Close())
}
