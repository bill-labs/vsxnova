// SPDX-License-Identifier: GPL-3.0-or-later
// Package ata implements the ATA task file and PIO transfers.
// It derives from the ATA register implementation in internal/spectrum/ata.go at 88de01dd.
package ata

import (
	"fmt"
	"io"

	"go.one-one.info/vsxnova/internal/localize"
)

const (
	IDESectorSize = 512
	IDEDevices    = 2
	// IDEMaxSectors is the largest value ATA/ATAPI-6 permits in IDENTIFY
	// DEVICE words 60-61 for 28-bit commands.
	IDEMaxSectors  = 1<<28 - 1
	ideMaxMultiple = 128
)

const (
	ideStatusError        = 0x01
	ideStatusDRQ          = 0x08
	ideStatusSeekComplete = 0x10
	ideStatusDeviceFault  = 0x20
	ideStatusReady        = 0x40
	ideStatusBusy         = 0x80

	ideErrorAbort      = 0x04
	ideErrorIDNotFound = 0x10
	ideErrorUncorrect  = 0x40
)

const (
	ideCommandReadSectors         = 0x20
	ideCommandReadSectorsNoRetry  = 0x21
	ideCommandWriteSectors        = 0x30
	ideCommandWriteSectorsNoRetry = 0x31
	ideCommandReadVerify          = 0x40
	ideCommandReadVerifyNoRetry   = 0x41
	ideCommandExecuteDiagnostic   = 0x90
	ideCommandInitParameters      = 0x91
	ideCommandReadMultiple        = 0xc4
	ideCommandWriteMultiple       = 0xc5
	ideCommandSetMultiple         = 0xc6
	ideCommandStandbyImmediate    = 0xe0
	ideCommandIdleImmediate       = 0xe1
	ideCommandStandby             = 0xe2
	ideCommandIdle                = 0xe3
	ideCommandCheckPower          = 0xe5
	ideCommandSleep               = 0xe6
	ideCommandFlushCache          = 0xe7
	ideCommandIdentify            = 0xec
	ideCommandSetFeatures         = 0xef
	ideCommandReadNativeMax       = 0xf8
)

type ideMedium struct {
	device    Medium
	sectors   uint32
	writable  bool
	model     [40]byte
	serial    [20]byte
	firmware  [8]byte
	heads     byte
	spt       byte
	multiple  byte
	cylinders uint16
}

func (m *ideMedium) present() bool { return m != nil && m.device != nil }

type ideTransfer byte

const (
	ideTransferNone ideTransfer = iota
	ideTransferIdentify
	ideTransferRead
	ideTransferWrite
)

// ATADevice is the port-independent two-position ATA task file.
// Board decoders and byte latches belong to the bus adapter.
type ATADevice struct {
	irq   bool
	media [IDEDevices]ideMedium

	error, features                       byte
	sectorCount, sectorNumber             byte
	cylinderLow, cylinderHigh, deviceHead byte
	status, command, deviceControl        byte

	transfer     ideTransfer
	activeDevice byte
	remaining    uint16
	activeLBA    uint32
	data         [IDESectorSize]byte
	dataPosition int
	dataLength   int

	// A protocol boundary invalidates an unfinished byte-adapter transaction.
	// This is an event serial, not a second copy of task-file/transfer state.
	dataGeneration uint64
	ioGeneration   uint64
	queueIO        func(work, complete func())
}

func NewATADevice() *ATADevice {
	ide := &ATADevice{}
	ide.resetTaskFile()
	return ide
}

// IRQ is the ATA connector's INTRQ pin after device-control nIEN masking.
func (ide *ATADevice) IRQ() bool { return ide.irq && ide.deviceControl&2 == 0 }

func (ide *ATADevice) selected() int { return int(ide.deviceHead>>4) & 1 }

func (ide *ATADevice) selectedMedium() *ideMedium { return &ide.media[ide.selected()] }

func (ide *ATADevice) idleStatus() byte {
	if !ide.selectedMedium().present() {
		return 0
	}
	return ideStatusReady | ideStatusSeekComplete
}

func (ide *ATADevice) setSignature() {
	ide.sectorCount = 1
	ide.sectorNumber = 1
	ide.cylinderLow = 0
	ide.cylinderHigh = 0
}

func (ide *ATADevice) resetTaskFile() {
	ide.ioGeneration++
	ide.irq = false
	selected := ide.deviceHead & 0x10
	ide.error = 1
	ide.features = 0
	ide.deviceHead = 0xa0 | selected
	ide.setSignature()
	ide.status = ide.idleStatus()
	ide.command = 0
	ide.transfer = ideTransferNone
	ide.remaining = 0
	ide.dataPosition = 0
	ide.dataLength = 0
	ide.signalDataBoundary()
}

