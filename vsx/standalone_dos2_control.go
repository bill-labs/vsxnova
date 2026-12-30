package vsx

import (
	"errors"
	"strings"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/diskfs/dos2"
	"go.one-one.info/vsxnova/internal/guestenv"
)

func (d *dosSession) dos2Parse(fn byte) msx.TrapDisposition {
	c, files := &d.service.machine.CPU, d.dos2.files
	var err error
	switch fn {
	case 0x5b:
		volume := c.B&8 != 0
		raw := files.ParseInput(d.service.machine.Read, c.DE(), true, volume)
		var parsed dos2.PathParse
		parsed, err = files.ParsePath(d.drive, raw, volume)
		if err == nil {
			setBasicFilePair(&c.H, &c.L, c.DE()+uint16(parsed.Last))
			setBasicFilePair(&c.D, &c.E, c.DE()+uint16(parsed.End))
			c.B, c.C = parsed.Flags, parsed.Drive
		}
	case 0x5c:
		raw := files.ParseInput(d.service.machine.Read, c.DE(), false, false)
		var parsed dos2.FilenameParse
		parsed, err = files.ParseFilename(raw)
		if err == nil {
			if d.dos2OutputCapacity(c.HL(), len(parsed.Name)) != len(parsed.Name) {
				return d.dos2Result(dos2.TransferAbove64K)
			}
			d.WriteBlock(c.HL(), parsed.Name[:])
			setBasicFilePair(&c.D, &c.E, c.DE()+uint16(parsed.End))
			c.B = parsed.Flags
		}
	case 0x5d:
		c.D, c.E, err = files.CheckCharacter(c.D, c.E)
	}
	return d.dos2Result(dos2.FileStatus(err))
}

func (d *dosSession) dos2WholePath() msx.TrapDisposition {
	c := &d.service.machine.CPU
	if d.dos2OutputCapacity(c.DE(), 64) != 64 {
		return d.dos2Result(dos2.TransferAbove64K)
	}
	data, last, err := d.dos2.files.WholePath()
	if err == nil {
		d.WriteBlock(c.DE(), data)
		setBasicFilePair(&c.H, &c.L, c.DE()+uint16(last))
	}
	return d.dos2Result(dos2.FileStatus(err))
}

func (d *dosSession) dos2Explain() msx.TrapDisposition {
	c := &d.service.machine.CPU
	if d.dos2OutputCapacity(c.DE(), 64) != 64 {
		return d.dos2Result(dos2.TransferAbove64K)
	}
	var text [64]byte
	n, known, err := dos2.ExplainError(c.B, text[:])
	if err == nil {
		var message string
		switch {
		case known:
			message = d.text(string(text[:n-1]))
		case c.B < 0x40:
			message = d.format("User error %d", c.B)
		default:
			message = d.format("System error %d", c.B)
		}
		if data, encodeErr := d.codec.EncodeUTF8(message); encodeErr == nil && len(data) < len(text) {
			n = copy(text[:], data)
			text[n] = 0
			n++
		}
		d.WriteBlock(c.DE(), text[:n])
		if known {
			c.B = 0
		}
	}
	return d.dos2Result(dos2.FileStatus(err))
}

func (d *dosSession) dos2Environment(fn byte) msx.TrapDisposition {
	c, files := &d.service.machine.CPU, d.dos2.files
	if fn == 0x6d {
		if d.dos2OutputCapacity(c.HL(), int(c.B)) != int(c.B) {
			return d.dos2Result(dos2.TransferAbove64K)
		}
		var data [255]byte
		n, err := files.FindEnvironment(c.DE(), data[:c.B])
		d.WriteBlock(c.HL(), data[:n])
		return d.dos2Result(dos2.FileStatus(err))
	}
	name, err := d.dos2String(c.HL())
	if err != nil {
		if errors.Is(err, dos2.PathTooLong) {
			err = dos2.EnvironmentTooLong
		}
		return d.dos2Result(dos2.FileStatus(err))
	}
	if fn == 0x6c {
		if len(name) != 0 {
			var value []byte
			value, err = d.dos2String(c.DE())
			if errors.Is(err, dos2.PathTooLong) {
				err = dos2.EnvironmentTooLong
			}
			if err == nil {
				key := strings.ToUpper(string(name))
				if guestenv.Persistent(key) {
					err = d.setMachineEnvironmentFromDOS(key, value)
				} else {
					err = files.SetEnvironment(name, value)
				}
			}
		}
		return d.dos2Result(dos2.FileStatus(err))
	}
	if d.dos2OutputCapacity(c.DE(), int(c.B)) != int(c.B) {
		return d.dos2Result(dos2.TransferAbove64K)
	}
	var data [255]byte
	n, err := files.GetEnvironment(name, data[:c.B])
	d.WriteBlock(c.DE(), data[:n])
	return d.dos2Result(dos2.FileStatus(err))
}

func (d *dosSession) dos2Flush(fn byte) msx.TrapDisposition {
	c := &d.service.machine.CPU
	ctx, program := d.service.ctx, d.dos2
	drive := -1
	if fn == 0x5f {
		if c.D != 0 && c.D != 255 {
			return d.dos2Result(dos2.InvalidSubfunction)
		}
		switch c.B {
		case 0:
			drive = int(d.drive)
		case 255:
		default:
			drive = int(c.B) - 1
		}
		if drive != -1 && !d.DriveFiles().Available(drive) {
			return d.dos2Result(dos2.InvalidDrive)
		}
	}
	when, err := d.dos2FileTime()
	return d.service.machine.AwaitHostIO(func() {
		if err == nil {
			err = errors.Join(program.files.FlushAt(ctx, drive, when), program.fcb.FlushDOS2(ctx, drive))
		}
	}, func() msx.TrapDisposition {
		status := dos2.FileStatus(err)
		if fn == 0x0d {
			if err == nil {
				d.dma = 0x80
				if d.DriveFiles().Available(0) {
					d.SetDrive(0)
				}
			}
			c.B, c.L = c.H, byte(status)
		}
		return d.dos2Result(status)
	})
}

// A DOS2 write to guest memory must leave the CALL 5 return word intact,
// including aliases through two mapper windows.
func (d *dosSession) dos2OutputCapacity(address uint16, count int) int {
	m := d.service.machine
	stack := m.CPU.SP
	capacity := 0
	for capacity < count && int(address)+capacity < d.memoryLimit() {
		at := int(address) + capacity
		offset := at % msx.PageSize
		bank, ram := m.Memory.MappedRAM(uint16(at))
		if !ram {
			break
		}
		chunk := min(count-capacity, d.dos2PageCapacity(at, bank), d.memoryLimit()-at)
		if chunk == 0 {
			break
		}
		for i := range uint16(2) {
			sp := stack + i
			stackBank, mapped := m.Memory.MappedRAM(sp)
			distance := int(sp%msx.PageSize) - offset
			if mapped && bank == stackBank && distance >= 0 && distance < chunk {
				return capacity + distance
			}
		}
		capacity += chunk
	}
	return capacity
}
