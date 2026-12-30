package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
)

type dosTransferItem struct {
	sources []dosLocation
	target  dosLocation
}

const dosCopyBufferSize = dosfs.CopyBlockSize

type dosTransfer struct {
	shell             *dosShell
	items             []dosTransferItem
	directories       []dosLocation
	preserveTime      bool
	overwrite         byte
	move, yes, verify bool
	ascii, binary     bool
	concat            *dosConcat
	skipped           bool
	active            dosTransferItem
	previous          *diskfs.Info
	sourceInfo        diskfs.Info
	completed         int
	job               *dosfs.CopyJob
	stream            *dosDeviceCopy
	media             map[int]uint64
	ranges            dosFileRanges
	sourceIndex       int
}

// An unquoted plus joins source files. SELECT and ordinary COPY keep their
// existing behavior of copying individual files into a directory.
func (d *dosShell) copyFiles(view dosFileView, args []string, tail string) msx.TrapDisposition {
	parts := splitDOSFileSpecs(tail)
	if slices.ContainsFunc(args, func(arg string) bool { return strings.EqualFold(arg, "/S") }) {
		if len(parts) != 1 {
			return d.commandError(localize.New("COPY /S does not concatenate files"))
		}
		return d.copyTree(view, args, false)
	}
	if len(parts) == 1 {
		return d.transferFiles(view, args, false)
	}
	view, inBatch := view.snapshotDirectories(), d.batch != nil
	return d.planFileTransfer(func() (*dosTransfer, error) {
		return d.planJoinedCopy(view, parts, inBatch)
	})
}

func (d *dosShell) planJoinedCopy(view dosFileView, parts []string, inBatch bool) (*dosTransfer, error) {
	var sources []dosLocation
	var yes, ascii, binary, verify bool
	var target string
	for i, part := range parts {
		words, _, err := splitDOSCommand(part)
		if err != nil {
			return nil, err
		}
		words, flags, err := dosFileOptions(words, "YABV")
		if err != nil {
			return nil, err
		}
		if len(words) == 2 && i == len(parts)-1 {
			target, words = words[1], words[:1]
		}
		if len(words) != 1 {
			return nil, localize.New("Specify one source on each side of + and an optional destination file")
		}
		verify = verify || flags["V"]
		yes, ascii, binary = yes || flags["Y"], ascii || flags["A"], binary || flags["B"]
		matches, err := view.copySources(words, false)
		if err != nil {
			return nil, err
		}
		for _, source := range matches {
			sources = append(sources, source.location)
		}
	}
	if ascii && binary {
		return nil, localize.New("Specify either /A or /B")
	}
	dest := sources[0]
	if target != "" {
		if strings.ContainsAny(target, "*?") || strings.HasSuffix(target, "\\") || strings.HasSuffix(target, "/") {
			return nil, localize.New("Specify a destination filename")
		}
		var err error
		dest, err = view.copyDestination(target)
		if err != nil {
			return nil, err
		}
	} else if dest.device() != 0 {
		return nil, localize.New("Specify a destination filename")
	}
	return &dosTransfer{
		shell: d, items: []dosTransferItem{{sources, dest}},
		yes: yes || inBatch, ascii: !binary, binary: binary, verify: verify, ranges: view.ranges,
	}, nil
}

func (d *dosShell) transferFiles(view dosFileView, args []string, move bool) msx.TrapDisposition {
	options := "YABV"
	if move {
		options = "YV"
	}
	words, flags, err := dosFileOptions(args, options)
	if err != nil {
		return d.commandError(err)
	}
	if flags["A"] && flags["B"] {
		return d.commandError(localize.New("Specify either /A or /B"))
	}
	if len(words) == 0 || move && len(words) < 2 {
		if move {
			return d.commandError(errors.New(dosFileHelp["MOVE"]))
		}
		return d.commandError(localize.New("Specify a source file or pattern"))
	}
	target := ""
	if len(words) > 1 {
		words, target = words[:len(words)-1], words[len(words)-1]
	}
	view, yes := view.snapshotDirectories(), flags["Y"] || d.batch != nil
	return d.planFileTransfer(func() (*dosTransfer, error) {
		job, err := d.planTransferFiles(view, words, target, move, yes)
		if err == nil {
			job.verify = flags["V"]
			job.ascii, job.binary = flags["A"], flags["B"]
		}
		return job, err
	})
}

