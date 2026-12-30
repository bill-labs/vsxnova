package vsx

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/vbdos"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

// DirectoryRoots resolves paths against a mounted volume. Locations are
// backend paths within the mount and survive changes of its visible root.
// PrepareRebindDirectory validates the new root and the path within it.
// The returned publication performs no I/O.
type DirectoryRoots interface {
	ResolveDirectory(context.Context, int, string, string, bool) (alias, location string, err error)
	DirectoryRoot(int) string
	PrepareRebindDirectory(ctx context.Context, drive int, root, directory string, useRootOnError bool) (alias string, publish func(), err error)
	// FlatView returns the CP/M view and the drives that need to return
	// to their visible roots. A negative active drive disables recovery.
	FlatView(ctx context.Context, directories []string, active int) (*dosfs.Files, []int, error)
}

type directoryPosition struct {
	root, location string
}

type directoryNavigation struct {
	ctx           context.Context
	roots         DirectoryRoots
	drive         int
	current, name string
	previous      directoryPosition
	dos2          bool
}

type directoryDestination struct {
	alias, location string
	before          directoryPosition
}

// Position is the active physical drive and its directory within the
// session's visible root. Guest drive assignments do not survive RESET.
type Position struct {
	Drive     int
	Directory string
	location  string
	lost      bool
	preferred *compatibilityMode
}

func (s *Service) Position() Position {
	drive, engine := int(s.basicDrive()), s.engine
	if d := s.dos; d != nil && d.active {
		drive, engine = d.DriveFiles().PhysicalDrive(int(d.drive)), d.engine
	}
	directory, _ := engine.Directory(drive)
	p := Position{Drive: drive, Directory: directory}
	if s.standaloneROM && s.dos != nil && s.dos.preferred != nil {
		mode := *s.dos.preferred
		p.preferred = &mode
	}
	if drive >= 0 && drive < len(s.replacedVolume) {
		p.lost = s.replacedVolume[drive]
	}
	if s.roots != nil && s.files.Available(drive) {
		_, location, err := s.roots.ResolveDirectory(s.ctx, drive, directory, ".", false)
		p.location, p.lost = location, p.lost || err != nil
	}
	return p
}

// restorePosition restores one saved directory and reports whether the
// exact location still exists. All other drives start at their roots.
func (s *Service) restorePosition(saved *Position) (Position, bool) {
	p := Position{Directory: "/"}
	if saved == nil {
		return p, true
	}
	if s.files.Available(saved.Drive) {
		p.Drive = saved.Drive
		directory := path.Clean("/" + saved.Directory)
		exact := !saved.lost
		if s.roots != nil && saved.location != "" {
			if relative, inside := relativeDirectory(s.roots.DirectoryRoot(p.Drive), saved.location); inside {
				directory = relative
			} else {
				directory, exact = "/", false
			}
		}
		for {
			alias, err := s.resolveDirectoryAlias(p.Drive, directory)
			if err == nil && s.engine.SetDirectory(p.Drive, alias) == nil {
				p.Directory = alias
				return p, exact
			}
			if directory == "/" {
				break
			}
			directory = path.Dir(directory)
			exact = false
		}
	}
	for drive := range s.files.Drives() {
		if s.files.Available(drive) {
			p.Drive = drive
			break
		}
	}
	return p, false
}

func (s *Service) resolveDirectoryAlias(drive int, directory string) (string, error) {
	if s.roots == nil {
		return directory, nil
	}
	alias, _, err := s.roots.ResolveDirectory(s.ctx, drive, "/", directory, false)
	return alias, err
}

func navigationDrive(selected byte, name string) (int, string, error) {
	drive := int(selected)
	if letter, name, ok := strings.Cut(name, ":"); ok {
		letter = strings.ToUpper(letter)
		if len(letter) != 1 || letter[0] < 'A' || letter[0] > 'H' {
			return 0, "", diskfs.ErrInvalidPath
		}
		return int(letter[0] - 'A'), name, nil
	}
	return drive, name, nil
}

