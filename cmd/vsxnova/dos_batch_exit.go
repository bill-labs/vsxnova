package main

import (
	"strconv"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

func (d *dosShell) exitBatch(name string, args []string) msx.TrapDisposition {
	if name == "END" && len(args) != 0 {
		return d.commandError(localize.New("Syntax error"))
	}
	if len(args) > 1 {
		return d.commandError(localize.Errorf("Use %s [status]", name))
	}
	var status byte
	if len(args) == 1 {
		digits, base := args[0], 10
		if len(digits) >= 2 && strings.EqualFold(digits[:2], "0x") {
			digits, base = digits[2:], 16
		}
		value, err := strconv.ParseUint(digits, base, 8)
		if err != nil {
			return d.commandError(localize.Errorf("%s status must be 0 through 255", name))
		}
		status = byte(value)
	}

	return d.finishCommandBatches(name == "CANCEL", func(err error) msx.TrapDisposition {
		if err != nil {
			return d.reportCommandError(err, false)
		}
		if len(args) == 1 {
			// A batch-provided status can use any byte, including DOS error codes.
			d.programStatus, d.internalStatus = status, status
			d.errorLevel, d.commandStatus = status, status
		} else if name != "END" {
			d.internalStatus = dosSuccess
		}
		return d.ResumeShell()
	})
}
