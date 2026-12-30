package main

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/localize"
)

type dosTreeCopyOptions struct {
	recursive, empty, hidden, archive, preserveTime, verify bool
	overwrite                                               byte
}

func parseDOSTreeCopy(args []string, xcopy, inBatch bool) ([]string, dosTreeCopyOptions, error) {
	options := dosTreeCopyOptions{
		recursive: !xcopy, empty: !xcopy, preserveTime: xcopy, overwrite: 'P',
	}
	if xcopy || inBatch {
		options.overwrite = 'W'
	}
	var words []string
	var policy byte
	if xcopy {
		args = splitXCOPYSwitches(args)
	}
	for _, arg := range args {
		if arg == "" {
			return nil, options, localize.New("Empty path")
		}
		option := strings.ToUpper(arg)
		switch option {
		case "/S":
			options.recursive = true
		case "/E":
			options.recursive, options.empty = true, true
		case "/H":
			options.hidden = true
		case "/V":
			options.verify = true
		case "/Y":
			policy = 'W'
		case "/A":
			if !xcopy {
				return nil, options, localize.Errorf("Unknown option %s", arg)
			}
			options.archive = true
		case "/T":
			if !xcopy {
				return nil, options, localize.Errorf("Unknown option %s", arg)
			}
			options.preserveTime = false
		default:
			switch {
			case xcopy && len(option) == 3 && strings.HasPrefix(option, "/D") &&
				strings.ContainsRune("WKNOSBDP", rune(option[2])):
				policy = option[2]
			case len(option) == 2 && strings.HasPrefix(option, "/"), len(option) == 3 && strings.HasPrefix(option, "/D"):
				return nil, options, localize.Errorf("Unknown option %s", arg)
			default:
				words = append(words, arg)
			}
		}
	}
	if policy != 0 {
		options.overwrite = policy
	}
	return words, options, nil
}

// Nextor accepts a run of slash switches as one word, such as /H/S/DN.
// Leave pathname words together.
func splitXCOPYSwitches(args []string) []string {
	var words []string
	for _, arg := range args {
		if rest, slash := strings.CutPrefix(arg, "/"); slash && strings.ContainsRune(rest, '/') {
			options := strings.Split(rest, "/")
			if !slices.ContainsFunc(options, func(option string) bool {
				switch option = strings.ToUpper(option); {
				case len(option) == 1 && strings.ContainsRune("SEHAYTV", rune(option[0])):
					return false
				case len(option) == 2 && option[0] == 'D' && strings.ContainsRune("WKNOSBDP", rune(option[1])):
					return false
				default:
					return true
				}
			}) {
				for _, option := range options {
					words = append(words, "/"+option)
				}
				continue
			}
		}
		words = append(words, arg)
	}
	return words
}

func (d *dosShell) copyTree(view dosFileView, args []string, xcopy bool) msx.TrapDisposition {
	command := "COPY"
	if xcopy {
		command = "XCOPY"
		if len(args) == 1 && args[0] == "/?" {
			return d.commandResult(d.text(dosFileHelp[command])+"\r\n", dosSuccess)
		}
	}
	words, options, err := parseDOSTreeCopy(args, xcopy, d.batch != nil)
	if err != nil {
		return d.commandError(err)
	}
	if len(words) < 1 || len(words) > 2 {
		return d.commandError(errors.New(dosFileHelp[command]))
	}
	if slices.ContainsFunc(words, isDOSDevice) {
		return d.commandError(dos2.InvalidDevice)
	}
	target := ""
	if len(words) == 2 {
		target = words[1]
	}
	view = view.snapshotDirectories()
	var plan *dosTreeCopyPlan
	var planErr error
	return d.AwaitHostIO(func() {
		plan, planErr = d.beginTreeCopy(view, words[0], target, options, xcopy)
	}, func() msx.TrapDisposition {
		if planErr != nil {
			return d.commandError(planErr)
		}
		d.transfer = plan.job
		return plan.scan()
	})
}

// A FAT cluster is only meaningful within its volume. Host device/inode
// pairs identify objects even across separate mounts.
type dosCopyIdentities struct {
	drive int
	ids   map[dosDirectoryID]bool
	fat   map[uint32]bool
}

func newDOSCopyIdentities(drive int) dosCopyIdentities {
	return dosCopyIdentities{drive, make(map[dosDirectoryID]bool), make(map[uint32]bool)}
}

func (s dosCopyIdentities) add(info diskfs.Info) {
	if info.Inode != 0 {
		s.ids[dosDirectoryID{device: info.Device, inode: info.Inode}] = true
	}
	if info.FATStartCluster != 0 || info.IsDir() {
		s.fat[info.FATStartCluster] = true
	}
}

