package main

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
)

// shellDrive exposes one logical root inside the mounted volume.
type shellDrive struct {
	backing      diskfs.Directory
	hostPath     string
	image        bool
	partition    uint32
	root         string
	openHandles  int
	medium       uint64
	revision     uint64
	lastRevision uint64
	// A CP/M drive borrows the live mount. Its initial subdirectory
	// belongs to that medium, so a replacement starts at the new root.
	flatMount  *shellDrive
	flatMedium uint64
}

func (d *shellDrive) within(name string) string {
	if d.flatMount != nil && d.flatMedium != d.flatMount.medium {
		return name
	}
	return path.Join(d.root, name)
}

func (d *shellDrive) replaceMedium(backing diskfs.Directory, hostPath string) {
	d.backing, d.hostPath, d.root = backing, hostPath, "/"
	d.medium++
	d.revision++
	d.openHandles = 0
}

// An empty position remains a drive in DOS and reports that it has no medium.
type emptyLogicalDisk struct{}

func (emptyLogicalDisk) Stat(context.Context, string) (diskfs.Info, error) {
	return diskfs.Info{}, diskfs.ErrNoMedium
}

func (emptyLogicalDisk) Open(context.Context, string, diskfs.OpenOptions) (diskfs.Handle, error) {
	return nil, diskfs.ErrNoMedium
}

func (emptyLogicalDisk) ReadDir(context.Context, string) ([]diskfs.DirEntry, error) {
	return nil, diskfs.ErrNoMedium
}

func (emptyLogicalDisk) Mkdir(context.Context, string, fs.FileMode) error { return diskfs.ErrNoMedium }
func (emptyLogicalDisk) Remove(context.Context, string, bool) error       { return diskfs.ErrNoMedium }
func (emptyLogicalDisk) Rename(context.Context, string, string) error     { return diskfs.ErrNoMedium }
func (emptyLogicalDisk) SetAttr(context.Context, string, diskfs.AttrUpdate) error {
	return diskfs.ErrNoMedium
}
func (emptyLogicalDisk) Close(context.Context) error { return nil }

func (emptyLogicalDisk) FreeBytes(context.Context) (uint64, error)  { return 0, diskfs.ErrNoMedium }
func (emptyLogicalDisk) TotalBytes(context.Context) (uint64, error) { return 0, diskfs.ErrNoMedium }
func (emptyLogicalDisk) VolumeLabel(context.Context) ([11]byte, error) {
	return [11]byte{}, diskfs.ErrNoMedium
}
func (emptyLogicalDisk) FATGeometry(context.Context) (diskfs.FATGeometry, error) {
	return diskfs.FATGeometry{}, diskfs.ErrNoMedium
}
func (emptyLogicalDisk) FATAllocation(context.Context) (diskfs.FATAllocation, error) {
	return diskfs.FATAllocation{}, diskfs.ErrNoMedium
}
func (emptyLogicalDisk) ReadVolumeSectors(context.Context, uint32, []byte) error {
	return diskfs.ErrNoMedium
}
func (emptyLogicalDisk) WriteVolumeSectors(context.Context, uint32, []byte) error {
	return diskfs.ErrNoMedium
}

// containsHostDirectory checks an existing directory seen through a second
// host mount. Use the configured roots only to locate a candidate, then
// verify its identity through this drive's confined backing.
func (d *shellDrive) containsHostDirectory(ctx context.Context, name string, other *shellDrive, otherName string, info diskfs.Info) bool {
	left, err := filepath.EvalSymlinks(d.hostPath)
	if err != nil {
		return false
	}
	right, err := filepath.EvalSymlinks(other.hostPath)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(left, filepath.Join(right, filepath.FromSlash(other.within(otherName))))
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return false
	}
	candidate := path.Join("/", filepath.ToSlash(relative))
	parent := d.within(name)
	if candidate != parent && !strings.HasPrefix(candidate, strings.TrimSuffix(parent, "/")+"/") {
		return false
	}
	match, err := d.backing.Stat(ctx, candidate)
	return err == nil && match.IsDir() && info.Inode != 0 && match.Inode == info.Inode && match.Device == info.Device
}

