//go:build msxqt

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/hostfs"
	"go.one-one.info/vsxnova/internal/localize"
)

func (s *vsxStorage) hasRemovableLogicalDisk(slot int) bool {
	return s != nil && slot >= 0 && slot < len(s.shellDrives) && s.shellDrives[slot] != nil &&
		s.opts.vsxImages[slot].controller == ""
}

func (s *machineSession) planQtLogicalDisk(action string, slot int, path string, writable bool, partition uint32, save func(map[int]qtLogicalMedium) error) (qtMediaWork, error) {
	storage := s.storage
	if !storage.hasRemovableLogicalDisk(slot) {
		return qtMediaWork{}, localize.New("Invalid disk slot.")
	}
	if action == "inspect-image" {
		return storage.planQtImageInspection(s.ctx, path)
	}
	if action == "eject" && storage.shellDrives[slot].hostPath == "" && save == nil {
		return qtMediaWork{}, nil
	}

	prepareCtx := s.ctx
	ctx := context.WithoutCancel(prepareCtx)
	var folder *folderReplacement
	var image *mappedImage
	var directory diskfs.Directory
	var spec vsxImageSpec
	var root string
	var newImage bool
	var retiredErr error
	var openVolume func() error
	work := qtMediaWork{}
	switch action {
	case "eject":
		path = ""
	case "current-directory", "insert-folder":
		if action == "current-directory" {
			root, path = ".", "."
		}
		if path == "" {
			return qtMediaWork{}, localize.New("Choose a local disk folder.")
		}
		work.prepare = func() (err error) {
			folder, err = prepareFolderReplacement(path)
			if err == nil {
				path = folder.path
				if root == "" {
					root = path
				}
			}
			return err
		}
	case "insert-image":
		if path == "" {
			return qtMediaWork{}, localize.New("Choose a local media file.")
		}
		staging := vsxStorage{images: slices.Clone(storage.images), codepage: storage.codepage}
		knownImages := len(staging.images)
		openVolume = func() (err error) {
			directory, err = image.image.OpenVolume(prepareCtx, partition, staging.codepage)
			return err
		}
		work.prepare = func() (err error) {
			path, err = filepath.Abs(path)
			if err != nil {
				return err
			}
			image, err = staging.openImage(path, writable)
			if err != nil {
				return err
			}
			newImage = len(staging.images) != knownImages
			spec = vsxImageSpec{path: path, partition: partition, writable: writable}
			if newImage {
				return openVolume()
			}
			return nil
		}
	default:
		return qtMediaWork{}, localize.New("Unknown media action.")
	}

	work.beginCommit = func() (func() error, error) {
		if err := s.checkLogicalDiskChange(slot); err != nil {
			return nil, err
		}
		oldImage, oldFolder := storage.drives[slot], storage.folders[slot]
		releaseImage := oldImage != nil && oldImage != image &&
			!slices.Contains(storage.drives[:slot], oldImage) && !slices.Contains(storage.drives[slot+1:], oldImage)
		releaseFolder := oldFolder != nil &&
			!slices.Contains(storage.folders[:slot], oldFolder) && !slices.Contains(storage.folders[slot+1:], oldFolder)
		openMountedVolume := image != nil && !newImage
		if !releaseImage && !releaseFolder && !openMountedVolume && save == nil {
			return nil, nil
		}
		return func() error {
			if openMountedVolume {
				if err := openVolume(); err != nil {
					return err
				}
			}
			if releaseImage {
				detached, err := oldImage.image.ReplaceMedium(ctx, nil, 0, true)
				if !detached {
					return err
				}
				retiredErr = errors.Join(err, oldImage.image.Close(ctx))
			}
			if releaseFolder {
				retiredErr = errors.Join(retiredErr, oldFolder.Close(ctx))
			}
			if save != nil {
				retiredErr = errors.Join(retiredErr, qtProfileMediaError(save(map[int]qtLogicalMedium{
					slot: {root: root, image: spec},
				})))
			}
			return nil
		}, nil
	}
	work.install = func() error {
		oldImage := storage.drives[slot]
		var candidate *hostfs.Directory
		if folder != nil {
			candidate, folder.candidate = folder.candidate, nil
		}
		s.publishLogicalDisk(slot, path, root, candidate, image, directory, spec)
		if oldImage != nil && !slices.Contains(storage.drives[:], oldImage) {
			storage.images = slices.DeleteFunc(storage.images, func(mapped *mappedImage) bool { return mapped == oldImage })
		}
		if newImage {
			storage.images = append(storage.images, image)
			newImage = false
		}
		return retiredErr
	}
	work.discard = func() error {
		if folder != nil {
			return folder.close(ctx)
		}
		if newImage {
			return image.image.Close(ctx)
		}
		return nil
	}
	return work, nil
}

func (s *vsxStorage) planQtImageInspection(ctx context.Context, path string) (qtMediaWork, error) {
	if path == "" {
		return qtMediaWork{}, localize.New("Choose a local media file.")
	}
	mounted, codepage := slices.Clone(s.images), s.codepage
	var partitions []qtImagePartition
	return qtMediaWork{
		prepare: func() (err error) {
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			for _, medium := range mounted {
				if medium.info != nil && os.SameFile(info, medium.info) {
					partitions, err = qtImagePartitions(ctx, medium, codepage)
					return err
				}
			}
			staging := &vsxStorage{}
			medium, err := staging.openImage(path, false)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, staging.close()) }()
			partitions, err = qtImagePartitions(ctx, medium, codepage)
			return err
		},
		install:    func() error { return nil },
		partitions: &partitions,
	}, nil
}