// Reset performs the hardware-reset defaults without detaching media.
func (ide *ATADevice) Reset() {
	ide.deviceControl = 0
	for index := range ide.media {
		ide.media[index].multiple = 0
	}
	ide.resetTaskFile()
}

func (ide *ATADevice) signalDataBoundary() { ide.dataGeneration++ }

// DataGeneration identifies the current PIO phase for a byte-wide adapter.
func (ide *ATADevice) DataGeneration() uint64 { return ide.dataGeneration }

// SetIOQueue connects the board's host scheduler. Only complete may access
// device state. Without a queue, bus-level tests complete media I/O inline.
func (ide *ATADevice) SetIOQueue(queue func(work, complete func())) { ide.queueIO = queue }

func (ide *ATADevice) mediaIO(work, complete func()) {
	ide.status = ideStatusBusy
	generation := ide.ioGeneration
	if ide.queueIO == nil {
		work()
		complete()
		return
	}
	ide.queueIO(work, func() {
		if generation == ide.ioGeneration {
			complete()
		}
	})
}

type Medium interface {
	io.ReaderAt
	io.WriterAt
}

func paddedASCII(dst []byte, text string) {
	for index := range dst {
		dst[index] = ' '
	}
	copy(dst, text)
}

func ideGeometry(sectors uint32) (cylinders uint16, heads, spt byte) {
	heads, spt = 16, 63
	c := (uint64(sectors) + uint64(heads)*uint64(spt) - 1) / (uint64(heads) * uint64(spt))
	if c == 0 {
		c = 1
	}
	if c > 0xffff {
		c = 0xffff
	}
	return uint16(c), heads, spt
}

// Attach borrows a raw 512-byte-sector medium. The bus owner retains its
// lifetime and calls Eject before reusing the position.
func (ide *ATADevice) Attach(index int, device Medium, size int64, writable bool, name string) error {
	if index < 0 || index >= IDEDevices {
		return localize.Errorf("invalid IDE device %d", index)
	}
	if device == nil {
		return localize.Errorf("nil IDE device")
	}
	if size <= 0 || size%IDESectorSize != 0 || size/IDESectorSize > IDEMaxSectors {
		return localize.Errorf("IDE image size %d is not a positive LBA28 medium", size)
	}
	sectors := uint32(size / IDESectorSize)
	medium := ideMedium{device: device, sectors: sectors, writable: writable}
	medium.cylinders, medium.heads, medium.spt = ideGeometry(sectors)
	paddedASCII(medium.model[:], "VSXNova "+name)
	paddedASCII(medium.serial[:], fmt.Sprintf("VSXNOVA%d", index+1))
	paddedASCII(medium.firmware[:], "0.1")
	ide.media[index] = medium
	if ide.selected() == index {
		ide.resetTaskFile()
	}
	return nil
}

func (ide *ATADevice) Eject(index int) {
	ide.media[index] = ideMedium{}
	if ide.selected() == index {
		ide.resetTaskFile()
	}
}

func (ide *ATADevice) ReadData() uint16 {
	if ide.status&ideStatusDRQ == 0 || ide.transfer == ideTransferWrite || ide.dataPosition >= ide.dataLength {
		return 0xffff
	}
	word := uint16(ide.data[ide.dataPosition])
	if ide.dataPosition+1 < ide.dataLength {
		word |= uint16(ide.data[ide.dataPosition+1]) << 8
	}
	ide.dataPosition += 2
	if ide.dataPosition >= ide.dataLength {
		ide.dataPosition = ide.dataLength
		ide.finishReadBuffer()
	}
	return word
}

func (ide *ATADevice) WriteData(word uint16) {
	if ide.status&ideStatusDRQ == 0 || ide.transfer != ideTransferWrite || ide.dataPosition+2 > ide.dataLength {
		return
	}
	ide.data[ide.dataPosition] = byte(word)
	ide.data[ide.dataPosition+1] = byte(word >> 8)
	ide.dataPosition += 2
	if ide.dataPosition == ide.dataLength {
		ide.finishWriteBuffer()
	}
}

func (ide *ATADevice) finishReadBuffer() {
	switch ide.transfer {
	case ideTransferIdentify:
		ide.finishCommand()
	default:
		ide.completeSector()
		if ide.remaining != 0 {
			ide.loadReadSector()
		}
	}
}

