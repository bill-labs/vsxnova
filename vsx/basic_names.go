package vsx

import (
	"errors"
	"strings"

	"go.one-one.info/emulation/diskfs"
	"go.one-one.info/emulation/diskfs/dosfs"
	msx "go.one-one.info/vsxnova/core"
)

func (s *Service) nativeDiskDelete() msx.TrapDisposition {
	return s.nativeDiskNameOperation(false)
}

func (s *Service) nativeDiskRename() msx.TrapDisposition {
	return s.nativeDiskNameOperation(true)
}

func (s *Service) nativeDiskCopy() msx.TrapDisposition {
	r := s.beginBASICStatement()
	if r == nil {
		return msx.TrapContinue
	}
	m := s.machine
	r.readDiskName(func(source [12]byte) {
		cursor := r.skipSpaces(m.CPU.HL())
		if cursor == r.end {
			target := source
			target[0] = s.basicDrive() + 1
			r.copyDiskNames(source, target)
			return
		}
		if m.Read(cursor) != 0xd9 { // TO
			r.fail(2)
			return
		}
		setBasicFilePair(&m.CPU.H, &m.CPU.L, r.skipSpaces(cursor+1))
		r.readDiskName(func(target [12]byte) {
			if r.skipSpaces(m.CPU.HL()) != r.end {
				r.fail(2)
				return
			}
			r.copyDiskNames(source, target)
		})
	})
	return msx.TrapContinue
}

func (r *statement) copyDiskNames(source, target [12]byte) {
	s := r.service
	search, err := s.engine.SearchFCB(source, source[0]-1)
	if err != nil {
		r.fail(53)
		return
	}
	src, dst := int(source[0])-1, int(target[0])-1
	files, ctx, m := s.files, s.ctx, s.machine
	verify := s.diskVerify != 0
	queued := m.HostIOEnabled()
	var job *dosfs.CopyJob
	var copied, done bool
	var failure byte
	var sourceRevision, targetRevision uint64

	// Only the completion callback touches the interpreter. Keep the FCB
	// cursor and file handles on the same I/O lane between bounded requests.
	step := func() {
		if err = ctx.Err(); err != nil {
			return
		}
		if job != nil {
			var published bool
			published, err = job.Step(ctx)
			if published {
				job = nil
				copied = true
			}
			return
		}
		if !copied {
			sourceRevision, targetRevision = files.VolumeRevision(src), files.VolumeRevision(dst)
		} else if files.VolumeRevision(src) != sourceRevision || files.VolumeRevision(dst) != targetRevision {
			err = diskfs.ErrMediaChanged
			return
		}
		entry, found := search.Next()
		if !found {
			done = true
			return
		}
		oldName, pathErr := s.diskNamePath(src, entry[:])
		if pathErr != nil {
			failure = 56
			return
		}
		output := target
		if strings.TrimSpace(string(output[1:])) == "" {
			copy(output[1:], entry[:])
		}
		for i, character := range output[1:] {
			if character == '?' {
				output[i+1] = entry[i]
			}
		}
		newName, pathErr := s.diskNamePath(dst, output[1:])
		if pathErr != nil {
			failure = 56
			return
		}
		job, err = files.StartCopy(ctx, src, oldName, dst, newName, verify)
	}
	work := func() {
		for {
			step()
			if err != nil {
				if job != nil {
					err = errors.Join(err, job.Abort(ctx))
				}
				failure = basicDiskError(err)
			}
			if failure != 0 || done || queued {
				return
			}
		}
	}
	var next func() msx.TrapDisposition
	next = func() msx.TrapDisposition {
		if failure != 0 {
			r.fail(failure)
		} else if done {
			if copied {
				r.finish()
			} else {
				r.fail(53)
			}
		} else {
			return m.AwaitHostIO(work, next)
		}
		return msx.TrapContinue
	}
	m.AwaitHostIO(work, next)
}

func (s *Service) nativeDiskNameOperation(rename bool) msx.TrapDisposition {
	m := s.machine
	r := s.beginBASICStatement()
	if r == nil {
		return msx.TrapContinue
	}
	end := r.end
	r.readDiskName(func(source [12]byte) {
		cursor := r.skipSpaces(m.CPU.HL())
		if !rename {
			if cursor != end {
				r.fail(2)
				return
			}
			r.mutateDiskName(source, nil)
			return
		}
		if cursor >= end || m.Read(cursor)&^32 != 'A' {
			r.fail(2)
			return
		}
		cursor = r.skipSpaces(cursor + 1)
		if cursor >= end || m.Read(cursor)&^32 != 'S' {
			r.fail(2)
			return
		}
		cursor = r.skipSpaces(cursor + 1)
		setBasicFilePair(&m.CPU.H, &m.CPU.L, cursor)
		r.readDiskName(func(target [12]byte) {
			if r.skipSpaces(m.CPU.HL()) != end {
				r.fail(2)
				return
			}
			if source[0] != target[0] {
				r.fail(61)
				return
			}
			r.mutateDiskName(source, &target)
		})
	})
	return msx.TrapContinue
}

func (r *statement) readDiskName(done func([12]byte)) {
	s, m := r.service, r.service.machine
	r.enter(0x6a0e, m.CPU.HL(), func() { // NAMSCN evaluates the native BASIC expression.
		drive := m.CPU.D
		if drive == 0 {
			drive = s.basicDrive() + 1
		}
		if drive == 0 || !s.files.Available(int(drive)-1) {
			r.fail(61)
			return
		}
		var pattern [12]byte
		pattern[0] = drive
		m.Memory.ReadBlock(basicFileName, pattern[1:])
		for _, field := range [][]byte{pattern[1:9], pattern[9:]} {
			wildcard := false
			for i, character := range field {
				wildcard = wildcard || character == '*'
				if wildcard {
					field[i] = '?'
				}
			}
		}
		done(pattern)
	})
}

func (r *statement) mutateDiskName(source [12]byte, target *[12]byte) {
	if r.service.engine.MutateFCBName(source, source[0]-1, target) != 0 {
		r.fail(53)
		return
	}
	r.finish()
}
