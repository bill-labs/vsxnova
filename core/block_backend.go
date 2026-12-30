package msx

// BlockStatus is the result of an image-backend operation.
type BlockStatus byte

const (
	BlockOK BlockStatus = iota
	BlockAbsent
	BlockProtected
	BlockBounds
	BlockIOError
)

// BlockBackend is borrowed by the machine. Media I/O is serialized by the
// machine's host queue. Sector buffers are independent of guest RAM mappings.
type BlockBackend interface {
	BlockInfo(unit byte) (sectors uint32, readOnly bool, status BlockStatus)
	BlockSector(unit byte, sector uint32, data *[512]byte, write bool) BlockStatus
}