func (ide *ATADevice) finishWriteBuffer() {
	device := ide.media[ide.activeDevice].device
	offset := int64(ide.activeLBA) * IDESectorSize
	data := ide.data
	var ok bool
	ide.mediaIO(func() {
		n, err := device.WriteAt(data[:], offset)
		ok = err == nil && n == len(data)
	}, func() {
		if !ok {
			ide.fail(ideErrorUncorrect, true)
			return
		}
		ide.completeSector()
		ide.irq = true // Each completed PIO-out block, including the final one.
		if ide.remaining != 0 {
			ide.dataPosition = 0
			ide.status = ideStatusReady | ideStatusSeekComplete | ideStatusDRQ
		}
	})
}

func (ide *ATADevice) completeSector() {
	if ide.remaining != 0 {
		ide.remaining--
	}
	ide.sectorCount = byte(ide.remaining)
	ide.activeLBA++
	ide.setTaskAddress(ide.activeLBA)
	if ide.remaining == 0 {
		ide.finishCommand()
	}
}

func (ide *ATADevice) finishCommand() {
	// PIO-in completion does not generate a second interrupt: the interrupt
	// accompanied the block becoming available, before the host read it.
	if ide.transfer != ideTransferRead && ide.transfer != ideTransferIdentify {
		ide.irq = true
	}
	ide.transfer = ideTransferNone
	ide.dataPosition = 0
	ide.dataLength = 0
	ide.status = ideStatusReady | ideStatusSeekComplete
	ide.signalDataBoundary()
}

func (ide *ATADevice) fail(code byte, deviceFault bool) {
	ide.irq = true
	ide.error = code
	ide.transfer = ideTransferNone
	ide.remaining = 0
	ide.dataPosition = 0
	ide.dataLength = 0
	ide.status = ideStatusReady | ideStatusSeekComplete | ideStatusError
	if deviceFault {
		ide.status |= ideStatusDeviceFault
	}
	ide.signalDataBoundary()
}

func (ide *ATADevice) commandCount() uint16 {
	if ide.sectorCount == 0 {
		return 256
	}
	return uint16(ide.sectorCount)
}

func (ide *ATADevice) taskLBA(medium *ideMedium) (uint32, bool) {
	if ide.deviceHead&0x40 != 0 {
		return uint32(ide.sectorNumber) |
			uint32(ide.cylinderLow)<<8 |
			uint32(ide.cylinderHigh)<<16 |
			uint32(ide.deviceHead&0x0f)<<24, true
	}
	if ide.sectorNumber == 0 || ide.sectorNumber > medium.spt || ide.deviceHead&0x0f >= medium.heads {
		return 0, false
	}
	cylinder := uint32(ide.cylinderLow) | uint32(ide.cylinderHigh)<<8
	if cylinder >= uint32(medium.cylinders) {
		return 0, false
	}
	return (cylinder*uint32(medium.heads)+uint32(ide.deviceHead&0x0f))*uint32(medium.spt) + uint32(ide.sectorNumber-1), true
}

func (ide *ATADevice) setTaskAddress(lba uint32) {
	medium := &ide.media[ide.activeDevice]
	if ide.deviceHead&0x40 != 0 {
		ide.sectorNumber = byte(lba)
		ide.cylinderLow = byte(lba >> 8)
		ide.cylinderHigh = byte(lba >> 16)
		ide.deviceHead = ide.deviceHead&0xf0 | byte(lba>>24)&0x0f
		return
	}
	track := uint32(medium.heads) * uint32(medium.spt)
	cylinder := lba / track
	rest := lba % track
	head := rest / uint32(medium.spt)
	sector := rest%uint32(medium.spt) + 1
	ide.sectorNumber = byte(sector)
	ide.cylinderLow = byte(cylinder)
	ide.cylinderHigh = byte(cylinder >> 8)
	ide.deviceHead = ide.deviceHead&0xf0 | byte(head)&0x0f
}

func (ide *ATADevice) beginTransfer(kind ideTransfer) bool {
	medium := ide.selectedMedium()
	if !medium.present() {
		ide.status = 0
		ide.error = ideErrorAbort
		return false
	}
	if kind == ideTransferWrite && !medium.writable {
		// On PIO-out commands bit 6 reports write protection.
		ide.fail(ideErrorUncorrect, false)
		return false
	}
	lba, ok := ide.taskLBA(medium)
	count := ide.commandCount()
	if !ok || uint64(lba)+uint64(count) > uint64(medium.sectors) {
		ide.fail(ideErrorIDNotFound, false)
		return false
	}
	ide.activeDevice = byte(ide.selected())
	ide.activeLBA = lba
	ide.remaining = count
	ide.transfer = kind
	ide.dataPosition = 0
	ide.dataLength = IDESectorSize
	ide.error = 0
	ide.status = ideStatusReady | ideStatusSeekComplete | ideStatusDRQ
	return true
}

