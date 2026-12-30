package vsx

import msx "go.one-one.info/vsxnova/core"

func (d *dosSession) dos1CharacterRead(checked bool, done func(byte) msx.TrapDisposition) msx.TrapDisposition {
	return d.ReadKey(func(key byte) msx.TrapDisposition {
		if checked && dosConsoleControlKey(key) {
			return d.dos1ConsumeControl(key, func() msx.TrapDisposition {
				return d.dos1CharacterRead(checked, done)
			})
		}
		return done(key)
	})
}

func (d *dosSession) dos1ConsoleStatus(done func(bool) msx.TrapDisposition) msx.TrapDisposition {
	return d.bios(0, 0x009c, func() msx.TrapDisposition { // CHSNS
		key, ready := d.service.machine.BIOSKeyboardByte()
		if ready && dosConsoleControlKey(key) {
			return d.ReadKey(func(key byte) msx.TrapDisposition {
				return d.dos1ConsumeControl(key, func() msx.TrapDisposition { return done(false) })
			})
		}
		return done(ready)
	})
}

func (d *dosSession) dos1ConsumeControl(key byte, next func() msx.TrapDisposition) msx.TrapDisposition {
	switch key {
	case 3:
		if d.active {
			return d.Output([]byte("^C\r\n"), func() msx.TrapDisposition {
				return d.finishTransient(ProgramExit{Status: 1, Interrupted: true})
			})
		}
	case 19:
		return d.ReadKey(func(resume byte) msx.TrapDisposition {
			if resume == 3 {
				return d.dos1ConsumeControl(resume, next)
			}
			return next()
		})
	}
	return next()
}

func (d *dosSession) dos1BufferedInput(address uint16) msx.TrapDisposition {
	if !d.valid(address, 2) {
		return d.result(0xff)
	}
	limit := int(d.LoadByte(address))
	if !d.valid(address, limit+2) {
		return d.result(0xff)
	}
	count := int(d.LoadByte(address + 1))
	var template []byte
	if d.cpm == nil && count <= limit && (count == limit || d.LoadByte(address+2+uint16(count)) == 13) {
		template, _ = d.ReadBlock(address+2, count)
	}
	line := make([]byte, 0, limit)
	var read func() msx.TrapDisposition
	appendGlyph := func(glyph []byte) msx.TrapDisposition {
		if len(line)+len(glyph) <= limit {
			line = append(line, glyph...)
			return d.Output(glyph, read)
		}
		return read()
	}
	read = func() msx.TrapDisposition {
		return d.dos1CharacterRead(true, func(key byte) msx.TrapDisposition {
			switch {
			case key == 13:
				d.StoreByte(address+1, byte(len(line)))
				d.WriteBlock(address+2, line)
				// CP/M 2.2 returns only the count and the characters entered.
				if d.cpm == nil && len(line) < limit {
					d.StoreByte(address+2+uint16(len(line)), 13)
				}
				return d.Output([]byte("\r\n"), func() msx.TrapDisposition { return d.result(0) })
			case key == 8 || key == 0x7f:
				if len(line) != 0 {
					line = line[:previousGlyph(line)]
					return d.Output([]byte("\b \b"), read)
				}
			case key == 0x15 || key == 0x1b: // Ctrl-U or ESC
				line = line[:0]
				return d.Output([]byte("\r\n"), read)
			case key == 0x1c && len(line) < len(template): // copy one character to the right
				start, end := len(line), len(line)+1
				if template[start] == 1 {
					if end == len(template) {
						return read()
					}
					end++
				}
				return appendGlyph(template[start:end])
			case key == 1: // GRAPH introduces one printable character
				return d.ReadKey(func(glyph byte) msx.TrapDisposition {
					if glyph >= 0x40 && glyph <= 0x5f {
						return appendGlyph([]byte{1, glyph})
					}
					return read()
				})
			case key == 9 || key >= 0x20:
				return appendGlyph([]byte{key})
			}
			return read()
		})
	}
	return read()
}