type dosTreeCopyPlan struct {
	job                      *dosTransfer
	walk                     dosDirectoryWalk
	options                  dosTreeCopyOptions
	source, mask, renameMask string
	root, destination        dosLocation
	directories              map[dosLocation]dosLocation
	sourceDirs, sourceFiles  dosCopyIdentities
}

func (d *dosShell) beginTreeCopy(view dosFileView, source, target string, options dosTreeCopyOptions, xcopy bool) (*dosTreeCopyPlan, error) {
	root, mask, err := view.recursiveSearch(source)
	if err != nil {
		return nil, err
	}
	drive, name, err := view.resolve(target)
	if err != nil {
		return nil, err
	}
	dest := dosLocation{drive, name}
	var renameMask string
	if leaf := path.Base(name); strings.ContainsAny(leaf, "*?") {
		renameMask, dest.name = leaf, path.Dir(name)
	}
	if strings.ContainsAny(dest.name, "*?") {
		return nil, localize.Errorf("%s: invalid destination directory", dest)
	}
	info, exists, err := d.fileInfo(dest)
	if err != nil {
		return nil, localize.Errorf("%s: %w", dest, err)
	}
	switch {
	case renameMask != "":
	case exists && !info.IsDir():
		if options.recursive {
			return nil, localize.Errorf("%s: %w", dest, dosfs.ErrNotDirectory)
		}
		renameMask, dest.name = path.Base(name), path.Dir(name)
	case !exists && !options.recursive && target != "" && !strings.HasSuffix(target, "\\") &&
		!strings.HasSuffix(target, "/") && !strings.ContainsAny(mask, "*?") && mask != "*.*":
		renameMask, dest.name = path.Base(name), path.Dir(name)
	}
	if options.recursive && d.copyTreePathOverlap(root.location, dest) {
		return nil, localize.Errorf("%s: %w", dest, dosfs.ErrCopyToSelf)
	}

	// Read and validate the plan before making any destination directories.
	job := &dosTransfer{shell: d, verify: options.verify, yes: options.overwrite != 'P', preserveTime: options.preserveTime, ranges: view.ranges}
	if xcopy {
		job.overwrite = options.overwrite
	}
	job.rememberMedia(root.location, dest)
	visibility := dosHiddenAttributes(options.hidden) | diskfs.AttributeSystem
	return &dosTreeCopyPlan{
		job: job, walk: walkDOSDirectories(view, root, visibility), options: options,
		source: source, mask: mask, renameMask: renameMask, root: root.location, destination: dest,
		directories: make(map[dosLocation]dosLocation),
		sourceDirs:  newDOSCopyIdentities(root.location.drive), sourceFiles: newDOSCopyIdentities(root.location.drive),
	}, nil
}

func (p *dosTreeCopyPlan) scan() msx.TrapDisposition {
	j := p.job
	return j.shell.PollBreak(true, func(key byte) msx.TrapDisposition {
		if key != 0 {
			return j.cancel(key)
		}
		if !p.walk.hasNext() {
			return p.awaitPlan(p.validate, j.next)
		}
		return p.awaitPlan(p.scanDirectory, func() msx.TrapDisposition {
			if p.options.recursive {
				return p.scan()
			}
			return p.awaitPlan(p.validate, j.next)
		})
	})
}

func (p *dosTreeCopyPlan) awaitPlan(work func() error, next func() msx.TrapDisposition) msx.TrapDisposition {
	return p.job.runTransferIO(work, func(err error) msx.TrapDisposition {
		if err != nil {
			d := p.job.shell
			d.transfer = nil
			return d.commandError(err)
		}
		return next()
	})
}

func (p *dosTreeCopyPlan) scanDirectory() error {
	node, entries, err := p.walk.next()
	if err != nil {
		return err
	}
	p.sourceDirs.add(node.entry.info)
	relative := strings.TrimPrefix(node.entry.location.name, p.root.name)
	folder := dosLocation{p.destination.drive, path.Join(p.destination.name, relative)}
	if p.options.empty {
		addDOSCopyDirectory(p.directories, folder)
	}
	for _, entry := range entries {
		if entry.info.Type&diskfs.TypeRegular == 0 || !p.walk.view.matches(entry, p.mask) ||
			p.options.archive && entry.info.Attributes&diskfs.AttributeArchive == 0 {
			continue
		}
		leaf := path.Base(entry.location.name)
		if p.renameMask != "" {
			leaf = dosRenameName(leaf, p.renameMask)
		}
		to := dosLocation{folder.drive, path.Join(folder.name, leaf)}
		p.sourceFiles.add(entry.info)
		p.job.items = append(p.job.items, dosTransferItem{[]dosLocation{entry.location}, to})
		addDOSCopyDirectory(p.directories, folder)
	}
	return nil
}

