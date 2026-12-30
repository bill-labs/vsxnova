package main

import (
	"errors"
	"io"
	"strconv"
	"strings"

	"go.one-one.info/emulation/diskfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
	"go.one-one.info/vsxnova/vsx/bload"
)

type binaryMode uint8

const (
	binaryRun binaryMode = iota
	binaryRAM
	binaryScreen
)

type binaryOptions struct {
	path    string
	mode    binaryMode
	offset  uint16
	screen  int // BASIC SCREEN number; -1 means current mode
	page    int // -1 means current active page (or 0 after --mode)
	palette bool
}

const binaryUsage = "BLOAD [--run|--load|--screen] [--offset N] [--mode 0..8 --page N --palette] PATH"

func parseBinaryOptions(args []string) (binaryOptions, error) {
	opts := binaryOptions{screen: -1, page: -1}
	seen := make(map[string]bool)
	flags, selectedMode := true, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if flags && arg == "--" {
			flags = false
			continue
		}
		if !flags || !strings.HasPrefix(arg, "--") {
			if opts.path != "" || arg == "" {
				return opts, localize.Errorf("%s", binaryUsage)
			}
			opts.path = arg
			continue
		}
		if seen[arg] {
			return opts, localize.Errorf("duplicate option %s", arg)
		}
		seen[arg] = true
		switch arg {
		case "--run", "--load", "--screen":
			if selectedMode {
				return opts, localize.Errorf("choose one of --run, --load or --screen")
			}
			selectedMode = true
			opts.mode = map[string]binaryMode{"--run": binaryRun, "--load": binaryRAM, "--screen": binaryScreen}[arg]
		case "--offset", "--mode", "--page":
			i++
			if i == len(args) {
				return opts, localize.Errorf("%s requires a number", arg)
			}
			value := args[i]
			base := 10
			if strings.HasPrefix(strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(value, "-"), "+")), "0x") {
				base = 0
			}
			n, err := strconv.ParseInt(value, base, 32)
			if err != nil {
				return opts, localize.Errorf("invalid number for %s: %s", arg, value)
			}
			switch arg {
			case "--offset":
				if n < -32768 || n > 65535 {
					return opts, localize.Errorf("offset must be between -32768 and 65535")
				}
				opts.offset = uint16(n)
			case "--mode":
				if n < 0 || n > 8 {
					return opts, localize.Errorf("screen mode must be between 0 and 8")
				}
				opts.screen = int(n)
			case "--page":
				if n < 0 || n > 3 {
					return opts, localize.Errorf("screen page must be between 0 and 3")
				}
				opts.page = int(n)
			}
		case "--palette":
			opts.palette = true
		default:
			return opts, localize.Errorf("unknown option %s", arg)
		}
	}
	if opts.path == "" {
		return opts, localize.Errorf("%s", binaryUsage)
	}
	if opts.mode != binaryScreen && (opts.screen >= 0 || opts.page >= 0 || opts.palette) {
		return opts, localize.Errorf("--mode, --page and --palette require --screen")
	}
	return opts, nil
}

func (d *dosShell) binaryLoad(args []string) msx.TrapDisposition {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		return d.commandResult(d.text(binaryHelp)+"\r\n", dosSuccess)
	}
	finish := func(err error) msx.TrapDisposition {
		if err != nil {
			return d.commandError(localize.Errorf("BLOAD: %w", err))
		}
		return d.completeCommand(dosSuccess)
	}
	options, err := parseBinaryOptions(args)
	if err != nil {
		return finish(err)
	}
	drive, name, err := d.resolve(options.path)
	if err != nil {
		return finish(err)
	}
	var image bload.Image
	var openErr, readErr error
	return d.AwaitHostIO(func() {
		var file diskfs.Handle
		file, openErr = d.files.Open(d.ctx, drive, name, diskfs.OpenOptions{Flags: diskfs.OpenRead})
		if openErr != nil {
			return
		}
		const maxImageSize = 7 + 1<<16
		image, readErr = bload.Read(d.ctx, io.NewSectionReader(file, 0, maxImageSize))
		readErr = errors.Join(readErr, file.Close())
	}, func() msx.TrapDisposition {
		if openErr != nil {
			return d.commandError(openErr)
		}
		if readErr != nil {
			return finish(readErr)
		}
		return d.loadBinaryImage(options, dosLocation{drive, name}, image, finish)
	})
}

func (d *dosShell) loadBinaryImage(options binaryOptions, file dosLocation, image bload.Image, finish func(error) msx.TrapDisposition) msx.TrapDisposition {
	image = image.Relocated(options.offset)
	if options.mode == binaryScreen {
		return d.ViewBinary(image, options.screen, options.page, options.palette, finish)
	}
	return d.LoadBinary(file.String(), image, options.mode == binaryRun, func(result vsx.ProgramExit, err error) msx.TrapDisposition {
		if err != nil {
			return finish(err)
		}
		if options.mode != binaryRun {
			return d.completeCommand(result.Status)
		}
		return d.completeProgram(result)
	})
}

const binaryHelp = binaryUsage + "\r\n" +
	"Run from the header entry by default.\r\n" +
	"--load loads into RAM without running.\r\n" +
	"--screen loads into VRAM. Esc returns.\r\n" +
	"--offset adds a decimal or 0x offset.\r\n" +
	"--mode selects the screen mode.\r\n" +
	"--page selects the VRAM page.\r\n" +
	"--palette loads the image palette."
