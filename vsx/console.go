package vsx

import (
	"fmt"

	msx "go.one-one.info/vsxnova/core"
	"go.one-one.info/vsxnova/internal/localize"
	msxtext "go.one-one.info/vsxnova/text"
)

// OutputConsole provides text output and single-key input for paged listings.
type OutputConsole interface {
	ReadKey(func(byte) msx.TrapDisposition) msx.TrapDisposition
	Output([]byte, func() msx.TrapDisposition) msx.TrapDisposition
	Columns() int
	Rows() int
}

// CommandConsole is the machine-side interface shared by the standalone DOS
// shell and the service prompt. The command editor borrows no DOS services.
type CommandConsole interface {
	OutputConsole
	ReadLine(int, func([]byte) msx.TrapDisposition) msx.TrapDisposition
	ReadCommand(CommandInput, func([]byte) msx.TrapDisposition) msx.TrapDisposition
	Clock() *msx.RTC
	Mode(int, bool, func(error) msx.TrapDisposition) msx.TrapDisposition
	Color(byte, byte, byte, func() msx.TrapDisposition) msx.TrapDisposition
	Call(string, func([]string, error) msx.TrapDisposition) msx.TrapDisposition
}

// ConsoleSession represents one host prompt. Guest execution suspends the
// prompt until its continuation runs, or ends the session at a handoff.
type ConsoleSession interface {
	SetGuestActive(bool)
	Close()
}

type consoleIO struct {
	machine      *msx.Machine
	bios         func(byte, uint16, func() msx.TrapDisposition) msx.TrapDisposition
	codec        *msxtext.Codec
	cbios        *msx.CBIOS
	biosCalls    biosContinuations
	statement    *consoleStatement
	startSession func() ConsoleSession
	session      ConsoleSession
}

func (d *consoleIO) openHostSession() {
	if d.startSession != nil {
		d.session = d.startSession()
	}
}

func (d *consoleIO) closeHostSession() {
	if d.session != nil {
		d.session.Close()
		d.session = nil
	}
}

func (d *consoleIO) setGuestActive(active bool) {
	if d.session != nil {
		d.session.SetGuestActive(active)
	}
}

func (d *consoleIO) language() string {
	if d.codec == nil {
		return "en"
	}
	return string(d.codec.Locale())
}

func (d *consoleIO) text(source string) string {
	return msxtext.MessagePunctuation(localize.Text(d.language(), source))
}

func (d *consoleIO) errorText(err error) string {
	return msxtext.MessagePunctuation(localize.ErrorText(d.language(), err))
}

func (d *consoleIO) format(source string, args ...any) string {
	return fmt.Sprintf(d.text(source), args...)
}

func (d *consoleIO) encodeMessage(text string) []byte {
	if d.codec == nil {
		return []byte(text)
	}
	data, err := d.codec.EncodeUTF8(text)
	if err != nil {
		return []byte(text)
	}
	return data
}

func (d *consoleIO) Clock() *msx.RTC { return d.machine.RTC }

func (d *consoleIO) Columns() int {
	if _, _, width, ok := d.machine.Screen9TextLayout(); ok {
		return width
	}
	if d.machine.VDP.Mode == msx.ModeGraphic1 {
		return 32
	}
	if d.machine.VDP.Mode == msx.ModeText2 {
		return 80
	}
	return 40
}

func (d *consoleIO) Rows() int {
	if rows := int(d.machine.Read(0xf3b1)); rows >= 2 { // CRT screen height
		return rows
	}
	return 24
}

func (d *consoleIO) Mode(columns int, raster bool, done func(error) msx.TrapDisposition) msx.TrapDisposition {
	m := d.machine
	if (columns == 80 || raster) && m.Memory.BIOSGeneration() == 0 {
		return done(localize.Errorf("mode requires MSX2 or later"))
	}
	if raster && !m.SupportsScreen9() {
		return done(localize.Errorf("raster text mode is unavailable"))
	}
	m.StopScreen9()
	entry := uint16(0x006c) // INITXT
	if columns == 32 {
		m.Write(0xf3af, 32) // LINL32
		entry = 0x006f      // INIT32
	} else {
		m.Write(0xf3ae, byte(columns)) // LINL40
	}
	return d.bios(0, 0x00cc, func() msx.TrapDisposition { // ERAFNK
		return d.bios(0, entry, func() msx.TrapDisposition {
			finish := func() msx.TrapDisposition {
				if raster && !m.StartScreen9() {
					return done(localize.Errorf("cannot initialize raster text mode"))
				}
				return d.Output([]byte{27, 'y', '5'}, func() msx.TrapDisposition { return done(nil) })
			}
			if d.cbios != nil && columns != 32 {
				return d.applyColors(finish)
			}
			return finish()
		})
	})
}

