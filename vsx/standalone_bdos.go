package vsx

import (
	"go.one-one.info/emulation/diskfs/vbdos"
	"go.one-one.info/emulation/rtctime"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
)

func (d *dosSession) result(value uint16) msx.TrapDisposition {
	c := &d.service.machine.CPU
	if d.dos2 != nil {
		d.dos2.error = 0
	}
	c.A, c.L, c.B, c.H = byte(value), byte(value), byte(value>>8), byte(value>>8)
	return msx.TrapReturn
}

func (d *dosSession) bdos(fn byte) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	if d.cpm != nil {
		if result, handled := d.cpmBDOS(fn); handled {
			return result
		}
	}
	if d.dos2 != nil {
		if d.dos2.diskFrame != nil && !diskHandlerAllows(fn) {
			return d.dos2Result(dos2.InvalidSubfunction)
		}
		switch {
		case fn >= 1 && fn <= 0x0b || fn == 0x72:
			return d.dos2Character(fn)
		case fn >= 0x2f || fn == 0 || fn == 0x0d || fn == 0x1b:
			return d.dos2Call(fn)
		}
	}
	switch fn {
	case 0:
		if d.basic == nil && d.comExit == nil {
			return d.result(0xff)
		}
		return d.warmBoot(0)
	case 1, 7, 8:
		return d.dos1CharacterRead(fn != 7, func(value byte) msx.TrapDisposition {
			if fn == 1 {
				return d.Output([]byte{value}, func() msx.TrapDisposition { return d.result(uint16(value)) })
			}
			return d.result(uint16(value))
		})
	case 2:
		value := c.E
		return d.dos1ConsoleStatus(func(bool) msx.TrapDisposition {
			return d.Output([]byte{value}, func() msx.TrapDisposition { return d.result(0) })
		})
	case 6:
		value := c.E
		if value == 0xff {
			return d.bios(0, 0x009c, func() msx.TrapDisposition { // CHSNS
				if m.BIOSKeyboardEmpty() {
					return d.result(0)
				}
				return d.dos1CharacterRead(false, func(key byte) msx.TrapDisposition { return d.result(uint16(key)) })
			})
		}
		return d.Output([]byte{value}, func() msx.TrapDisposition { return d.result(0) })
	case 3:
		return d.result(0x1a) // EOF from disconnected AUX
	case 4, 5:
		return d.result(0)
	case 9:
		address, limit := int(c.DE()), d.memoryLimit()
		if address >= limit {
			return d.result(0xff)
		}
		var data []byte
		for at := address; at < limit && d.valid(uint16(at), 1); at++ {
			b := d.LoadByte(uint16(at))
			if b == '$' {
				return d.Output(data, func() msx.TrapDisposition { return d.result('$') })
			}
			data = append(data, b)
		}
		return d.result(0xff)
	case 0x0a:
		return d.dos1BufferedInput(c.DE())
	case 0x0b:
		return d.dos1ConsoleStatus(func(ready bool) msx.TrapDisposition {
			if ready {
				return d.result(0xff)
			}
			return d.result(0)
		})
	case 0x0c:
		return d.result(0x22)
	case 0x0d:
		return m.AwaitHostIO(d.fcbEngine().ResetAll, func() msx.TrapDisposition {
			d.dma = 0x80
			if d.files.Available(0) {
				d.SetDrive(0)
			}
			return d.result(0)
		})
	case 0x0e:
		available := d.DriveFiles().Available(int(c.E))
		if available {
			d.SetDrive(c.E)
		}
		out := d.result(uint16(d.files.Drives()))
		if !available && d.dos2 != nil {
			d.dos2.error = dos2.InvalidDrive
		}
		return out
	case 0x18:
		var drives uint16
		for i := range d.DriveFiles().Drives() {
			if d.DriveFiles().Available(i) {
				drives |= 1 << i
			}
		}
		return d.result(drives)
	case 0x19:
		return d.result(uint16(d.drive))
	case 0x1a:
		d.dma = c.DE()
		return d.result(0)
	case 0x1b:
		return d.dos1Allocation()
	case 0x1c, 0x1d, 0x1e, 0x1f, 0x20, 0x25, 0x29:
		return d.result(0)
	case 0x2a, 0x2b, 0x2c, 0x2d:
		return d.dateTime(fn)
	case 0x2e:
		d.setVerify(c.E)
		if d.dos2 != nil {
			return d.dos2Result(0)
		}
		return d.result(0)
	case 0x2f, 0x30:
		return d.transferVolumeSectors(fn)
	case 0x6f: // DOS2 discovery reports a DOS1 kernel
		return d.result(0)
	case 0x0f, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x21, 0x22, 0x23, 0x24, 0x26, 0x27, 0x28:
		return d.fileCall(fn)
	default:
		return d.result(0xff)
	}
}

