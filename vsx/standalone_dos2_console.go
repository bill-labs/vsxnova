package vsx

import (
	"bytes"
	"io"

	"go.one-one.info/emulation/z80"
	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	sn "go.one-one.info/sn-go"
)

const physicalConsole byte = 255

func (d *dosSession) refreshDOS2Redirection() {
	d.dos2.redirection = 0
	for h := range byte(2) {
		if device, _ := d.dos2.files.HandleDevice(h); device != dos2.Console {
			d.dos2.redirection |= 1 << h
		}
	}
}

func (d *dosSession) dos2Character(fn byte) msx.TrapDisposition {
	m, files := d.service.machine, d.dos2.files
	c := &m.CPU
	input, output := physicalConsole, physicalConsole
	if d.dos2.redirection&1 != 0 {
		input = 0
	}
	if d.dos2.redirection&2 != 0 {
		output = 1
	}
	finish := func(value byte) msx.TrapDisposition {
		d.dos2.error = 0
		c.A, c.L = value, value
		return msx.TrapReturn
	}
	a, l := c.A, c.L
	finishOutput := func() msx.TrapDisposition {
		d.dos2.error = 0
		c.A, c.L = a, l
		return msx.TrapReturn
	}
	checkedWrite := func(data []byte, next func() msx.TrapDisposition) msx.TrapDisposition {
		if len(data) == 0 {
			return next()
		}
		return d.dos2CharacterStatus(input, func(bool) msx.TrapDisposition {
			return d.dos2CheckedOutput(output, data, next)
		})
	}
	switch fn {
	case 1, 7, 8:
		return d.dos2CharacterRead(input, fn != 7, func(value byte) msx.TrapDisposition {
			if fn == 1 {
				return checkedWrite([]byte{value}, func() msx.TrapDisposition { return finish(value) })
			}
			return finish(value)
		})
	case 2, 4, 5:
		if fn == 2 {
			return checkedWrite([]byte{c.E}, finishOutput)
		}
		return d.dos2CharacterWrite(fn-1, []byte{c.E}, finishOutput)
	case 3:
		if device, _ := files.HandleDevice(3); device == dos2.Auxiliary {
			return finish(0x1a)
		}
		return d.dos2CharacterRead(3, false, finish)
	case 6:
		if c.E != 255 {
			return d.dos2CharacterWrite(output, []byte{c.E}, finishOutput)
		}
		// DOS2's nonblocking input returns flags for the character in A.
		finishPoll := func(value byte) msx.TrapDisposition {
			c.F = value & (z80.FlagS | z80.Flag5 | z80.Flag3)
			if value == 0 {
				c.F |= z80.FlagZ
			}
			if sn.OnesCount8(value)&1 == 0 {
				c.F |= z80.FlagPV
			}
			return finish(value)
		}
		// A direct console poll observes current keys without blocking.
		if input == physicalConsole && m.BIOSKeyboardEmpty() {
			return finishPoll(0)
		}
		if input != physicalConsole {
			ready, err := files.IOControl(d.service.ctx, input, 2, 0, !m.BIOSKeyboardEmpty(), 0)
			if err != nil {
				return d.dos2CharacterError(true, err)
			}
			if ready == 0 {
				return finishPoll(0)
			}
		}
		return d.dos2CharacterRead(input, false, finishPoll)
	case 9, 0x72:
		terminator, complete := byte('$'), finishOutput
		if fn == 0x72 {
			terminator = 0
			complete = func() msx.TrapDisposition { return d.dos2Result(0) }
		}
		var data []byte
		for at := int(c.DE()); at < d.memoryLimit() && d.valid(uint16(at), 1); at++ {
			b := d.LoadByte(uint16(at))
			if b == terminator {
				return checkedWrite(data, complete)
			}
			data = append(data, b)
		}
		return d.dos2Result(dos2.TransferAbove64K)
	case 10:
		return d.dos2BufferedInput(c.DE(), input, output)
	case 11:
		return d.dos2CharacterStatus(input, func(ready bool) msx.TrapDisposition {
			if !ready {
				return finish(0)
			}
			return finish(255)
		})
	}
	return msx.TrapUnhandled
}