func (d *shellDrive) Stat(ctx context.Context, name string) (diskfs.Info, error) {
	return d.backing.Stat(ctx, d.within(name))
}

func (d *shellDrive) Open(ctx context.Context, name string, opts diskfs.OpenOptions) (diskfs.Handle, error) {
	handle, err := d.backing.Open(ctx, d.within(name), opts)
	if err != nil {
		return nil, err
	}
	d.openHandles++
	return &driveHandle{Handle: handle, drive: d, medium: d.medium}, nil
}

type driveHandle struct {
	diskfs.Handle
	drive  *shellDrive
	medium uint64
}

func (h *driveHandle) Close() error {
	if h.drive == nil {
		return nil
	}
	err := h.Handle.Close()
	h.release()
	return err
}

func (h *driveHandle) release() {
	if h.medium == h.drive.medium {
		h.drive.openHandles--
	}
	h.drive = nil
}

func (h *driveHandle) Identity(ctx context.Context) (diskfs.ObjectIdentity, error) {
	if h, ok := h.Handle.(diskfs.HandleIdentityProvider); ok {
		return h.Identity(ctx)
	}
	return nil, diskfs.ErrNotSupported
}

func (h *driveHandle) SetAttr(ctx context.Context, update diskfs.AttrUpdate) error {
	if h, ok := h.Handle.(diskfs.HandleAttrSetter); ok {
		return h.SetAttr(ctx, update)
	}
	return diskfs.ErrNotSupported
}

func (d *shellDrive) ReadDir(ctx context.Context, name string) ([]diskfs.DirEntry, error) {
	return d.backing.ReadDir(ctx, d.within(name))
}

func (d *shellDrive) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	return d.backing.Mkdir(ctx, d.within(name), mode)
}

func (d *shellDrive) Remove(ctx context.Context, name string, directory bool) error {
	return d.backing.Remove(ctx, d.within(name), directory)
}

func (d *shellDrive) Rename(ctx context.Context, oldName, newName string) error {
	return d.backing.Rename(ctx, d.within(oldName), d.within(newName))
}

func (d *shellDrive) RemoveOpen(ctx context.Context, name string, retained diskfs.Handle) error {
	if backing, ok := d.backing.(diskfs.OpenFileNamespace); ok {
		if handle, ok := retained.(*driveHandle); ok {
			err := backing.RemoveOpen(ctx, d.within(name), handle.Handle)
			if err == nil {
				handle.release()
			}
			return err
		}
		return backing.RemoveOpen(ctx, d.within(name), retained)
	}
	return diskfs.ErrNotSupported
}

func (d *shellDrive) RenameOpen(ctx context.Context, oldName, newName string, retained diskfs.Handle) error {
	if backing, ok := d.backing.(diskfs.OpenFileNamespace); ok {
		if handle, ok := retained.(*driveHandle); ok {
			retained = handle.Handle
		}
		return backing.RenameOpen(ctx, d.within(oldName), d.within(newName), retained)
	}
	return diskfs.ErrNotSupported
}

func (d *shellDrive) SetAttr(ctx context.Context, name string, update diskfs.AttrUpdate) error {
	return d.backing.SetAttr(ctx, d.within(name), update)
}

func (d *shellDrive) Readlink(ctx context.Context, name string) (string, error) {
	if backing, ok := d.backing.(diskfs.ReadlinkProvider); ok {
		return backing.Readlink(ctx, d.within(name))
	}
	return "", diskfs.ErrNotSupported
}

func (d *shellDrive) ReadNativeDOSDir(ctx context.Context, name string) (diskfs.NativeDOSDirectory, error) {
	if backing, ok := d.backing.(diskfs.NativeDOSDirectoryProvider); ok {
		return backing.ReadNativeDOSDir(ctx, d.within(name))
	}
	return diskfs.NativeDOSDirectory{}, diskfs.ErrNotSupported
}

