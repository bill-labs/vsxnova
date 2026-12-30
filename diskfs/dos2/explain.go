package dos2

import (
	"fmt"

	"go.one-one.info/emulation/diskfs"
)

// English diagnostics for the DOS2 and command interpreter statuses.
var errorMessages = map[byte]string{
	byte(NoRAM): "Insufficient memory", byte(InvalidDrive): "Invalid drive",
	byte(InvalidFilename): "Invalid filename", byte(NoFile): "File not found",
	byte(ReadOnly): "Read-only file", byte(InvalidAttributes): "Invalid attributes",
	byte(SystemExists): "System file exists", byte(DirectoryExists): "Directory exists",
	byte(FileExists): "File exists", byte(FileOpen): "File is open",
	byte(EndOfFile): "End of file", byte(FileAllocationError): "File allocation error", byte(AccessViolation): "Access denied",
	byte(TransferAbove64K): "Cannot transfer above 64K",
	byte(InvalidProcess):   "Invalid process", byte(NoHandles): "No free file handles",
	byte(InvalidHandle): "Invalid file handle", byte(NotOpen): "File is not open",
	byte(InvalidDevice): "Invalid device operation", byte(InvalidEnvironment): "Invalid environment name",
	byte(EnvironmentTooLong): "Environment string too long", byte(InvalidSubfunction): "Invalid subfunction",
	byte(InvalidDate): "Invalid date", byte(InvalidTime): "Invalid time",
	byte(NoDirectory): "Directory not found", byte(DiskFull): "Disk full", byte(DirectoryFull): "Directory full",
	byte(DirectoryNotEmpty): "Directory not empty", byte(InvalidPath): "Invalid path",
	byte(PathTooLong): "Path too long", byte(DuplicateFilename): "Duplicate filename",
	byte(InvalidMove): "Invalid move", byte(DotOperation): "Invalid operation on . or ..",
	byte(DeadHandle): "File handle is dead", byte(CannotFormat): "Cannot format disk",
	byte(SectorNotFound): "Sector not found", byte(WriteProtected): "Disk is write protected", byte(NotDOSDisk): "Not a DOS disk",
	byte(DiskWriteError): "Disk write error", byte(GeneralDiskError): "Disk error",
	byte(DiskNotReady): "Disk not ready", byte(WrongDisk): "Wrong disk",
	byte(WrongDiskForFile): "Wrong disk for file",
	byte(DiskError):        "Disk operation aborted", byte(ControlC): "Interrupted by Ctrl-C",
	byte(InputError): "Standard input failed", byte(OutputError): "Standard output failed",
	byte(BadCommand): "Unrecognized command",
}

// Description returns the text for a recognized system status. Programs can
// choose their own exit codes, so an unrecognized code has no description.
func (s Status) Description() string { return errorMessages[byte(s)] }

// ExplainError implements the buffer core of 66h. A caller must provide the
// documented 64 bytes; only the actual ASCIIZ message is written. The boolean
// is the native B=0 versus B unchanged distinction. Messages are ASCII.
func ExplainError(code byte, buffer []byte) (int, bool, error) {
	if len(buffer) < 64 {
		return 0, false, diskfs.ErrInvalidArgument
	}
	message := Status(code).Description()
	known := message != ""
	if !known {
		kind := "System"
		if code < 0x40 {
			kind = "User"
		}
		message = fmt.Sprintf("%s error %d", kind, code)
	}
	n := copy(buffer, message)
	buffer[n] = 0
	return n + 1, known, nil
}