func (s *Service) navigate(files *dosfs.Files, engine *vbdos.Engine, selected byte, name string, rebind, dos2 bool,
	done func(error) msx.TrapDisposition) msx.TrapDisposition {
	logical, name, err := navigationDrive(selected, name)
	if err != nil {
		return done(err)
	}
	request, err := s.directoryNavigation(files, engine, logical, name, dos2)
	if err != nil {
		return done(err)
	}
	return s.awaitDirectoryNavigation(engine, request, rebind, done)
}

func (s *Service) awaitDirectoryNavigation(engine *vbdos.Engine, request directoryNavigation, rebind bool,
	done func(error) msx.TrapDisposition) msx.TrapDisposition {
	openFCBs := rebind && s.hasOpenFCBs(request.drive)
	var publish func()
	var err error
	return s.machine.AwaitHostIO(func() {
		publish, err = s.prepareDirectoryNavigation(engine, request, rebind, openFCBs)
	}, func() msx.TrapDisposition {
		if err == nil {
			publish()
		}
		return done(err)
	})
}

func (s *Service) prepareDirectoryNavigation(engine *vbdos.Engine, request directoryNavigation, rebind, openFCBs bool) (func(), error) {
	target, err := request.resolve(rebind)
	if err != nil {
		return nil, err
	}
	drive := request.drive
	var setDirectory func()
	if !rebind {
		setDirectory, err = engine.PrepareDirectory(drive, target.alias)
	} else {
		if openFCBs && target.location != target.before.root {
			return nil, openFCBRootError(drive)
		}
		directory := "/"
		if request.name == "-" {
			if relative, inside := relativeDirectory(target.location, request.previous.location); inside {
				directory = relative
			}
		}
		setDirectory, err = s.prepareReboundDirectory(engine, drive, target.location, directory, request.name == "-")
	}
	if err != nil {
		return nil, err
	}
	return func() {
		setDirectory()
		s.recordNavigation(drive, target, rebind)
	}, nil
}

func (s *Service) prepareReboundDirectory(engine *vbdos.Engine, drive int, root, directory string, useRootOnError bool) (func(), error) {
	alias, setRoot, err := s.roots.PrepareRebindDirectory(s.ctx, drive, root, directory, useRootOnError)
	if err != nil {
		return nil, err
	}
	setDirectory, err := engine.PrepareResolvedDirectory(drive, alias)
	if err != nil {
		return nil, err
	}
	return func() {
		if setRoot != nil {
			setRoot()
			s.VolumeChanged(drive)
		}
		setDirectory()
	}, nil
}

func relativeDirectory(root, location string) (string, bool) {
	if location == root {
		return "/", true
	}
	relative, inside := strings.CutPrefix(location, strings.TrimSuffix(root, "/")+"/")
	return "/" + relative, inside
}

func (s *Service) directoryNavigation(files *dosfs.Files, engine *vbdos.Engine, logical int, name string, dos2 bool) (directoryNavigation, error) {
	if !files.Available(logical) {
		return directoryNavigation{}, localize.Errorf("invalid drive %c:", 'A'+logical)
	}
	drive := files.PhysicalDrive(logical)
	current, _ := engine.Directory(drive)
	if name == "" {
		name = "."
	}
	return directoryNavigation{ctx: s.ctx, roots: s.roots, drive: drive, current: current,
		name: name, previous: s.previousDirectory[drive], dos2: dos2}, nil
}

func (r directoryNavigation) resolve(rebind bool) (directoryDestination, error) {
	alias, location, err := r.resolvePath(r.name, rebind)
	if err != nil {
		return directoryDestination{}, err
	}
	// The destination was resolved independently. A vanished working
	// directory cannot be saved for CD -, but must not prevent leaving it.
	_, before, err := r.resolvePath(".", false)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, dosfs.ErrNotDirectory) {
		before = ""
	} else if err != nil {
		return directoryDestination{}, err
	}
	previous := directoryPosition{location: before}
	if r.roots != nil {
		previous.root = r.roots.DirectoryRoot(r.drive)
	}
	return directoryDestination{alias: alias, location: location, before: previous}, nil
}