func (d *dosSession) dos2CharacterRead(handle byte, checked bool, done func(byte) msx.TrapDisposition) msx.TrapDisposition {
	if handle == physicalConsole {
		return d.ReadKey(func(key byte) msx.TrapDisposition {
			if checked && dosConsoleControlKey(key) {
				return d.dos2ConsumeControl(handle, key, func() msx.TrapDisposition {
					return d.dos2CharacterRead(handle, checked, done)
				})
			}
			return done(key)
		})
	}
	files := d.dos2.files
	device, err := files.Endpoint(handle, false)
	if err != nil {
		return d.dos2CharacterError(true, err)
	}
	if device == dos2.Console {
		return d.dos2CharacterRead(physicalConsole, checked, done)
	}
	var paused bool
	var data [1]byte
	for {
		n, err := files.Read(d.service.ctx, handle, data[:])
		if err == nil && n == 0 {
			err = dos2.EndOfFile
		}
		if err != nil {
			return d.dos2CharacterError(true, err)
		}
		value := data[0]
		if !checked || !paused && !dosConsoleControlKey(value) {
			return done(value)
		}
		if value == 3 {
			return d.dos2ConsumeControl(handle, value, nil)
		}
		if paused {
			paused = false
			continue
		}
		if value == 19 {
			paused = true
		} else {
			d.dos2.printEcho = value == 16
		}
	}
}

func dosConsoleControlKey(key byte) bool {
	return key == 3 || key == 14 || key == 16 || key == 19
}

func (d *dosSession) dos2ConsumeControl(input, key byte, next func() msx.TrapDisposition) msx.TrapDisposition {
	switch key {
	case 3:
		if d.dos2.diskFrame != nil {
			return d.dos2Result(dos2.ControlC)
		}
		return d.dos2Abort(ProgramExit{Status: byte(dos2.ControlC), Interrupted: input == physicalConsole}, 0)
	case 14, 16:
		d.dos2.printEcho = key == 16
	case 19:
		return d.dos2CharacterRead(input, false, func(value byte) msx.TrapDisposition {
			if value == 3 {
				return d.dos2ConsumeControl(input, value, next)
			}
			return next()
		})
	}
	return next()
}

func (d *dosSession) dos2CharacterStatus(input byte, done func(bool) msx.TrapDisposition) msx.TrapDisposition {
	m, files := d.service.machine, d.dos2.files
	if device, _ := files.HandleDevice(input); input == physicalConsole || device == dos2.Console {
		key, ready := m.BIOSKeyboardByte()
		if ready && dosConsoleControlKey(key) {
			return d.ReadKey(func(key byte) msx.TrapDisposition {
				return d.dos2ConsumeControl(physicalConsole, key, func() msx.TrapDisposition { return done(false) })
			})
		}
		return done(ready)
	}
	ready, err := files.IOControl(d.service.ctx, input, 2, 0, false, 0)
	if err != nil {
		return d.dos2CharacterError(true, err)
	}
	if ready == 0 {
		return done(false)
	}
	value, err := files.PeekByte(d.service.ctx, input)
	if err != nil {
		return d.dos2CharacterError(true, err)
	}
	if dosConsoleControlKey(value) {
		return d.dos2CharacterRead(input, false, func(value byte) msx.TrapDisposition {
			return d.dos2ConsumeControl(input, value, func() msx.TrapDisposition { return done(false) })
		})
	}
	return done(true)
}

func (d *dosSession) dos2CheckedOutput(handle byte, data []byte, next func() msx.TrapDisposition) msx.TrapDisposition {
	column := d.dos2.outputColumn
	device, _ := d.dos2.files.HandleDevice(handle)
	console := handle == physicalConsole || device == dos2.Console
	if console {
		column = max(0, int(d.service.machine.Read(0xf3dd))-1) // CSRX
	}
	output := make([]byte, 0, len(data))
	for _, b := range data {
		if b == 9 {
			count := 8 - column%8
			output = append(output, bytes.Repeat([]byte{' '}, count)...)
			column += count
			continue
		}
		switch {
		case b == 13:
			column = 0
		case b == 8 && column > 0:
			column--
		case b >= ' ':
			column++
		}
		output = append(output, b)
	}
	if !console {
		d.dos2.outputColumn = column
	}
	return d.dos2CharacterWrite(handle, output, func() msx.TrapDisposition {
		if d.dos2.printEcho {
			return d.dos2CharacterWrite(4, output, next)
		}
		return next()
	})
}

func (d *dosSession) dos2CharacterWrite(handle byte, data []byte, next func() msx.TrapDisposition) msx.TrapDisposition {
	if len(data) == 0 {
		return next()
	}
	if handle == physicalConsole {
		return d.Output(data, next)
	}
	device, err := d.dos2.files.Endpoint(handle, true)
	if err != nil {
		return d.dos2CharacterError(false, err)
	}
	if device == dos2.Console {
		return d.Output(data, next)
	}
	n, err := d.dos2.files.Write(d.service.ctx, handle, data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return d.dos2CharacterError(false, err)
	}
	return next()
}

