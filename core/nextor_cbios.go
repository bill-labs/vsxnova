package msx

import (
	"bytes"

	"go.one-one.info/emulation/z80"
)

const nextorCBIOSFetch uint16 = 0x2a1

// Nextor 3.0's INIT uses two private Microsoft BIOS contracts. Adapt the
// physical kernel call sites for C-BIOS. Original BIOS keeps both native paths
// and the installed Nextor ROM remains byte-for-byte readable.
func (m *Machine) installNextorCBIOS(roms ROMSet) {
	const (
		keyAnyCall    = 0x4328
		mapperRestore = 0x4a54
	)
	if roms.CBIOS == nil {
		return
	}
	cbiosCALSLTReturn := roms.CBIOS.CALSLTReturn
	if !m.Memory.HasNextor() || len(roms.Nextor) < PageSize || len(roms.BIOS) != PageSize ||
		!bytes.Equal(roms.Nextor[keyAnyCall-0x4000:keyAnyCall-0x4000+3], []byte{0xcd, 0x89, 0x0d}) ||
		!bytes.Equal(roms.Nextor[mapperRestore-0x4000:mapperRestore-0x4000+4], []byte{0x21, 0x05, 0, 0x39}) ||
		!bytes.Equal(roms.BIOS[cbiosCALSLTReturn:cbiosCALSLTReturn+5], []byte{0x08, 0xd9, 0xf3, 0xd1, 0xcb}) {
		return
	}
	m.Memory.ArmROMTrap(ROMNextor0, keyAnyCall-0x4000, nextorCBIOSFetch)
	m.Memory.ArmROMTrap(ROMNextor0, mapperRestore-0x4000, nextorCBIOSFetch)
	m.Traps.RegisterFetch(nextorCBIOSFetch, func(m *Machine, call TrapCall) TrapDisposition {
		if call.Address == keyAnyCall {
			// CHECK_IS_RUSSIAN presents row 4, bit 6 (J on a Yamaha), with
			// CAPS on and KANA/SHIFT/CTRL off. Publish the corresponding byte as
			// KEYANY would. The caller reads and consumes it with CHGET.
			if m.CPU.B != 7 || m.CPU.A != 0x40 {
				return TrapUnhandled
			}
			glyph := byte('Q')
			if m.language != nil {
				glyph = m.language.Codec.SwapCase(m.language.Tables[0][4*8+6])
			}
			m.putLanguageByte(glyph)
			m.CPU.Cycles += 17
			m.CPU.PC += 3
			return TrapContinue
		}
		// The saved C-BIOS CALSLT frame follows MEM_CHK's return and
		// F392h. It keeps caller AF (primary selectors), its own return
		// and the caller's secondary selector byte plus expanded slot ID.
		sp := m.CPU.SP
		if m.readWord(sp+2) != 0xf392 || m.readWord(sp+6) != cbiosCALSLTReturn {
			return TrapUnhandled
		}
		primary := m.Memory.SlotRead()
		m.Write(sp+5, m.Read(sp+5)&0x0f|primary&0xf0)
		if slot := m.Read(sp + 9); slot&0x80 != 0 && slot&3 == primary>>6 {
			m.Write(sp+8, m.Read(sp+8)&0x0f|m.Memory.SecondarySlots(slot)&0xf0)
		}
		m.CPU.F &^= z80.FlagC
		m.CPU.Cycles += 10
		return TrapReturn
	})
}

func (m *Machine) readWord(address uint16) uint16 {
	return uint16(m.Read(address)) | uint16(m.Read(address+1))<<8
}