func (s *Service) recordNavigation(drive int, target directoryDestination, rebind bool) {
	if target.before.location != "" && (target.before.location != target.location || rebind) {
		s.previousDirectory[drive] = target.before
	}
	s.replacedVolume[drive] = false
}

func openFCBRootError(drive int) error {
	return localize.Errorf("close the open files on %c: to change its root: %w", 'A'+drive, dosfs.ErrFileOpen)
}

func (d *dosSession) SaveLocation() (DOSRestore, error) {
	logical := int(d.DefaultDrive())
	if !d.DriveFiles().Available(logical) {
		return nil, diskfs.ErrInvalidPath
	}
	physical := d.DriveFiles().PhysicalDrive(logical)
	directory, _ := d.Directory(logical)
	s := d.service
	var root string
	if s.roots != nil {
		root = s.roots.DirectoryRoot(physical)
	}
	previous := s.previousDirectory[physical]
	return func() (DOSRestoreWork, error) {
		files := d.DriveFiles()
		if !files.Available(logical) || files.PhysicalDrive(logical) != physical {
			return nil, diskfs.ErrInvalidPath
		}
		rebind := s.roots != nil && s.roots.DirectoryRoot(physical) != root
		if rebind && s.hasOpenFCBs(physical) {
			return nil, openFCBRootError(physical)
		}
		engine := d.engine
		return func() (func(), error) {
			var publish func()
			var err error
			if rebind {
				publish, err = s.prepareReboundDirectory(engine, physical, root, directory, false)
			} else {
				publish, err = engine.PrepareDirectory(physical, directory)
			}
			if err != nil {
				return nil, err
			}
			return func() {
				publish()
				s.previousDirectory[physical] = previous
				d.SetDrive(byte(logical))
			}, nil
		}, nil
	}, nil
}

func (s *Service) hasOpenFCBs(drive int) bool {
	if s.engine.HasOpenFiles(drive) {
		return true
	}
	for _, d := range []*dosSession{s.dos, s.residentDOS2} {
		if d == nil {
			continue
		}
		if d.engine != s.engine && d.engine.HasOpenFiles(drive) ||
			d.dos2 != nil && d.dos2.fcb != nil && d.dos2.fcb.HasOpenFiles(drive) {
			return true
		}
	}
	return false
}

func (r directoryNavigation) resolvePath(name string, rebind bool) (string, string, error) {
	if rebind && r.roots == nil {
		return "", "", diskfs.ErrNotSupported
	}
	if name == "-" {
		previous := r.previous
		if previous.location == "" {
			return "", "", localize.New("no previous directory")
		}
		if r.roots == nil {
			return previous.location, previous.location, nil
		}
		if rebind {
			return "/", previous.root, nil
		}
		relative, inside := relativeDirectory(r.roots.DirectoryRoot(r.drive), previous.location)
		if !inside {
			return "", "", diskfs.ErrInvalidPath
		}
		name = relative
	}
	if !rebind && r.dos2 {
		input := strings.ReplaceAll(name, `\`, "/")
		base := strings.TrimPrefix(r.current, "/")
		if strings.HasPrefix(input, "/") {
			base = ""
		}
		marked := path.Join("/\x00", base, input)
		if marked != "/\x00" && !strings.HasPrefix(marked, "/\x00/") {
			return "", "", localize.Errorf("%s leaves the root of %c:", name, 'A'+r.drive)
		}
	}
	if r.roots != nil {
		return r.roots.ResolveDirectory(r.ctx, r.drive, r.current, name, rebind)
	}
	resolved, err := dosfs.Resolve(r.current, name)
	return resolved, resolved, err
}
