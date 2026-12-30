package vsx

import msx "go.one-one.info/vsxnova/core"

func (s *Service) nativeDiskFree() msx.TrapDisposition {
	// BFUNC has already evaluated the argument and placed it in DAC.
	m := s.machine
	return s.callBASIC(0x521f, func() { // CONINT converts the existing accumulator.
		drive := s.basicDrive()
		if m.CPU.A != 0 {
			drive = m.CPU.A - 1
		}
		if !s.files.Available(int(drive)) {
			s.nativeDiskError(61)
			return
		}
		available, err := s.files.FreeBytes(s.ctx, int(drive))
		if err != nil {
			s.nativeDiskError(57)
			return
		}
		s.nativeDiskNumber(int64(available / 1024))
	})
}