func (d *dosShell) planFileTransfer(plan func() (*dosTransfer, error)) msx.TrapDisposition {
	var job *dosTransfer
	var err error
	return d.AwaitHostIO(func() {
		job, err = plan()
	}, func() msx.TrapDisposition {
		if err != nil {
			return d.commandError(err)
		}
		d.transfer = job
		return job.next()
	})
}

func (d *dosShell) planTransferFiles(view dosFileView, words []string, target string, move, yes bool) (*dosTransfer, error) {
	if move && (isDOSDevice(target) || slices.ContainsFunc(words, isDOSDevice)) {
		return nil, dos2.InvalidDevice
	}
	sources, err := view.copySources(words, !move)
	if err != nil {
		return nil, err
	}
	dest, err := view.copyDestination(target)
	if err != nil {
		return nil, err
	}
	job := &dosTransfer{shell: d, move: move, yes: yes, ranges: view.ranges}
	if dest.device() != 0 {
		for _, source := range sources {
			job.items = append(job.items, dosTransferItem{[]dosLocation{source.location}, dest})
		}
		return job, nil
	}
	info, exists, err := d.fileInfo(dest)
	if err != nil {
		return nil, localize.Errorf("%s: %w", dest, err)
	}
	toDirectory := exists && info.IsDir()
	if (len(sources) > 1 || strings.HasSuffix(target, "\\") || strings.HasSuffix(target, "/")) && !toDirectory {
		return nil, localize.Errorf("%s: destination must be an existing directory", dest)
	}
	used := map[dosLocation]bool{}
	sourceNames := map[dosLocation]bool{}
	for _, source := range sources {
		sourceNames[source.location.folded()] = true
	}
	for _, source := range sources {
		item := dosTransferItem{[]dosLocation{source.location}, dest}
		if toDirectory {
			if source.location.device() != 0 {
				return nil, localize.New("Specify a destination filename")
			}
			item.target.name = path.Join(dest.name, path.Base(source.location.name))
		}
		key := item.target.folded()
		if used[key] {
			return nil, localize.Errorf("%s: several sources have the same destination", item.target)
		}
		if sourceNames[key] && source.location.folded() != key {
			return nil, localize.Errorf("%s is also a source", item.target)
		}
		used[key] = true
		job.items = append(job.items, item)
	}
	return job, nil
}

func (j *dosTransfer) next() msx.TrapDisposition {
	d := j.shell
	if len(j.items) == 0 && len(j.directories) == 0 {
		return j.finish(nil)
	}
	if j.media == nil {
		j.rememberMedia(j.directories...)
		for _, item := range j.items {
			j.rememberMedia(item.target)
			j.rememberMedia(item.sources...)
		}
	}
	return d.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return j.cancel(key)
		}
		if len(j.directories) != 0 {
			folder := j.directories[0]
			j.directories = j.directories[1:]
			return j.awaitTransferIO(func() error {
				if err := d.files.Mkdir(d.ctx, folder.drive, folder.name, 0o777); err != nil {
					return localize.Errorf("%s: %w", folder, err)
				}
				return nil
			}, j.next)
		}
		return j.prepareItem()
	})
}

func (j *dosTransfer) prepareItem() msx.TrapDisposition {
	d := j.shell
	j.active, j.items = j.items[0], j.items[1:]
	var skip bool
	return j.awaitTransferIO(func() error {
		var err error
		skip, err = j.inspectTarget()
		return err
	}, func() msx.TrapDisposition {
		item := j.active
		if skip {
			return d.message(d.format("%s => %s - Skipped\r\n", item.sources[0], item.target), j.next)
		}
		if j.previous != nil {
			if j.overwrite == 'P' {
				return j.confirmTreeOverwrite(*j.previous)
			}
			if !j.yes {
				return d.confirm(d.format("Overwrite %s?", item.target), func(answer byte) msx.TrapDisposition {
					switch answer {
					case 'Y':
						return j.start()
					case 'N':
						j.skipped = true
						return j.next()
					default:
						return j.cancel(answer)
					}
				})
			}
		}
		return j.start()
	})
}

