package main

import (
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

const directoryStackVariable = "PUSHD"

func (d *dosShell) directoryStackCommand(name string, args []string) msx.TrapDisposition {
	switch name {
	case "CDD":
		return d.changeDriveDirectory(args, d.directoryResult)
	case "PUSHD":
		return d.pushDirectory(args)
	default: // POPD
		return d.popDirectory(args)
	}
}

func (d *dosShell) changeDriveDirectory(args []string, done func(string, error) msx.TrapDisposition) msx.TrapDisposition {
	if len(args) > 0 && len(args[0]) >= 2 && args[0][1] == ':' {
		if _, ok := vbdosDrive(strings.ToUpper(args[0][:2])); !ok {
			return done("", localize.New("Invalid drive"))
		}
		if len(args) == 2 && len(args[0]) == 2 {
			args = []string{args[0] + args[1]}
		}
	}
	if len(args) > 1 || (len(args) == 1 && (strings.EqualFold(args[0], "-R") || strings.HasSuffix(args[0], ":-"))) {
		return done("", localize.New("Specify a drive and directory"))
	}
	if len(args) == 1 && args[0] == "-" {
		if d.previousDOSLocation == "" {
			return done("", nil)
		}
		args = []string{d.previousDOSLocation}
	}
	return d.navigateDirectory(args, true, done)
}

func (d *dosShell) pushDirectory(args []string) msx.TrapDisposition {
	stack, err := d.lookupVariable(directoryStackVariable)
	if err != nil {
		return d.commandError(err)
	}
	current := d.dosDriveView(int(d.DefaultDrive()))
	return d.updateDirectoryStack(current+";"+stack, args)
}

func (d *dosShell) popDirectory(args []string) msx.TrapDisposition {
	discard := len(args) == 1 && strings.EqualFold(args[0], "/N")
	if len(args) != 0 && !discard {
		return d.commandError(localize.New("Use POPD [/N]"))
	}
	stack, err := d.lookupVariable(directoryStackVariable)
	if err != nil || stack == "" {
		return d.directoryResult("", err)
	}
	target, remaining, _ := strings.Cut(stack, ";")
	if discard {
		return d.updateDirectoryStack(remaining, nil)
	}
	// A saved directory always names a drive and an absolute DOS path.
	if len(target) < 3 || target[1] != ':' || target[2] != '\\' {
		return d.commandError(localize.New("Invalid saved directory"))
	}
	return d.updateDirectoryStack(remaining, []string{target})
}

func (d *dosShell) updateDirectoryStack(value string, target []string) msx.TrapDisposition {
	env, err := d.Environment()
	if err != nil {
		return d.commandError(err)
	}
	apply, err := env.PrepareSet(directoryStackVariable, value)
	if err != nil {
		return d.commandError(err)
	}
	finish := func(output string, err error) msx.TrapDisposition {
		if err == nil {
			apply()
		}
		return d.directoryResult(output, err)
	}
	if len(target) == 0 {
		return finish("", nil)
	}
	return d.changeDriveDirectory(target, finish)
}