func (d *dosSession) SetDrive(drive byte) {
	d.drive = drive
	if d.active && d.dos2Mode {
		m := d.service.machine.Memory
		d.ram(0).Write(m, 4, drive)
		d.ram(3).Write(m, dos2CurrentDrive, drive+1)
	} else if d.active && d.cpmMode {
		d.ram(0).Write(d.service.machine.Memory, 4, d.cpmUser<<4|drive)
	} else if d.active || d.basic != nil || d.dos2 != nil {
		d.service.machine.Write(4, drive)
	}
}

func (d *dosSession) fileCall(fn byte) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	request := fcbRequest{fn, c.DE(), c.HL()}
	if fn != 0x12 && !d.valid(request.address, 37) {
		return d.result(0xff)
	}
	var size int
	switch fn {
	case 0x11, 0x12:
		size = 33
	case 0x14, 0x15, 0x21, 0x22, 0x28:
		size = 128
	case 0x26:
		size = request.writeSize(d)
	}
	if size != 0 && !d.valid(d.dma, size) {
		if fn == 0x26 {
			c.A, c.B, c.H, c.L = 1, 0, 0, 0
			if d.dos2 != nil {
				d.dos2.error = dos2.TransferAbove64K
				c.F = dos2.Status(1).ResultFlags()
			}
			return msx.TrapReturn
		}
		return d.result(0xff)
	}
	if d.dos2 != nil {
		return d.dos2FCBCall(request)
	}
	engine := d.fcbEngine()
	// Standalone DOS1 follows Nextor's zero padding. Keep the original
	// DOS1 CALL 5 convention for a shell on top of the native Disk ROM.
	preserveTail := d.active && !d.service.standaloneROM
	memory := d.fcbMemory()
	if !d.active && !d.service.standaloneROM && d.service.engine != nil {
		memory = nativeFCBMemory(m)
	}
	return request.run(m, memory, func(guest vbdos.Guest) vbdos.FCBResult {
		return engine.CallDOS1(guest, fn, request.address, request.count, preserveTail)
	}, func(fcb vbdos.FCBResult) msx.TrapDisposition {
		result := d.result(uint16(fcb.Status))
		if fn == 0x26 || fn == 0x27 {
			c.H, c.L = byte(fcb.Records>>8), byte(fcb.Records)
		}
		return result
	})
}

func (d *dosSession) fcbEngine() *vbdos.Engine {
	if !d.active && d.service.engine != nil {
		return d.service.engine
	}
	return d.engine
}

func (d *dosSession) dateTime(fn byte) msx.TrapDisposition {
	m := d.service.machine
	c := &m.CPU
	now, err := m.RTC.CivilTime()
	if err != nil {
		return d.result(0xff)
	}
	switch fn {
	case 0x2a:
		c.H, c.L = byte(now.Date.Year()>>8), byte(now.Date.Year())
		c.D, c.E = now.Date.Month(), now.Date.Day()
		c.A = byte((now.Weekday() + 1) % 7)
		return msx.TrapReturn
	case 0x2c:
		c.H, c.L, c.D, c.E = now.Hours, now.Minutes, now.Seconds, 0
		return msx.TrapReturn
	case 0x2b:
		now, err = rtctime.WithDate(now, int64(c.HL()), c.D, c.E)
	case 0x2d:
		now.Hours, now.Minutes, now.Seconds, now.Dus = c.H, c.L, c.D, 0
	}
	if err != nil || m.RTC.SetCivilTime(now) != nil {
		return d.result(0xff)
	}
	return d.result(0)
}
