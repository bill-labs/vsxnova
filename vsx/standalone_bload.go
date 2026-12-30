package vsx

import (
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/vsxnova/vsx/bload"
)

func (d *dosSession) LoadBinary(name string, image bload.Image, run bool, done func(ProgramExit, error) msx.TrapDisposition) msx.TrapDisposition {
	// Unlike BASIC, DOS owns page zero and the upper TPA stack. Validate
	// the entire relocated payload before writing any guest bytes.
	limit := int(d.comStackTop()) - dosCOMStackReserve
	if image.Start < comStart || int(image.Start)+len(image.Data) > limit || !d.valid(image.Start, len(image.Data)) {
		return done(ProgramExit{Status: 1}, localize.Errorf("destination %04X does not fit in the DOS program area", image.Start))
	}
	if run {
		// The header can designate code already in RAM, or zero for warm boot.
		if image.Entry != 0 && (image.Entry < comStart || int(image.Entry) >= limit || !d.valid(image.Entry, 1)) {
			return done(ProgramExit{Status: 1}, localize.Errorf("entry %04X is outside the DOS program area", image.Entry))
		}
		return d.openTransient(name, nil, func(_ []byte, err error) msx.TrapDisposition {
			if err != nil {
				return done(ProgramExit{Status: 1}, err)
			}
			return d.loadBinary(image, true, done)
		})
	}
	return d.loadBinary(image, false, done)
}

func (d *dosSession) loadBinary(image bload.Image, run bool, done func(ProgramExit, error) msx.TrapDisposition) msx.TrapDisposition {
	m := d.service.machine
	if run {
		d.startTransient(image.Entry, func(result ProgramExit) msx.TrapDisposition {
			m.Write(basicBinaryOption, 0)
			return done(result, nil)
		})
		m.ReleaseInput()
		m.CPU.A = 0
		setBasicFilePair(&m.CPU.H, &m.CPU.L, image.Entry)
		m.Write(basicBinaryOption, 'R')
	} else {
		m.Write(basicBinaryOption, 0)
	}
	writeWord(m, 0xf87d, image.End) // ENDADR
	writeWord(m, basicBinaryEntry, image.Entry)
	m.Memory.WriteBlock(image.Start, image.Data)
	if run {
		return msx.TrapContinue
	}
	return done(ProgramExit{}, nil)
}

const (
	binaryScreenMode  = 0xfcaf // SCRMOD
	binaryActivePage  = 0xfaf6 // ACPAGE
	binaryDisplayPage = 0xfaf5 // DPPAGE
)

func (d *dosSession) ViewBinary(image bload.Image, screen, page int, palette bool, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	m := d.service.machine
	extended := m.Memory.BIOSGeneration() != 0
	changeMode := screen >= 0
	oldScreen := m.Read(binaryScreenMode)
	oldPage, oldDisplay := m.Read(binaryActivePage), m.Read(binaryDisplayPage)
	if !changeMode {
		screen = int(oldScreen)
	}
	if screen > 8 || (!extended && screen > 3) {
		return done(localize.Errorf("SCREEN %d is unavailable for VRAM viewing on this machine", screen))
	}
	if page < 0 {
		page = 0
		if !changeMode {
			page = int(oldPage)
		}
	}
	lastPage := 0
	switch screen {
	case 5, 6:
		lastPage = 3
	case 7, 8:
		lastPage = 1
	}
	if page > lastPage {
		return done(localize.Errorf("SCREEN %d supports pages 0 through %d", screen, lastPage))
	}
	if palette && screen < 5 {
		return done(localize.Errorf("--palette requires SCREEN 5 through 8"))
	}

	columns, raster := d.Columns(), m.Screen9Active()
	var colors [3]byte
	m.Memory.ReadBlock(0xf3e9, colors[:])
	restore := func() msx.TrapDisposition {
		m.Memory.WriteBlock(0xf3e9, colors[:])
		return d.Mode(columns, raster, func(err error) msx.TrapDisposition {
			m.Write(binaryActivePage, oldPage)
			m.Write(binaryDisplayPage, oldDisplay)
			if err != nil || !palette {
				return done(err)
			}
			m.CPU.IX = 0x0141 // SUB-ROM INIPLT
			return d.bios(0, 0x015f, func() msx.TrapDisposition { return done(nil) })
		})
	}
	view := func() msx.TrapDisposition {
		var wait func(byte) msx.TrapDisposition
		wait = func(key byte) msx.TrapDisposition {
			if key == 0x1b || key == 3 {
				return restore()
			}
			return d.ReadKey(wait)
		}
		ready := func() msx.TrapDisposition { return d.ReadFreshKey(wait) }
		if palette {
			m.CPU.IX = 0x0145 // SUB-ROM RSTPLT
			return d.bios(0, 0x015f, ready)
		}
		return ready()
	}
	destination := func() msx.TrapDisposition {
		setBasicFilePair(&m.CPU.H, &m.CPU.L, image.Start)
		entry := uint16(0x0053) // SETWRT
		if screen >= 4 {
			entry = 0x0171 // NSETWR includes the active page and high address bits.
		}
		return d.bios(0, entry, func() msx.TrapDisposition {
			return d.writeBinaryVRAM(image.Data, view, restore)
		})
	}
	setPage := func() msx.TrapDisposition {
		m.Write(binaryActivePage, byte(page))
		m.Write(binaryDisplayPage, byte(page))
		if screen >= 5 {
			m.CPU.IX = 0x013d // SUB-ROM SETPAG
			return d.bios(0, 0x015f, destination)
		}
		return destination()
	}
	return d.Output([]byte{27, 'x', '5'}, func() msx.TrapDisposition {
		m.ReleaseInput()
		m.DiscardBIOSKeyboard()
		m.StopScreen9()
		if changeMode {
			if screen == 6 {
				m.Memory.WriteBlock(0xf3e9, []byte{3, 0, 0})
			}
			m.CPU.A = byte(screen)
			return d.bios(0, 0x005f, setPage) // CHGMOD
		}
		return setPage()
	})
}

func (d *dosSession) writeBinaryVRAM(data []byte, done, cancelled func() msx.TrapDisposition) msx.TrapDisposition {
	if len(data) == 0 {
		return done()
	}
	// Keep the VDP streaming pointer between chunks, including across 16-bit
	// wrap. Borrow RAM below the DOS stack for OTIR, then restore its bytes.
	code := []byte{0xed, 0xb3, 0xc9} // OTIR; RET
	const chunkSize = 256
	scratch := d.comStackTop() - dosCOMStackReserve - chunkSize - uint16(len(code))
	m := d.service.machine
	count := min(len(data), chunkSize)
	var backup [chunkSize + 3]byte
	m.Memory.ReadBlock(scratch, backup[:len(code)+count])
	m.Memory.WriteBlock(scratch, code)
	payload := scratch + uint16(len(code))
	m.Memory.WriteBlock(payload, data[:count])
	setBasicFilePair(&m.CPU.H, &m.CPU.L, payload)
	m.CPU.B, m.CPU.C = byte(count), 0x98 // B=0 means 256 bytes.
	return d.bios(d.workspaceSlot(), scratch, func() msx.TrapDisposition {
		m.Memory.WriteBlock(scratch, backup[:len(code)+count])
		return d.PollBreak(true, func(key byte) msx.TrapDisposition {
			if key != 0 {
				return cancelled()
			}
			return d.writeBinaryVRAM(data[count:], done, cancelled)
		})
	})
}
