package dos2

import (
	"errors"
	"io"
	"io/fs"
	"syscall"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	"go.one-one.info/emulation/diskfs/vbdos"
	"go.one-one.info/emulation/z80"
	sn "go.one-one.info/sn-go"
)

const (
	DiskWriteError      Status = 0xfe
	DiskNotReady        Status = 0xfc
	SectorNotFound      Status = 0xf9
	WriteProtected      Status = 0xf8
	NotDOSDisk          Status = 0xf6
	WrongDisk           Status = 0xf5
	WrongDiskForFile    Status = 0xf4
	FileAllocationError Status = 0xc8
	GeneralDiskError    Status = 0xfd
	CannotFormat        Status = 0xf0
	NoDirectory         Status = 0xd6
	DirectoryFull       Status = 0xd5
	DiskFull            Status = 0xd4
	DirectoryNotEmpty   Status = 0xd0
	InvalidPath         Status = 0xd9
	PathTooLong         Status = 0xd8
	DiskError           Status = 0x9d // disk operation aborted
	OutputError         Status = 0x9c
	InputError          Status = 0x9b
	ControlC            Status = 0x9e
	BadCommand          Status = 0x8e
)

// FileStatus is the DOS2 boundary for the directory backend's actual errors.
func FileStatus(err error) Status {
	var status Status
	switch {
	case err == nil:
		return 0
	case errors.As(err, &status):
		return status
	case errors.Is(err, dosfs.ErrNotDirectory), errors.Is(err, syscall.ENOTDIR):
		return NoDirectory
	case errors.Is(err, diskfs.ErrWriteProtected):
		return WriteProtected
	case errors.Is(err, diskfs.ErrMediaChanged):
		return WrongDiskForFile
	case errors.Is(err, diskfs.ErrNoMedium):
		return DiskNotReady
	case errors.Is(err, diskfs.ErrReadOnly):
		return ReadOnly
	case errors.Is(err, dosfs.ErrFileOpen):
		return FileOpen
	case errors.Is(err, diskfs.ErrNotEmpty), errors.Is(err, syscall.ENOTEMPTY):
		return DirectoryNotEmpty
	case errors.Is(err, fs.ErrNotExist):
		return NoFile
	case errors.Is(err, fs.ErrExist):
		return FileExists
	case errors.Is(err, fs.ErrPermission):
		return AccessViolation
	case errors.Is(err, diskfs.ErrDirectoryFull):
		return DirectoryFull
	case errors.Is(err, diskfs.ErrNoSpace), errors.Is(err, syscall.ENOSPC):
		return DiskFull
	case errors.Is(err, diskfs.ErrFileAllocation):
		return FileAllocationError
	case errors.Is(err, vbdos.ErrFCBDMATransfer):
		return TransferAbove64K
	case errors.Is(err, io.EOF):
		return EndOfFile
	case errors.Is(err, diskfs.ErrInvalidName):
		return InvalidFilename
	case errors.Is(err, diskfs.ErrInvalidPath):
		return InvalidPath
	case errors.Is(err, diskfs.ErrNotSupported):
		return InvalidDevice
	default:
		return DiskError
	}
}

func (s Status) ResultFlags() byte {
	code := byte(s)
	flags := code & (z80.FlagS | z80.Flag5 | z80.Flag3)
	if code == 0 {
		flags |= z80.FlagZ
	}
	if sn.OnesCount8(code)%2 == 0 {
		flags |= z80.FlagPV
	}
	return flags
}