func (d *consoleIO) Color(foreground, background, border byte, done func() msx.TrapDisposition) msx.TrapDisposition {
	m := d.machine
	m.Write(0xf3e9, foreground) // FORCLR
	m.Write(0xf3ea, background) // BAKCLR
	m.Write(0xf3eb, border)     // BDRCLR
	return d.applyColors(done)
}

func (d *consoleIO) applyColors(done func() msx.TrapDisposition) msx.TrapDisposition {
	m := d.machine
	if m.Screen9Active() {
		// The raster console reads the BIOS color variables on each field.
		return done()
	}
	mode := m.Read(0xfcaf) // SCRMOD
	if d.cbios != nil && mode == 0 {
		// C-BIOS CHGCLR uses BDRCLR for R#7 in text mode, where the low
		// nibble is the background. WRTVDP also updates the BIOS shadow.
		m.CPU.B = m.Read(0xf3e9)<<4 | m.Read(0xf3ea)
		m.CPU.C = 7
		return d.bios(0, 0x0047, done) // WRTVDP
	}
	m.CPU.A = mode
	return d.bios(0, 0x0062, done) // CHGCLR
}

func (d *consoleIO) Output(data []byte, next func() msx.TrapDisposition) msx.TrapDisposition {
	if len(data) == 0 {
		return next()
	}
	d.machine.CPU.A = data[0]
	return d.bios(0, 0x00a2, func() msx.TrapDisposition { // CHPUT
		return d.Output(data[1:], next)
	})
}

func (d *consoleIO) ReadLine(limit int, done func([]byte) msx.TrapDisposition) msx.TrapDisposition {
	return d.readLine(nil, limit, false, func(line []byte, _ byte) msx.TrapDisposition { return done(line) })
}

// ReadConsoleFileLine reads physical CON, returning CRLF with an entered line.
// Ctrl+Z completes input, while Ctrl+C and Escape cancel the transfer.
func (d *consoleIO) ReadConsoleFileLine(done func([]byte, byte) msx.TrapDisposition) msx.TrapDisposition {
	return d.readLine(nil, 255, true, func(line []byte, key byte) msx.TrapDisposition {
		if key == '\r' {
			line = append(line, '\r', '\n')
		}
		return done(line, key)
	})
}

func (d *consoleIO) ReadKey(done func(byte) msx.TrapDisposition) msx.TrapDisposition {
	return d.bios(0, 0x009f, func() msx.TrapDisposition { // CHGET
		return done(d.machine.CPU.A)
	})
}

func (d *consoleIO) ReadFreshKey(done func(byte) msx.TrapDisposition) msx.TrapDisposition {
	d.DiscardKeys()
	return d.ReadKey(done)
}

func (d *consoleIO) ReadPendingKey(done func(byte) msx.TrapDisposition) msx.TrapDisposition {
	return d.bios(0, 0x009c, func() msx.TrapDisposition { // CHSNS
		if d.machine.BIOSKeyboardEmpty() {
			return done(0)
		}
		return d.ReadKey(done)
	})
}

func (d *consoleIO) DiscardKeys() { d.machine.DiscardBIOSKeyboard() }

// PollBreak consumes a pending Ctrl+C, or Escape when requested.
func (d *consoleIO) PollBreak(escape bool, done func(byte) msx.TrapDisposition) msx.TrapDisposition {
	return d.bios(0, 0x009c, func() msx.TrapDisposition { // CHSNS
		if key, ok := d.machine.BIOSKeyboardByte(); ok && (key == 3 || escape && key == 0x1b) {
			return d.ReadKey(done)
		}
		return done(0)
	})
}

// Read through the native BIOS in both the shell and DOS buffered input.
func (d *consoleIO) readLine(line []byte, limit int, file bool, done func([]byte, byte) msx.TrapDisposition) msx.TrapDisposition {
	next := func() msx.TrapDisposition { return d.readLine(line, limit, file, done) }
	return d.ReadKey(func(value byte) msx.TrapDisposition {
		switch value {
		case 13:
			return d.Output([]byte("\r\n"), func() msx.TrapDisposition { return done(line, value) })
		case 8, 0x7f:
			if len(line) > 0 {
				line = line[:previousGlyph(line)]
				return d.Output([]byte("\b \b"), next)
			}
		case 3, 0x1b:
			return d.Output([]byte("^C\r\n"), func() msx.TrapDisposition { return done(nil, value) })
		case 0x1a:
			if file {
				return d.Output([]byte("^Z\r\n"), func() msx.TrapDisposition { return done(line, value) })
			}
		case 1: // GRAPH introduces one printable character in the BIOS stream.
			return d.ReadKey(func(glyph byte) msx.TrapDisposition {
				if glyph >= 0x40 && glyph <= 0x5f && len(line)+2 <= limit {
					line = append(line, 1, glyph)
					return d.Output([]byte{1, glyph}, next)
				}
				return next()
			})
		default:
			if len(line) < limit && (value >= 0x20 || file && value == '\t') {
				line = append(line, value)
				return d.Output([]byte{value}, next)
			}
		}
		return next()
	})
}