func (p *dosTreeCopyPlan) validate() error {
	job, mask := p.job, p.mask
	if len(job.items) == 0 && (p.walk.view.ranges.active() || len(p.directories) == 0 || mask != "*" && mask != "*.*") {
		return localize.Errorf("%s: no matching files", p.source)
	}
	d := job.shell
	var planned []dosLocation
	for _, folder := range p.directories {
		planned = append(planned, folder)
	}
	slices.SortFunc(planned, func(a, b dosLocation) int { return strings.Compare(a.name, b.name) })
	for _, folder := range planned {
		info, exists, err := d.fileInfo(folder)
		if err != nil {
			return localize.Errorf("%s: %w", folder, err)
		}
		if !exists {
			job.directories = append(job.directories, folder)
			continue
		}
		if !info.IsDir() {
			return localize.Errorf("%s: %w", folder, dosfs.ErrNotDirectory)
		}
		if p.options.recursive && d.isCopySourceObject(p.sourceDirs, folder.drive, info) {
			return localize.Errorf("%s: %w", folder, dosfs.ErrCopyToSelf)
		}
	}
	return d.checkTreeCopyTargets(job.items, p.directories, p.sourceFiles)
}

func addDOSCopyDirectory(directories map[dosLocation]dosLocation, folder dosLocation) {
	for {
		key := folder.folded()
		if _, added := directories[key]; added {
			return
		}
		directories[key] = folder
		if folder.name == "/" {
			return
		}
		folder.name = path.Dir(folder.name)
	}
}

func (d *dosShell) copyTreePathOverlap(source, target dosLocation) bool {
	if d.files.SameRoot(source.drive, target.drive) {
		return dosPathWithin(source.name, target.name)
	}
	a, b := d.shellMount(source.drive), d.shellMount(target.drive)
	if a == nil || b == nil {
		return false
	}
	if a.image || b.image {
		return d.sameCopyImage(source.drive, target.drive) &&
			dosPathWithin(a.within(source.name), b.within(target.name))
	}
	// The destination may not exist yet. Resolve the deepest existing
	// directory in its DOS view before comparing the two physical mounts.
	var info diskfs.Info
	for {
		var err error
		info, err = d.files.Stat(d.ctx, target.drive, target.name)
		if err == nil && info.IsDir() {
			break
		}
		if target.name == "/" || err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		target.name = path.Dir(target.name)
	}
	_, sourceName, err := shellDirectoryPaths(d.ctx, d.files, source.drive, source.name)
	if err != nil {
		return false
	}
	_, targetName, err := shellDirectoryPaths(d.ctx, d.files, target.drive, target.name)
	return err == nil && a.containsHostDirectory(d.ctx, sourceName, b, targetName, info)
}

func dosPathWithin(parent, child string) bool {
	parent, child = strings.ToUpper(parent), strings.ToUpper(child)
	return child == parent || strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}

func (d *dosShell) sameCopyImage(a, b int) bool {
	left, right := d.shellMount(a), d.shellMount(b)
	if left == nil || right == nil || !left.image || !right.image || left.partition != right.partition {
		return false
	}
	medium := d.storage.drives[d.files.PhysicalDrive(a)]
	return medium != nil && medium == d.storage.drives[d.files.PhysicalDrive(b)]
}

func (d *dosShell) isCopySourceObject(source dosCopyIdentities, targetDrive int, info diskfs.Info) bool {
	if info.Inode != 0 {
		return source.ids[dosDirectoryID{device: info.Device, inode: info.Inode}]
	}
	return d.sameCopyImage(source.drive, targetDrive) && source.fat[info.FATStartCluster]
}

func (d *dosShell) checkTreeCopyTargets(items []dosTransferItem, directories map[dosLocation]dosLocation, sourceFiles dosCopyIdentities) error {
	physicalKey := func(location dosLocation) dosLocation {
		return dosLocation{d.files.PhysicalDrive(location.drive), strings.ToUpper(location.name)}
	}
	sources, used := map[dosLocation]bool{}, map[dosLocation]bool{}
	for _, item := range items {
		sources[physicalKey(item.sources[0])] = true
	}
	for _, item := range items {
		key := physicalKey(item.target)
		if sources[key] {
			return localize.Errorf("%s: %w", item.target, dosfs.ErrCopyToSelf)
		}
		if _, directory := directories[item.target.folded()]; directory || used[key] {
			return localize.Errorf("%s: conflicting destinations", item.target)
		}
		used[key] = true
		info, exists, err := d.fileInfo(item.target)
		if err != nil {
			return localize.Errorf("%s: %w", item.target, err)
		}
		if exists {
			if info.Type&diskfs.TypeRegular == 0 {
				return localize.Errorf("%s: destination is not a regular file", item.target)
			}
			if d.isCopySourceObject(sourceFiles, item.target.drive, info) {
				return localize.Errorf("%s: %w", item.target, dosfs.ErrCopyToSelf)
			}
		}
	}
	return nil
}
