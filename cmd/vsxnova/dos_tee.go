package main

import (
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

func (d *dosShell) teeCommand(args []string) msx.TrapDisposition {
	paths, flags, err := dosFileOptions(args, "A")
	if err != nil {
		return d.pipelineError(err)
	}
	if len(paths) == 0 {
		return d.pipelineError(localize.New("Use TEE [/A] file [file ...]"))
	}
	console := false
	files := paths[:0]
	for _, path := range paths {
		if device, _ := dos2.DeviceName(path); device == dos2.Console {
			if console {
				return d.pipelineError(localize.Errorf("%s: repeated output file", path))
			}
			console = true
		} else {
			files = append(files, path)
		}
	}
	return d.OpenCommandOutputs(files, flags["A"], func(write func([]byte) error, restore vsx.DOSRestore, err error) msx.TrapDisposition {
		if err != nil {
			return d.pipelineError(err)
		}
		d.commandRedirect = append(dosRestorations{restore}, d.commandRedirect...)
		return d.teeStream(write, console)
	})
}

func (d *dosShell) teeStream(write func([]byte) error, console bool) msx.TrapDisposition {
	const blockSize = 4096
	return d.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return d.stopOutput(key)
		}
		return d.ReadRedirectedInput(blockSize, false, func(data []byte, redirected bool, err error) msx.TrapDisposition {
			if err != nil {
				return d.pipelineError(err)
			}
			if !redirected {
				return d.teeKeyboard(write, console)
			}
			if len(data) == 0 {
				return d.completeCommand(dosSuccess)
			}
			return d.teeWrite(data, write, console, func() msx.TrapDisposition { return d.teeStream(write, console) })
		})
	})
}

func (d *dosShell) teeKeyboard(write func([]byte) error, console bool) msx.TrapDisposition {
	return d.ReadKey(func(key byte) msx.TrapDisposition {
		switch key {
		case 3, 0x1b:
			return d.stopOutput(key)
		case 0x1a:
			return d.completeCommand(dosSuccess)
		}
		data := []byte{key}
		if key == '\r' {
			data = []byte("\r\n")
		}
		return d.teeWrite(data, write, console, func() msx.TrapDisposition { return d.teeKeyboard(write, console) })
	})
}

func (d *dosShell) teeWrite(data []byte, write func([]byte) error, console bool, next func() msx.TrapDisposition) msx.TrapDisposition {
	var err error
	return d.AwaitHostIO(func() { err = write(data) }, func() msx.TrapDisposition {
		if err != nil {
			return d.pipelineError(err)
		}
		if console {
			return d.Output(data, func() msx.TrapDisposition { return d.writeOutput(data, next) })
		}
		return d.writeOutput(data, next)
	})
}
