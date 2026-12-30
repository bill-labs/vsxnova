package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/hostfs"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx"
)

func (opts options) hasHostDrives() bool {
	return opts.driveRoots != [8]string{}
}

func (opts options) hasFileDrives() bool {
	return opts.hasHostDrives() || opts.emptyFileDrives != [8]bool{} || slices.ContainsFunc(opts.vsxImages[:], func(image vsxImageSpec) bool {
		return image.path != ""
	})
}

// The command owns the drive roots across BIOS resets.
func openHostDrives(opts options, roms msx.ROMSet) (*dosfs.Files, func() error, error) {
	return openDirectoryDrives(opts, roms.Language.Codec.OEMCodepage(), nil)
}

func openDirectoryDrives(opts options, codepage uint32, storage *vsxStorage) (_ *dosfs.Files, closeFiles func() error, err error) {
	ctx := context.Background()
	directories := make([]diskfs.Directory, 0, len(opts.driveRoots))
	backings := make(map[string]*hostfs.Directory)
	var folders [8]*hostfs.Directory
	var files *dosfs.Files
	closeFiles = func() error {
		var closeErr error
		if files != nil {
			closeErr = files.Close(ctx)
		}
		for _, directory := range backings {
			closeErr = errors.Join(closeErr, directory.Close(ctx))
		}
		return closeErr
	}
	closeOnError := closeFiles
	defer func() {
		if err != nil {
			err = errors.Join(err, closeOnError())
		}
	}()
	for i, path := range opts.driveRoots {
		if path == "" {
			if storage != nil && storage.directories[i] != nil {
				directories = directories[:i+1]
				directories[i] = storage.directories[i]
			} else if opts.emptyFileDrives[i] {
				directories = directories[:i+1]
				directories[i] = emptyLogicalDisk{}
			}
			continue
		}
		directory := backings[path]
		if directory == nil {
			directory, err = hostfs.Open(path)
			if err != nil {
				return nil, nil, localize.Errorf("drive %c: %w", 'A'+i, err)
			}
			backings[path] = directory
		}
		directories = directories[:i+1]
		directories[i] = directory
		folders[i] = directory
	}
	if len(directories) == 0 {
		return nil, closeFiles, nil
	}
	if storage != nil {
		if err := storage.openShellDrives(directories, codepage); err != nil {
			return nil, nil, err
		}
		storage.folders = folders
		backings = nil
		return storage.shellFiles, closeFiles, nil
	}
	files, err = dosfs.New(dosfs.Options{
		Drives: len(directories), Directories: directories, OEMCodepage: codepage,
	})
	return files, closeFiles, err
}

type folderReplacement struct {
	path      string
	candidate *hostfs.Directory
	retired   *hostfs.Directory
}

func prepareFolderReplacement(path string) (*folderReplacement, error) {
	if path == "" {
		return nil, diskfs.ErrInvalidArgument
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	folder, err := hostfs.Open(absolute)
	if err != nil {
		return nil, err
	}
	return &folderReplacement{path: absolute, candidate: folder}, nil
}

func (r *folderReplacement) close(ctx context.Context) error {
	var err error
	for _, folder := range []*hostfs.Directory{r.candidate, r.retired} {
		if folder != nil {
			err = errors.Join(err, folder.Close(ctx))
		}
	}
	r.candidate, r.retired = nil, nil
	return err
}

func (s *vsxStorage) hasFolderDrive(slot int) bool {
	return s != nil && slot >= 0 && slot < len(s.folders) && s.folders[slot] != nil
}

func (s *machineSession) checkLogicalDiskChange(slot int) error {
	if s.machine.HostIOPending() {
		return localize.New("the disk is busy")
	}
	service, _ := s.extension.(*vsx.Service)
	if s.storage.shellDrives[slot].openHandles != 0 || service != nil && service.HasOpenFiles(slot) {
		return dosfs.ErrFileOpen
	}
	return s.storage.shellFiles.Reset(s.ctx, slot)
}

// installFolderReplacement publishes the prepared folder on the machine
// lane. The caller closes the replacement after installation or on failure.
func (s *machineSession) installFolderReplacement(slot int, r *folderReplacement) error {
	storage := s.storage
	if !storage.hasFolderDrive(slot) || r.candidate == nil {
		return diskfs.ErrInvalidArgument
	}
	if err := s.checkLogicalDiskChange(slot); err != nil {
		return err
	}
	old := storage.folders[slot]
	s.publishLogicalDisk(slot, r.path, r.path, r.candidate, nil, nil, vsxImageSpec{})
	r.candidate = nil
	if !slices.Contains(storage.folders[:], old) {
		r.retired = old
	}
	return nil
}

func (s *machineSession) publishLogicalDisk(slot int, path, root string, folder *hostfs.Directory,
	image *mappedImage, directory diskfs.Directory, spec vsxImageSpec) {
	storage := s.storage
	storage.folders[slot], storage.drives[slot], storage.directories[slot] = folder, image, directory
	s.opts.driveRoots[slot], storage.opts.driveRoots[slot] = root, root
	s.opts.vsxImages[slot], storage.opts.vsxImages[slot] = spec, spec
	empty := folder == nil && directory == nil
	s.opts.emptyFileDrives[slot], storage.opts.emptyFileDrives[slot] = empty, empty

	backing := directory
	switch {
	case folder != nil:
		backing = folder
	case backing == nil:
		backing = emptyLogicalDisk{}
	}
	drive := storage.shellDrives[slot]
	drive.image, drive.partition = image != nil, spec.partition
	drive.replaceMedium(backing, path)
	if service, ok := s.extension.(*vsx.Service); ok {
		service.VolumeReplaced(slot)
	}
}

func (s *vsxStorage) closeFolders(ctx context.Context) error {
	var err error
	for slot, folder := range s.folders {
		if folder != nil && !slices.Contains(s.folders[:slot], folder) {
			err = errors.Join(err, folder.Close(ctx))
		}
	}
	return err
}