func (d *shellDrive) FreeBytes(ctx context.Context) (uint64, error) {
	if backing, ok := d.backing.(interface {
		FreeBytes(context.Context) (uint64, error)
	}); ok {
		return backing.FreeBytes(ctx)
	}
	return 0, diskfs.ErrNotSupported
}

func (d *shellDrive) TotalBytes(ctx context.Context) (uint64, error) {
	if backing, ok := d.backing.(interface {
		TotalBytes(context.Context) (uint64, error)
	}); ok {
		return backing.TotalBytes(ctx)
	}
	return 0, diskfs.ErrNotSupported
}

func (d *shellDrive) VolumeLabel(ctx context.Context) ([11]byte, error) {
	if backing, ok := d.backing.(interface {
		VolumeLabel(context.Context) ([11]byte, error)
	}); ok {
		return backing.VolumeLabel(ctx)
	}
	return [11]byte{}, diskfs.ErrNotSupported
}

func (d *shellDrive) FATGeometry(ctx context.Context) (diskfs.FATGeometry, error) {
	if backing, ok := d.backing.(diskfs.FATGeometryProvider); ok {
		return backing.FATGeometry(ctx)
	}
	return diskfs.FATGeometry{}, diskfs.ErrNotSupported
}

func (d *shellDrive) FATAllocation(ctx context.Context) (diskfs.FATAllocation, error) {
	if backing, ok := d.backing.(diskfs.FATAllocationProvider); ok {
		return backing.FATAllocation(ctx)
	}
	return diskfs.FATAllocation{}, diskfs.ErrNotSupported
}

func (d *shellDrive) ReadVolumeSectors(ctx context.Context, sector uint32, data []byte) error {
	if backing, ok := d.backing.(diskfs.VolumeSectorReader); ok {
		return backing.ReadVolumeSectors(ctx, sector, data)
	}
	return diskfs.ErrNotSupported
}

func (d *shellDrive) WriteVolumeSectors(ctx context.Context, sector uint32, data []byte) error {
	if backing, ok := d.backing.(diskfs.VolumeSectorWriter); ok {
		return backing.WriteVolumeSectors(ctx, sector, data)
	}
	return diskfs.ErrNotSupported
}

func (d *shellDrive) VolumeRevision() uint64 {
	if backing, ok := d.backing.(diskfs.VolumeRevisionProvider); ok {
		if revision := backing.VolumeRevision(); revision != d.lastRevision {
			d.lastRevision = revision
			d.revision++
		}
	}
	return d.revision
}

func (d *shellDrive) Close(context.Context) error { return nil }

func (s *vsxStorage) openShellDrives(backings []diskfs.Directory, codepage uint32) error {
	directories := make([]diskfs.Directory, len(backings))
	for i, backing := range backings {
		if backing == nil {
			continue
		}
		name, partition, image := s.opts.driveRoots[i], s.opts.vsxImages[i].partition, s.drives[i] != nil
		if image {
			name = s.opts.vsxImages[i].path
		}
		if name != "" {
			absolute, err := filepath.Abs(name)
			if err != nil {
				return err
			}
			name = absolute
		}
		drive := &shellDrive{backing: backing, hostPath: name, image: image, partition: partition, root: "/"}
		s.shellDrives[i], directories[i] = drive, drive
	}
	files, err := dosfs.New(dosfs.Options{Drives: len(directories), Directories: directories, OEMCodepage: codepage})
	s.shellFiles = files
	return err
}

func (s *vsxStorage) closeShellDrives(ctx context.Context) error {
	if s.shellFiles != nil {
		return s.shellFiles.Close(ctx)
	}
	return nil
}

func (d *shellDrive) displayRoot() string {
	return d.displayLocation(d.root)
}

func (d *shellDrive) displayLocation(location string) string {
	if !d.image {
		return filepath.Join(d.hostPath, filepath.FromSlash(location))
	}
	name := d.hostPath
	if d.partition != 0 {
		name = fmt.Sprintf("%s#%d", name, d.partition)
	}
	if location != "/" {
		name += ":" + location
	}
	return name
}