func (j *dosTransfer) inspectTarget() (skip bool, err error) {
	d := j.shell
	item := j.active
	j.previous = nil
	if item.target.device() != 0 {
		return false, nil
	}
	info, exists, err := d.fileInfo(item.target)
	if err != nil {
		return false, err
	}
	if j.move {
		source := item.sources[0]
		if d.storage != nil {
			image := d.storage.opts.vsxImages[source.drive]
			if image.path != "" && !image.writable {
				return false, localize.Errorf("%s: %w", source, diskfs.ErrReadOnly)
			}
		}
		if err := d.files.CheckPathOpen(d.ctx, source.drive, source.name); err != nil {
			return false, err
		}
		j.sourceInfo, err = d.files.Stat(d.ctx, source.drive, source.name)
		if err != nil {
			return false, err
		}
	}
	if !exists {
		return false, nil
	}
	j.previous = &info
	if j.concat != nil && info.Type&diskfs.TypeRegular != 0 {
		if err := j.excludeConcatDestination(); err != nil {
			return false, err
		}
		item = j.active
	}
	switch j.overwrite {
	case 'P':
		return false, nil
	case 0, 'W':
	default:
		source := item.sources[0]
		sourceInfo, err := d.files.Stat(d.ctx, source.drive, source.name)
		if err != nil {
			return false, err
		}
		if !replaceDOSCopyTarget(j.overwrite, sourceInfo, info) {
			return true, nil
		}
	}
	return false, d.checkTransferTarget(item, info)
}

func (j *dosTransfer) confirmTreeOverwrite(target diskfs.Info) msx.TrapDisposition {
	d, item := j.shell, j.active
	source := item.sources[0]
	var info diskfs.Info
	return j.awaitTransferIO(func() error {
		var err error
		info, err = d.files.Stat(d.ctx, source.drive, source.name)
		return err
	}, func() msx.TrapDisposition { return j.promptTreeOverwrite(info, target) })
}

func (j *dosTransfer) promptTreeOverwrite(info, target diskfs.Info) msx.TrapDisposition {
	d, item := j.shell, j.active
	source := item.sources[0]
	prompt := d.format("%s  %d  %s\r\n%s  %d  %s\r\nOverwrite, Skip, Cancel, Write all, Keep all [O/S/C/W/K] ",
		source, info.Size, info.ModTime.Format("2006-01-02 15:04"),
		item.target, target.Size, target.ModTime.Format("2006-01-02 15:04"))
	var read func() msx.TrapDisposition
	read = func() msx.TrapDisposition {
		return d.ReadKey(func(key byte) msx.TrapDisposition {
			switch key {
			case 'W', 'w', 'O', 'o', 'Y', 'y':
				if key == 'W' || key == 'w' {
					j.overwrite, j.yes = 'W', true
				}
				return d.consoleMessage(d.text("Overwrite\r\n"), func() msx.TrapDisposition {
					return j.awaitTransferIO(func() error { return d.checkTransferTarget(item, target) }, j.start)
				})
			case 'K', 'k', 'S', 's', 'N', 'n', 13:
				if key == 'K' || key == 'k' {
					j.overwrite = 'K'
				}
				return d.consoleMessage(d.text("Skip\r\n"), func() msx.TrapDisposition {
					return d.message(d.format("%s => %s - Skipped\r\n", source, item.target), j.next)
				})
			case 'C', 'c', 3, 0x1b:
				return d.consoleMessage(d.text("Cancel\r\n"), func() msx.TrapDisposition {
					return j.cancel(key)
				})
			default:
				return read()
			}
		})
	}
	return d.consoleMessage(prompt, read)
}

func replaceDOSCopyTarget(rule byte, source, target diskfs.Info) bool {
	switch rule {
	case 'K':
		return false
	case 'N':
		return source.ModTime.Truncate(2 * time.Second).After(target.ModTime.Truncate(2 * time.Second))
	case 'O':
		return source.ModTime.Truncate(2 * time.Second).Before(target.ModTime.Truncate(2 * time.Second))
	case 'S':
		return source.Size < target.Size
	case 'B':
		return source.Size > target.Size
	case 'D':
		return source.Size != target.Size
	default:
		return true
	}
}