func (ide *ATADevice) loadReadSector() {
	device := ide.media[ide.activeDevice].device
	offset := int64(ide.activeLBA) * IDESectorSize
	var data [IDESectorSize]byte
	var ok bool
	ide.mediaIO(func() {
		n, err := device.ReadAt(data[:], offset)
		ok = err == nil && n == len(data)
	}, func() {
		if !ok {
			ide.fail(ideErrorUncorrect, false)
			return
		}
		ide.data = data
		ide.dataPosition = 0
		ide.dataLength = IDESectorSize
		ide.status = ideStatusReady | ideStatusSeekComplete | ideStatusDRQ
		ide.irq = true
	})
}

func (ide *ATADevice) verifySectors() {
	if !ide.beginTransfer(ideTransferRead) {
		return
	}
	device := ide.media[ide.activeDevice].device
	offset := int64(ide.activeLBA) * IDESectorSize
	count := ide.remaining
	var verified uint16
	ide.mediaIO(func() {
		var data [IDESectorSize]byte
		for verified < count {
			n, err := device.ReadAt(data[:], offset+int64(verified)*IDESectorSize)
			if err != nil || n != len(data) {
				return
			}
			verified++
		}
	}, func() {
		for range verified {
			ide.completeSector()
		}
		if verified != count {
			ide.fail(ideErrorUncorrect, false)
			return
		}
		ide.irq = true
	})
}

func putIDEWord(buffer []byte, index int, value uint16) {
	buffer[index*2] = byte(value)
	buffer[index*2+1] = byte(value >> 8)
}

func putIDEString(buffer []byte, firstWord int, value []byte) {
	for index := 0; index+1 < len(value); index += 2 {
		buffer[firstWord*2+index] = value[index+1]
		buffer[firstWord*2+index+1] = value[index]
	}
}

func (ide *ATADevice) identify() {
	medium := ide.selectedMedium()
	if !medium.present() {
		ide.status = 0
		ide.error = ideErrorAbort
		return
	}
	clear(ide.data[:])
	putIDEWord(ide.data[:], 0, 0x0040)
	putIDEWord(ide.data[:], 1, medium.cylinders)
	putIDEWord(ide.data[:], 3, uint16(medium.heads))
	putIDEWord(ide.data[:], 6, uint16(medium.spt))
	putIDEString(ide.data[:], 10, medium.serial[:])
	putIDEString(ide.data[:], 23, medium.firmware[:])
	putIDEString(ide.data[:], 27, medium.model[:])
	putIDEWord(ide.data[:], 47, 0x8000|ideMaxMultiple)
	putIDEWord(ide.data[:], 49, 1<<9)
	putIDEWord(ide.data[:], 53, 0x0001)
	putIDEWord(ide.data[:], 54, medium.cylinders)
	putIDEWord(ide.data[:], 55, uint16(medium.heads))
	putIDEWord(ide.data[:], 56, uint16(medium.spt))
	current := uint32(medium.cylinders) * uint32(medium.heads) * uint32(medium.spt)
	if current > medium.sectors {
		current = medium.sectors
	}
	putIDEWord(ide.data[:], 57, uint16(current))
	putIDEWord(ide.data[:], 58, uint16(current>>16))
	if medium.multiple != 0 {
		putIDEWord(ide.data[:], 59, 0x0100|uint16(medium.multiple))
	}
	putIDEWord(ide.data[:], 60, uint16(medium.sectors))
	putIDEWord(ide.data[:], 61, uint16(medium.sectors>>16))
	putIDEWord(ide.data[:], 80, 1<<6)
	putIDEWord(ide.data[:], 82, 1<<3)
	putIDEWord(ide.data[:], 83, 1<<14|1<<12)
	putIDEWord(ide.data[:], 84, 1<<14)
	putIDEWord(ide.data[:], 85, 1<<3)
	putIDEWord(ide.data[:], 86, 1<<14|1<<12)
	putIDEWord(ide.data[:], 87, 1<<14)
	ide.transfer = ideTransferIdentify
	ide.activeDevice = byte(ide.selected())
	ide.remaining = 0
	ide.dataPosition = 0
	ide.dataLength = IDESectorSize
	ide.error = 0
	ide.status = ideStatusReady | ideStatusSeekComplete | ideStatusDRQ
	ide.irq = true
}