func (d *dosSession) dos2BufferedInput(address uint16, input, output byte) msx.TrapDisposition {
	if !d.valid(address, 2) {
		return d.dos2Result(dos2.TransferAbove64K)
	}
	limit := int(d.LoadByte(address))
	if d.dos2OutputCapacity(address+1, limit+1) != limit+1 {
		return d.dos2Result(dos2.TransferAbove64K)
	}
	finish := func(line []byte) msx.TrapDisposition {
		d.StoreByte(address+1, byte(len(line)))
		d.WriteBlock(address+2, line)
		if len(line) < limit {
			d.StoreByte(address+2+uint16(len(line)), 13)
		}
		return d.dos2Result(0)
	}
	if limit == 0 {
		return finish(nil)
	}
	device, _ := d.dos2.files.HandleDevice(input)
	if input == physicalConsole || device == dos2.Console {
		env, err := d.Environment()
		if err != nil {
			return d.dos2Result(dos2.FileStatus(err))
		}
		insert, err := env.Lookup("BUFINSERT")
		if err != nil {
			return d.dos2Result(dos2.FileStatus(err))
		}
		count := min(limit, int(d.LoadByte(address+1)))
		line, _ := d.ReadBlock(address+2, count)
		editor := commandInput{
			consoleIO: &d.consoleIO, options: CommandInput{EscapeClears: true},
			limit: limit, line: line, cursor: len(line), overwrite: insert != "ON", done: finish,
			abort: func() msx.TrapDisposition { return d.dos2ConsumeControl(physicalConsole, 3, nil) },
		}
		return d.Output(line, editor.read)
	}
	line := make([]byte, 0, limit)
	files := d.dos2.files
	for len(line) < limit {
		var value [1]byte
		n, err := files.Read(d.service.ctx, input, value[:])
		if err != nil || n == 0 {
			if err == nil {
				err = dos2.EndOfFile
			}
			return d.dos2CharacterError(true, err)
		}
		if value[0] == 3 {
			return d.dos2Terminate(byte(dos2.ControlC), 0)
		}
		if value[0] == 13 {
			break
		}
		line = append(line, value[0])
	}
	return d.dos2CharacterWrite(output, line, func() msx.TrapDisposition { return finish(line) })
}

func (d *dosSession) dos2CharacterError(input bool, err error) msx.TrapDisposition {
	status := dos2.OutputError
	if input {
		status = dos2.InputError
	}
	if d.dos2.diskFrame != nil {
		return d.dos2Result(dos2.FileStatus(err))
	}
	return d.dos2Terminate(byte(status), byte(dos2.FileStatus(err)))
}

func (d *dosSession) dos2ConsoleRead(handle byte, address uint16, size int, finish func(int, error) msx.TrapDisposition) msx.TrapDisposition {
	p := d.dos2
	done := func(data []byte, err error) msx.TrapDisposition {
		p.files.SetDeviceEOF(handle, err == dos2.EndOfFile)
		if len(data) != 0 && !d.WriteBlock(address, data) {
			return finish(0, dos2.TransferAbove64K)
		}
		return finish(len(data), err)
	}
	if !p.files.DeviceASCII(handle) {
		data := make([]byte, 0, size)
		var read func() msx.TrapDisposition
		read = func() msx.TrapDisposition {
			if len(data) == size {
				return done(data, nil)
			}
			return d.ReadKey(func(key byte) msx.TrapDisposition {
				data = append(data, key)
				return read()
			})
		}
		return read()
	}
	take := func() msx.TrapDisposition {
		n := min(size, len(p.consoleInput))
		data := p.consoleInput[:n]
		p.consoleInput = p.consoleInput[n:]
		return done(data, nil)
	}
	if len(p.consoleInput) != 0 {
		return take()
	}

	line := make([]byte, 0, 255)
	var read func() msx.TrapDisposition
	read = func() msx.TrapDisposition {
		return d.dos2CharacterRead(physicalConsole, true, func(key byte) msx.TrapDisposition {
			switch {
			case key == 13:
				return d.Output([]byte{13, 10}, func() msx.TrapDisposition {
					if len(line) != 0 && line[0] == 26 {
						return done(nil, dos2.EndOfFile)
					}
					p.consoleInput = append(line, 13, 10)
					return take()
				})
			case key == 8 || key == 127:
				if len(line) != 0 {
					line = line[:previousGlyph(line)]
					return d.Output([]byte{8, ' ', 8}, read)
				}
			case key == 26 && len(line) == 0:
				line = append(line, key)
				return d.Output([]byte{'^', 'Z'}, read)
			case key == 9 || key >= 32:
				if len(line) < cap(line) {
					line = append(line, key)
					return d.dos2CheckedOutput(physicalConsole, []byte{key}, read)
				}
			}
			return read()
		})
	}
	return read()
}
