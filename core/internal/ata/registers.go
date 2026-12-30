// SPDX-License-Identifier: GPL-3.0-or-later
package ata

// ATA task-file register numbers are independent of the host's port addresses.
// Data is a word register and is accessed only through ReadData/WriteData.
const (
	ATAData byte = iota
	ATAErrorFeatures
	ATASectorCount
	ATASectorNumber
	ATACylinderLow
	ATACylinderHigh
	ATADeviceHead
	ATAStatusCommand
	ATAAlternateControl
)

func (ide *ATADevice) ReadRegister(reg byte) byte {
	switch reg {
	case ATAErrorFeatures:
		return ide.error
	case ATASectorCount:
		return ide.sectorCount
	case ATASectorNumber:
		return ide.sectorNumber
	case ATACylinderLow:
		return ide.cylinderLow
	case ATACylinderHigh:
		return ide.cylinderHigh
	case ATADeviceHead:
		return ide.deviceHead
	case ATAStatusCommand:
		ide.irq = false
		return ide.status
	case ATAAlternateControl:
		return ide.status
	default:
		return 0xff
	}
}

func (ide *ATADevice) WriteRegister(reg, value byte) {
	if ide.status&ideStatusBusy != 0 && reg != ATAAlternateControl {
		return
	}
	switch reg {
	case ATAErrorFeatures:
		ide.features = value
	case ATASectorCount:
		ide.sectorCount = value
	case ATASectorNumber:
		ide.sectorNumber = value
	case ATACylinderLow:
		ide.cylinderLow = value
	case ATACylinderHigh:
		ide.cylinderHigh = value
	case ATADeviceHead:
		ide.deviceHead = value
		ide.status = ide.idleStatus()
		ide.signalDataBoundary()
	case ATAStatusCommand:
		ide.issueCommand(value)
	case ATAAlternateControl:
		ide.writeDeviceControl(value)
	}
}
