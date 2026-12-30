package main

import (
	"errors"
	"io/fs"
	"strings"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
)

type cpmSubmission struct {
	dosLocation
	revision uint64
}

func (d *dosShell) cpmQueueLocation() (dosLocation, error) {
	drive, name, err := d.resolve("A:$$$.SUB")
	return dosLocation{drive, name}, err
}

// SUBMIT stores commands in reverse order. Consume one record per shell
// turn so the next command sees any drive or directory changes.
func (d *dosShell) runCPMSubmit() msx.TrapDisposition {
	queue := *d.submit
	d.submit = nil
	if d.Compatibility() == "CPM22" {
		current, err := d.cpmQueueLocation()
		if err != nil {
			return d.commandError(err)
		}
		// USER changes which queue the CCP can see. Leave the remaining
		// records in the original area and any unrelated queue untouched.
		if current != queue.dosLocation {
			return d.ResumeShell()
		}
	}
	return d.PollBreak(false, func(key byte) msx.TrapDisposition {
		cancel := key == 3 || d.commandStatus != 0 || d.Compatibility() != "CPM22"
		return awaitDOSFileIO(d, func() (string, error) {
			return d.popCPMCommand(queue, cancel)
		}, func(line string, err error) msx.TrapDisposition {
			if err != nil {
				return d.commandError(err)
			}
			if key == 3 {
				return d.consoleMessage("^C\r\n", d.ResumeShell)
			}
			if line == "" {
				return d.ResumeShell()
			}
			d.submit = &queue
			return d.echoBatchLine(line, func() msx.TrapDisposition {
				if strings.HasPrefix(strings.TrimSpace(line), ";") {
					return d.completeCommand(dosSuccess)
				}
				return d.execute(line)
			})
		})
	})
}

func (d *dosShell) popCPMCommand(queue cpmSubmission, cancel bool) (line string, err error) {
	if d.files.VolumeRevision(queue.drive) != queue.revision {
		return "", diskfs.ErrMediaChanged
	}
	file, err := d.files.Open(d.ctx, queue.drive, queue.name, diskfs.OpenOptions{Flags: diskfs.OpenRead | diskfs.OpenWrite})
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
	}()
	info, err := file.Stat(d.ctx)
	if err != nil {
		return "", err
	}
	remove := func() error {
		handle := file
		file = nil
		return d.files.RemoveRetained(d.ctx, queue.drive, queue.name, handle, &info)
	}
	if cancel || info.Size == 0 {
		return "", remove()
	}
	var record [128]byte
	if info.Size%128 != 0 {
		return "", diskfs.ErrCorrupt
	}
	offset := info.Size - 128
	if _, err := file.ReadAt(record[:], int64(offset)); err != nil {
		return "", err
	}
	length := int(record[0])
	if length == 0 || length > 126 || record[length+1] != 0 {
		return "", diskfs.ErrCorrupt
	}
	line, err = d.codec.DecodeBIOS(record[1 : length+1])
	if err != nil {
		return "", err
	}
	if offset == 0 {
		return line, remove()
	}
	return line, file.Truncate(d.ctx, offset)
}
