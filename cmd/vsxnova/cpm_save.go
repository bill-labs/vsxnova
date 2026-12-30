package main

import (
	"strconv"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

func (d *dosShell) saveCPM(args []string) msx.TrapDisposition {
	if len(args) != 2 {
		return d.commandError(localize.New("Syntax error"))
	}
	pages, err := strconv.ParseUint(args[0], 10, 8)
	if err != nil {
		return d.commandError(localize.New("Syntax error"))
	}
	drive, name := int(d.DefaultDrive()), args[1]
	if len(name) >= 2 && name[1] == ':' {
		var ok bool
		drive, ok = vbdosDrive(strings.ToUpper(name[:2]))
		if !ok {
			return d.commandError(errDOSInvalidDrive)
		}
		name = name[2:]
	}
	return d.SaveCPM(drive, name, int(pages), func(err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		return d.completeDOSCommand(dosSuccess)
	})
}