func (d *dosShell) checkTransferTarget(item dosTransferItem, info diskfs.Info) error {
	var src *dosfs.CopySource
	if len(item.sources) == 1 {
		p := item.sources[0]
		if p.device() == 0 {
			src = &dosfs.CopySource{Drive: p.drive, Name: p.name}
		}
	}
	return d.files.CheckCopyTarget(d.ctx, src, item.target.drive, item.target.name, info)
}

func (j *dosTransfer) start() msx.TrapDisposition {
	j.verify = j.verify || j.shell.DiskVerify()
	if j.active.usesDevice() {
		return j.startDeviceCopy()
	}
	if j.move && j.active.sources[0].drive == j.active.target.drive {
		return j.awaitTransferIO(j.renameInPlace, j.doneItem)
	}
	return j.awaitTransferIO(j.openCopy, j.copyChunk)
}

func (j *dosTransfer) awaitTransferIO(work func() error, next func() msx.TrapDisposition) msx.TrapDisposition {
	return j.runTransferIO(work, func(err error) msx.TrapDisposition {
		if err != nil {
			return j.finish(err)
		}
		return next()
	})
}

func (j *dosTransfer) runTransferIO(work func() error, complete func(error) msx.TrapDisposition) msx.TrapDisposition {
	var err error
	return j.shell.AwaitHostIO(func() {
		for drive := range j.media {
			if !j.sameMedium(drive) {
				err = diskfs.ErrMediaChanged
				return
			}
		}
		err = work()
	}, func() msx.TrapDisposition { return complete(err) })
}

func (j *dosTransfer) rememberMedia(locations ...dosLocation) {
	if j.media == nil {
		j.media = make(map[int]uint64)
	}
	for _, location := range locations {
		if location.device() == 0 {
			if mount := j.shell.shellMount(location.drive); mount != nil {
				j.media[location.drive] = mount.medium
			}
		}
	}
}

func (j *dosTransfer) sameMedium(drive int) bool {
	medium, tracked := j.media[drive]
	if !tracked {
		return true
	}
	mount := j.shell.shellMount(drive)
	return mount != nil && mount.medium == medium
}

func (j *dosTransfer) renameInPlace() error {
	d, item := j.shell, j.active
	source := item.sources[0]
	if err := j.checkSourceRange(j.sourceInfo); err != nil {
		return err
	}
	return d.files.Publish(d.ctx, item.target.drive, source.name, item.target.name, j.sourceInfo, j.previous)
}

func (j *dosTransfer) openCopy() error {
	j.sourceIndex = 0
	opts := dosfs.CopyOptions{
		Previous: j.previous, PreserveTime: j.preserveTime, Move: j.move,
		TextEOF: j.ascii, Verify: j.verify,
	}
	if j.move || j.ranges.active() {
		opts.CheckSource = j.checkSourceRange
	}
	sources := make([]dosfs.CopySource, len(j.active.sources))
	for i, src := range j.active.sources {
		text := j.ascii
		if j.concat != nil {
			text = j.concat.asciiSources[i]
		}
		sources[i] = dosfs.CopySource{Drive: src.drive, Name: src.name, Text: text}
	}
	d, target := j.shell, j.active.target
	var err error
	j.job, err = d.files.BeginCopy(d.ctx, sources, target.drive, target.name, opts)
	return err
}

func (j *dosTransfer) checkSourceRange(info diskfs.Info) error {
	if j.move && !dosfs.SameFileVersion(j.sourceInfo, info) {
		return dosfs.ErrSourceChanged
	}
	if j.ranges.active() && (info.Type&diskfs.TypeRegular == 0 || !j.ranges.matches(info)) {
		return localize.New("source no longer matches the file range")
	}
	return nil
}

