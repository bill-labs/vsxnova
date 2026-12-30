package main

import (
	"context"
	"errors"

	"path"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
)

func (d *dosShell) dosDriveView(drive int) string {
	letter := string(rune('A'+drive)) + ":"
	if !d.DOS2() {
		return letter
	}
	directory, _ := d.Directory(drive)
	if directory == "" {
		directory = "/"
	}
	return letter + strings.ReplaceAll(directory, "/", `\`)
}

func (d *dosShell) shellMount(drive int) *shellDrive {
	drive = d.files.PhysicalDrive(drive)
	if d.storage == nil || drive < 0 || drive >= len(d.storage.shellDrives) {
		return nil
	}
	return d.storage.shellDrives[drive]
}

func (d *dosShell) hostDirectoryName(drive int) string {
	return d.hostDirectoryLookup(drive)()
}

func (d *dosShell) hostDirectoryLookup(drive int) func() string {
	mount := d.shellMount(drive)
	if mount == nil {
		return func() string { return "" }
	}
	if d.DOS2() {
		name := mount.displayRoot()
		return func() string { return name }
	}
	current, _ := d.Directory(drive)
	ctx, files := d.ctx, d.files
	return func() string {
		_, canonical, err := shellDirectoryPaths(ctx, files, drive, current)
		if err != nil {
			return mount.displayRoot()
		}
		return mount.displayLocation(mount.within(canonical))
	}
}

func (d *dosShell) directoryResult(output string, err error) msx.TrapDisposition {
	if err != nil {
		return d.commandError(err)
	}
	return d.commandResult(output, dosSuccess)
}

func (d *dosShell) navigateDirectory(args []string, selectDrive bool,
	done func(string, error) msx.TrapDisposition) msx.TrapDisposition {
	rebind := len(args) > 0 && strings.EqualFold(args[0], "-r")
	if rebind {
		args = args[1:]
	}
	drive := int(d.DefaultDrive())
	var prefix string
	if len(args) != 0 && len(args[0]) >= 2 && args[0][1] == ':' {
		prefix = strings.ToUpper(args[0][:2])
		var ok bool
		if drive, ok = vbdosDrive(prefix); !ok {
			return done("", diskfs.ErrInvalidPath)
		}
		if len(args[0]) == 2 {
			args = args[1:]
		} else {
			args = append([]string{args[0][2:]}, args[1:]...)
		}
	}
	if len(args) > 1 {
		return done("", localize.New("Use CD [-R] [D:] [PATH|-]"))
	}
	if !d.files.Available(drive) {
		return done("", localize.New("Invalid drive"))
	}
	if len(args) == 0 && !rebind {
		view := d.dosDriveView(drive)
		if d.DOS2() {
			return done(view+"\r\n", nil)
		}
		lookup := d.hostDirectoryLookup(drive)
		var output string
		return d.AwaitHostIO(func() { output = lookup() }, func() msx.TrapDisposition {
			if output == "" {
				output = view
			}
			return done(output+"\r\n", nil)
		})
	}
	name := "."
	if len(args) != 0 {
		name = args[0]
	}
	before := d.dosDriveView(int(d.DefaultDrive()))
	finish := func() msx.TrapDisposition {
		if selectDrive && prefix != "" {
			d.SetDrive(byte(drive))
		}
		if d.DOS2() && before != d.dosDriveView(int(d.DefaultDrive())) {
			d.previousDOSLocation = before
		}
		return done("", nil)
	}
	return d.NavigateDirectory(prefix+name, rebind, func(err error) msx.TrapDisposition {
		if err == nil {
			return finish()
		}
		if !d.DOS2() || rebind || prefix != "" || name == "-" || strings.HasPrefix(name, "\\") ||
			strings.HasPrefix(name, "/") || !dosDirectoryMissing(err) {
			return done("", err)
		}
		return d.navigateCDPath(name, func(found bool, searchErr error) msx.TrapDisposition {
			if searchErr != nil {
				return done("", searchErr)
			}
			if !found {
				return done("", err)
			}
			return finish()
		})
	})
}

func (s *vsxStorage) ResolveDirectory(ctx context.Context, drive int, current, name string, rebind bool) (string, string, error) {
	mount := s.shellDrives[drive]
	name = strings.ReplaceAll(name, `\`, "/")
	if !rebind {
		relative, err := dosfs.Resolve(current, name)
		if err != nil {
			return "", "", err
		}
		alias, canonical, err := shellDirectoryPaths(ctx, s.shellFiles, drive, relative)
		return alias, mount.within(canonical), err
	}
	base := mount.root
	if !strings.HasPrefix(name, "/") {
		_, currentName, err := shellDirectoryPaths(ctx, s.shellFiles, drive, current)
		if err != nil {
			if !dosDirectoryMissing(err) || name != ".." {
				return "", "", err
			}
			// The old leaf is gone. Resolve its surviving parent within the mount.
			_, parent, err := shellDirectoryPaths(ctx, s.shellFiles, drive, path.Dir(current))
			return "/", mount.within(parent), err
		}
		base = mount.within(currentName)
	}
	if strings.ContainsAny(name, ":\x00") {
		return "", "", diskfs.ErrInvalidPath
	}
	location := path.Join("/\x00", base, name)
	if location != "/\x00" && !strings.HasPrefix(location, "/\x00/") {
		return "", "", diskfs.ErrInvalidPath
	}
	relative := path.Clean("/" + strings.TrimPrefix(location, "/\x00"))
	_, canonical, err := s.resolveDirectoryInRoot(ctx, mount, "/", relative)
	return "/", canonical, err
}

func (s *vsxStorage) resolveDirectoryInRoot(ctx context.Context, mount *shellDrive, root, name string) (string, string, error) {
	view := &shellDrive{backing: mount.backing, root: root}
	files, err := dosfs.New(dosfs.Options{
		Drives: 1, Directories: []diskfs.Directory{view}, OEMCodepage: s.shellFiles.Codepage(),
	})
	if err != nil {
		return "", "", err
	}
	alias, canonical, err := shellDirectoryPaths(ctx, files, 0, name)
	return alias, canonical, errors.Join(err, files.Close(context.WithoutCancel(ctx)))
}

func (s *vsxStorage) DirectoryRoot(drive int) string { return s.shellDrives[drive].root }

func (s *vsxStorage) FlatView(ctx context.Context, directories []string, active int) (*dosfs.Files, []int, error) {
	backings := make([]diskfs.Directory, len(directories))
	var restored []int
	for drive, directory := range directories {
		mount := s.shellDrives[drive]
		if mount == nil || !s.shellFiles.Available(drive) {
			continue
		}
		if mount.hostPath == "" {
			backings[drive] = &shellDrive{backing: mount, root: "/", flatMount: mount, flatMedium: mount.medium}
			continue
		}
		_, location, err := s.ResolveDirectory(ctx, drive, "/", directory, false)
		if active >= 0 && drive != active && dosDirectoryMissing(err) {
			location, err = mount.root, nil
			restored = append(restored, drive)
		}
		if err == nil {
			info, statErr := mount.backing.Stat(ctx, location)
			err = statErr
			if err == nil && !info.IsDir() {
				err = dosfs.ErrNotDirectory
			}
		}
		if err != nil {
			return nil, nil, localize.Errorf("drive %c: %w", 'A'+drive, err)
		}
		relative := strings.TrimPrefix(location, strings.TrimSuffix(mount.root, "/"))
		backings[drive] = &shellDrive{backing: mount, root: relative, flatMount: mount, flatMedium: mount.medium}
	}
	view, err := dosfs.New(dosfs.Options{Drives: len(backings), Directories: backings, OEMCodepage: s.shellFiles.Codepage()})
	return view, restored, err
}

func (s *vsxStorage) PrepareRebindDirectory(ctx context.Context, drive int, root, directory string, useRootOnError bool) (string, func(), error) {
	mount := s.shellDrives[drive]
	info, err := mount.backing.Stat(ctx, root)
	if err != nil {
		return "", nil, err
	}
	if !info.IsDir() {
		return "", nil, dosfs.ErrNotDirectory
	}
	changed := root != mount.root
	if changed && mount.openHandles != 0 {
		return "", nil, localize.Errorf("close the open files on %c: to change its root: %w", 'A'+drive, dosfs.ErrFileOpen)
	}
	alias := "/"
	if directory != "/" {
		resolved, _, err := s.resolveDirectoryInRoot(ctx, mount, root, directory)
		if err == nil {
			alias = resolved
		} else if !useRootOnError {
			return "", nil, err
		}
	}
	if !changed {
		return alias, nil, nil
	}
	if err := s.shellFiles.Reset(ctx, drive); err != nil {
		return "", nil, err
	}
	return alias, func() {
		mount.root = root
		mount.revision++
	}, nil
}

// Resolve a directory to both the existing DOS spelling and the backing
// spelling. This keeps prompts and .COM programs on the same 8.3 view.
func shellDirectoryPaths(ctx context.Context, files *dosfs.Files, drive int, name string) (alias, canonical string, err error) {
	alias, canonical = "/", "/"
	for _, part := range strings.Split(strings.Trim(name, "/"), "/") {
		if part == "" {
			continue
		}
		short, actual, err := files.LookupComponent(ctx, drive, alias, part, true)
		if err != nil {
			return "", "", err
		}
		alias, canonical = path.Join(alias, short), path.Join(canonical, actual)
	}
	return alias, canonical, nil
}
