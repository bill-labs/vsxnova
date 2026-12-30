// SPDX-License-Identifier: GPL-3.0-or-later
package msx

// The BIOS workspace and ring buffers are the only music state. These helpers
// borrow the bus for one call; guest edits are observed at the next IRQ.
const musicFlags uint16 = 0xfb3f
const musicSequences uint16 = 0xfb40

func musicWord(m *Machine, a uint16) uint16 { return uint16(m.Read(a)) | uint16(m.Read(a+1))<<8 }
func musicStore(m *Machine, a, v uint16)    { m.Write(a, byte(v)); m.Write(a+1, byte(v>>8)) }
func musicPSG(m *Machine, r, v byte)        { m.Out(0xa0, r); m.Out(0xa1, v) }

func musicInitialize(m *Machine) {
	musicPSG(m, 7, 0xb8)
	for r := byte(8); r < 11; r++ {
		musicPSG(m, r, 0)
	}
	for a := uint16(0xfb35); a < 0xfbb0; a++ {
		m.Write(a, 0)
	}
	q := musicWord(m, 0xf3f3)
	for voice := uint16(0); voice < 3; voice++ {
		v := uint16(0xfb41) + 37*voice
		m.Write(v+15, 4)
		m.Write(v+16, 4)
		m.Write(v+17, 120)
		m.Write(v+18, 0x88)
		musicStore(m, v+19, 255)
		for i := uint16(0); i < 3; i++ {
			m.Write(q+6*voice+i, 0)
		}
		m.Write(q+6*voice+3, 127)
		musicStore(m, q+6*voice+4, 0xf975+128*voice)
	}
}
func musicStart(m *Machine) {
	if m.Read(musicFlags) != 0 {
		return
	}
	if m.Read(musicSequences) == 0 {
		return
	}
	n := m.Read(musicSequences) - 1
	m.Write(musicSequences, n)
	if n&128 != 0 {
		return
	}
	for v := uint16(0xfb41); v < 0xfbb0; v += 37 {
		musicStore(m, v, 1)
	}
	m.Write(musicFlags, 7)
}
func musicDequeue(m *Machine, voice byte) (byte, bool) {
	q := musicWord(m, 0xf3f3) + uint16(voice)*6
	if m.Read(q+2) != 0 {
		m.Write(q+2, 0)
		return m.Read(0xf971 + uint16(voice)), true
	}
	pos := m.Read(q + 1)
	if pos == m.Read(q) {
		return 0, false
	}
	pos = (pos + 1) & m.Read(q+3)
	m.Write(q+1, pos)
	return m.Read(musicWord(m, q+4) + uint16(pos)), true
}
func musicIRQ(m *Machine) {
	for voice := byte(0); voice < 3; voice++ {
		mask := byte(1 << voice)
		if m.Read(musicFlags)&mask == 0 {
			continue
		}
		v := uint16(0xfb41) + 37*uint16(voice)
		n := musicWord(m, v) - 1
		musicStore(m, v, n)
		if n != 0 {
			continue
		}
		m.Write(0xfb3e, voice)
		hi, ok := musicDequeue(m, voice)
		if !ok {
			musicStore(m, v, 1)
			continue
		}
		if hi == 255 {
			musicPSG(m, 8+voice, 0)
			m.Write(musicFlags, m.Read(musicFlags)&^mask)
			musicStart(m)
			continue
		}
		lo, ok := musicDequeue(m, voice)
		if !ok {
			musicStore(m, v, 1)
			continue
		}
		musicStore(m, v, uint16(hi&31)<<8|uint16(lo))
		remaining := int(hi >> 5)
		for remaining > 0 {
			b, ok := musicDequeue(m, voice)
			if !ok {
				break
			}
			remaining--
			if b&128 != 0 {
				musicPSG(m, 8+voice, b&31)
				if b&16 != 0 {
					musicPSG(m, 13, b&15)
				}
				if b&64 == 0 {
					continue
				}
				if remaining < 2 {
					break
				}
				hi, good := musicDequeue(m, voice)
				if !good {
					break
				}
				lo, good := musicDequeue(m, voice)
				if !good {
					break
				}
				remaining -= 2
				musicPSG(m, 11, lo)
				musicPSG(m, 12, hi)
				continue
			}
			if remaining < 1 {
				break
			}
			lo, ok := musicDequeue(m, voice)
			if !ok {
				break
			}
			remaining--
			reg := voice * 2
			if b&64 != 0 {
				reg = 11
				b &= 63
			}
			musicPSG(m, reg, lo)
			musicPSG(m, reg+1, b)
		}
	}
}
func musicMarker(action func(*Machine), disposition TrapDisposition) TrapHandler {
	return func(m *Machine, call TrapCall) TrapDisposition {
		if !m.Memory.IsMainROM(call.Address) {
			return TrapUnhandled
		}
		m.CPU.Cycles += 8
		action(m)
		return disposition
	}
}