func (ide *ATADevice) issueCommand(command byte) {
	ide.irq = false
	ide.command = command
	// A new command abandons an unfinished PIO phase. In particular, its
	// completion interrupt must not inherit a previous PIO-in transfer kind.
	ide.transfer = ideTransferNone
	ide.remaining = 0
	ide.dataPosition = 0
	ide.dataLength = 0
	ide.signalDataBoundary()
	if !ide.selectedMedium().present() {
		ide.status = 0
		ide.error = ideErrorAbort
		ide.transfer = ideTransferNone
		return
	}
	ide.error = 0
	switch command {
	case ideCommandIdentify:
		ide.identify()
	case ideCommandReadSectors, ideCommandReadSectorsNoRetry:
		if ide.beginTransfer(ideTransferRead) {
			ide.loadReadSector()
		}
	case ideCommandWriteSectors, ideCommandWriteSectorsNoRetry:
		ide.beginTransfer(ideTransferWrite)
	case ideCommandReadMultiple:
		if ide.selectedMedium().multiple == 0 {
			ide.fail(ideErrorAbort, false)
		} else if ide.beginTransfer(ideTransferRead) {
			ide.loadReadSector()
		}
	case ideCommandWriteMultiple:
		if ide.selectedMedium().multiple == 0 {
			ide.fail(ideErrorAbort, false)
		} else {
			ide.beginTransfer(ideTransferWrite)
		}
	case ideCommandReadVerify, ideCommandReadVerifyNoRetry:
		ide.verifySectors()
	case ideCommandExecuteDiagnostic:
		ide.resetTaskFile()
		ide.irq = true
	case ideCommandInitParameters:
		medium := ide.selectedMedium()
		if ide.sectorCount == 0 {
			ide.fail(ideErrorAbort, false)
			break
		}
		medium.spt = ide.sectorCount
		medium.heads = (ide.deviceHead & 0x0f) + 1
		track := uint64(medium.heads) * uint64(medium.spt)
		cylinders := (uint64(medium.sectors) + track - 1) / track
		if cylinders > 0xffff {
			cylinders = 0xffff
		}
		medium.cylinders = uint16(cylinders)
		ide.finishCommand()
	case ideCommandSetMultiple:
		medium := ide.selectedMedium()
		if ide.sectorCount == 0 {
			medium.multiple = 0
			ide.finishCommand()
		} else if ide.sectorCount > ideMaxMultiple || ide.sectorCount&(ide.sectorCount-1) != 0 {
			ide.fail(ideErrorAbort, false)
		} else {
			medium.multiple = ide.sectorCount
			ide.finishCommand()
		}
	case ideCommandFlushCache:
		if syncer, ok := ide.selectedMedium().device.(interface{ Sync() error }); ok {
			var err error
			ide.mediaIO(func() { err = syncer.Sync() }, func() {
				if err != nil {
					ide.fail(ideErrorUncorrect, true)
					return
				}
				ide.finishCommand()
			})
		} else {
			ide.finishCommand()
		}
	case ideCommandSetFeatures,
		ideCommandStandbyImmediate, 0x94,
		ideCommandIdleImmediate, 0x95,
		ideCommandStandby, 0x96,
		ideCommandIdle, 0x97,
		ideCommandSleep, 0x99:
		ide.finishCommand()
	case ideCommandCheckPower, 0x98:
		ide.sectorCount = 0xff
		ide.finishCommand()
	case ideCommandReadNativeMax:
		medium := ide.selectedMedium()
		ide.activeDevice = byte(ide.selected())
		ide.setTaskAddress(medium.sectors - 1)
		ide.finishCommand()
	default:
		if command&0xf0 == 0x10 || command&0xf0 == 0x70 {
			ide.finishCommand()
		} else {
			ide.fail(ideErrorAbort, false)
		}
	}
}

func (ide *ATADevice) writeDeviceControl(value byte) {
	oldReset := ide.deviceControl&0x04 != 0
	newReset := value&0x04 != 0
	ide.deviceControl = value
	if !oldReset && newReset {
		ide.ioGeneration++
		ide.irq = false
		ide.transfer = ideTransferNone
		ide.status = ideStatusBusy
		ide.signalDataBoundary()
	} else if oldReset && !newReset {
		ide.resetTaskFile()
	}
}