// Like the file panel, transfer one bounded block per step. Publish a closed,
// flushed file after the last block.
func (j *dosTransfer) copyChunk() msx.TrapDisposition {
	return j.shell.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return j.cancel(key)
		}
		var done bool
		return j.awaitTransferIO(func() error {
			var err error
			done, err = j.copyFileChunk()
			return err
		}, func() msx.TrapDisposition {
			if done {
				return j.doneItem()
			}
			return j.copyChunk()
		})
	})
}

func (j *dosTransfer) copyFileChunk() (bool, error) {
	done, err := j.job.Step(j.shell.ctx)
	j.sourceIndex = j.job.SourceIndex()
	if err != nil || !done {
		return false, err
	}
	j.job = nil
	return true, nil
}

func sameFileVersion(a, b diskfs.Info) bool { return dosfs.SameFileVersion(a, b) }

func (j *dosTransfer) doneItem() msx.TrapDisposition {
	j.completed++
	if j.active.usesDevice() {
		return j.next()
	}
	if j.concat != nil {
		return j.reportConcat()
	}
	if len(j.active.sources) > 1 {
		return j.shell.message(j.shell.format("Combined files into %s\r\n", j.active.target), j.next)
	}
	view := j.shell.fileView()
	return j.runTransferIO(func() error {
		return view.transferDescription(j.active.sources[0], j.active.target, j.move)
	}, func(err error) msx.TrapDisposition {
		if err != nil {
			return j.finish(localize.Errorf("description: %w", err))
		}
		note := ""
		if j.overwrite != 0 && j.previous != nil {
			note = " - Overwritten"
		}
		return j.shell.message(fmt.Sprintf("%s => %s%s\r\n", j.active.sources[0], j.active.target, note), j.next)
	})
}

func (j *dosTransfer) cleanup() error {
	if j.stream != nil {
		stream := j.stream
		j.stream = nil
		return stream.close(j.shell.ctx)
	}
	if j.job == nil {
		return nil
	}
	err := j.job.Abort(j.shell.ctx)
	j.job = nil
	return err
}

func (j *dosTransfer) finish(err error) msx.TrapDisposition {
	return j.finishTransfer(err, 0)
}

func (j *dosTransfer) cancel(key byte) msx.TrapDisposition {
	return j.finishTransfer(context.Canceled, key)
}

func (j *dosTransfer) finishTransfer(err error, key byte) msx.TrapDisposition {
	if j.job == nil && j.stream == nil {
		return j.reportTransfer(err, key, nil)
	}
	var cleanupErr error
	return j.shell.AwaitHostIO(func() { cleanupErr = j.cleanup() }, func() msx.TrapDisposition {
		return j.reportTransfer(err, key, cleanupErr)
	})
}

func (j *dosTransfer) reportTransfer(err error, key byte, cleanupErr error) msx.TrapDisposition {
	d := j.shell
	d.transfer = nil
	language := string(d.codec.Locale())
	summary := dosFileCount(language, j.completed, "%d file copied\r\n", "%d files copied\r\n")
	if j.move {
		summary = dosFileCount(language, j.completed, "%d file moved\r\n", "%d files moved\r\n")
	}
	cancelled := errors.Is(err, context.Canceled)
	if err != nil {
		if cancelled {
			d.stopCommandSequence()
			summary = d.text("Transfer cancelled\r\n") + summary
		} else if len(j.active.sources) != 0 {
			source := j.active.sources[min(j.sourceIndex, len(j.active.sources)-1)]
			summary = fmt.Sprintf("%s => %s: %s\r\n", source, j.active.target, d.errorText(err)) + summary
		} else {
			summary = d.errorText(err) + "\r\n" + summary
		}
	}
	if cleanupErr != nil {
		summary += d.format("Temporary file cleanup: %s\r\n", d.errorText(cleanupErr))
	}
	if cleanupErr != nil || err != nil && !cancelled {
		return d.commandFailure(summary)
	}
	if cancelled || j.skipped {
		return d.builtinOutput(summary, false, func() msx.TrapDisposition {
			return d.handleKeyboardBreak(key, nil, func() msx.TrapDisposition { return d.completeCommand(dosFailure) })
		})
	}
	return d.commandResult(summary, dosSuccess)
}
