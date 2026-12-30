package msx

import "encoding/binary"

const (
	blockBufferedID         = 0xbd
	blockBufferedMaxSectors = 8
)

const (
	blockBufferedInfo byte = iota + 1
	blockBufferedRead
	blockBufferedWrite
	blockBufferedSync
)

// SetBlockBackend attaches the image sector interface with fresh bus state.
func (m *Machine) SetBlockBackend(backend BlockBackend) {
	m.blockBackend = backend
	if m.blockBuffered != nil {
		m.blockBuffered.Close()
		m.blockBuffered = nil
	}
	if backend != nil {
		m.blockBuffered = NewBufferedIO(func() BufferedChannel {
			return &bufferedDisk{backend: backend}
		})
	}
	if m.switchedDevice == blockBufferedID {
		m.switchedDevice = 0
	}
}

type bufferedDisk struct {
	backend BlockBackend
	unit    byte
	active  bool
}

func (*bufferedDisk) Close() {}

func (d *bufferedDisk) Request(m *Machine, op byte, args []byte, complete func(byte, []byte)) {
	d.active = false
	if len(args) == 0 {
		complete(BufferedInvalid, nil)
		return
	}
	unit := args[0]
	var lba uint32
	var count int
	switch op {
	case blockBufferedInfo, blockBufferedSync:
		if len(args) != 1 {
			complete(BufferedInvalid, nil)
			return
		}
	case blockBufferedRead, blockBufferedWrite:
		const parameters = 6
		if len(args) < parameters {
			complete(BufferedInvalid, nil)
			return
		}
		lba, count = binary.LittleEndian.Uint32(args[1:]), int(args[5])
		expected := parameters
		if op == blockBufferedWrite {
			expected += count * 512
		}
		if count == 0 || count > blockBufferedMaxSectors || len(args) != expected {
			complete(BufferedInvalid, nil)
			return
		}
	default:
		complete(BufferedUnsupported, nil)
		return
	}
	d.unit, d.active = unit, true
	var result byte
	var reply []byte
	m.QueueHostIO(func() {
		sectors, readOnly, status := d.backend.BlockInfo(unit)
		if status != BlockOK {
			result = bufferedBlockStatus(status)
			return
		}
		switch op {
		case blockBufferedInfo:
			reply = binary.LittleEndian.AppendUint32(nil, sectors)
			var flags byte
			if readOnly {
				flags = 1
			}
			if _, ok := d.backend.(interface{ BlockSync(byte) error }); ok {
				flags |= 2
			}
			reply = append(reply, flags, blockBufferedMaxSectors)
		case blockBufferedSync:
			syncer, ok := d.backend.(interface{ BlockSync(byte) error })
			if !ok {
				result = BufferedUnsupported
			} else if syncer.BlockSync(unit) != nil {
				result = BufferedIOError
			}
		default:
			if lba >= sectors || uint32(count) > sectors-lba {
				result = BufferedBounds
				return
			}
			write := op == blockBufferedWrite
			if write && readOnly {
				result = BufferedProtected
				return
			}
			// Byte zero counts sectors completed before a backend error.
			reply = []byte{0}
			if !write {
				reply = make([]byte, 1, 1+count*512)
			}
			for i := range count {
				var sector [512]byte
				if write {
					copy(sector[:], args[6+i*512:])
				}
				status = d.backend.BlockSector(unit, lba+uint32(i), &sector, write)
				if status != BlockOK {
					result = bufferedBlockStatus(status)
					break
				}
				reply[0]++
				if !write {
					reply = append(reply, sector[:]...)
				}
			}
		}
	}, func() { complete(result, reply) })
}

func bufferedBlockStatus(status BlockStatus) byte {
	switch status {
	case BlockOK:
		return BufferedOK
	case BlockAbsent:
		return BufferedUnavailable
	case BlockProtected:
		return BufferedProtected
	case BlockBounds:
		return BufferedBounds
	default:
		return BufferedIOError
	}
}

// Media commits are serialized with host I/O. Invalidate staged requests and
// unread responses for this unit. A response already being read is a snapshot.
func (m *Machine) CancelBlockTransferFor(unit byte) {
	if m.blockBuffered == nil {
		return
	}
	for _, t := range m.blockBuffered.channels {
		if t == nil {
			continue
		}
		d := t.channel.(*bufferedDisk)
		switch t.state {
		case bufferedInput:
			if len(t.buffer) <= bufferedHeader || t.buffer[bufferedHeader] == unit {
				t.reply(BufferedMediaChanged, nil)
			}
		case bufferedReady:
			if t.cursor == 0 && d.active && d.unit == unit {
				t.reply(BufferedMediaChanged, nil)
			}
		}
	}
}
