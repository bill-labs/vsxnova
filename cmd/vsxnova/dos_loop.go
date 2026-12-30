package main

import "go.one-one.info/vsxnova/vsx"

const maxDOSLoopDepth = 16

type dosLoop struct {
	parent            *dosLoop
	batch             *dosBatch
	variable, command string
	items             []string
	next              int
	excluded          map[dosLocation]bool
	global            *dosGlobal
	do                *dosDoBlock
}

func (d *dosShell) loopDepth() int {
	depth := 0
	for loop := d.loop; loop != nil; loop = loop.parent {
		depth++
	}
	return depth
}

func (d *dosShell) loopRestorations(suspended *dosLoop) dosRestorations {
	var restore dosRestorations
	for loop := d.loop; loop != nil && loop.batch == d.batch && loop != suspended; loop = loop.parent {
		restore = append(restore, d.popDOSLoop(loop))
	}
	return restore
}

func (d *dosShell) popDOSLoop(loop *dosLoop) vsx.DOSRestore {
	return func() (vsx.DOSRestoreWork, error) {
		d.loop = loop.parent
		if loop.do != nil {
			loop.batch.branches = loop.do.branches
		}
		if loop.global != nil {
			return loop.global.restore()
		}
		return nil, nil
	}
}

// An interrupt skips the rest of the outermost active DO block in this
// routine. A caller's suspended loop can resume after the routine returns.
func (d *dosShell) cancelLoopRestorations() dosRestorations {
	suspended := d.batch.suspendedLoop()
	for loop := d.loop; loop != nil && loop.batch == d.batch && loop != suspended; loop = loop.parent {
		if loop.do != nil {
			d.batch.position = loop.do.end + 1
		}
	}
	return d.loopRestorations(suspended)
}

func (d *dosShell) loopRestorationsForJump() dosRestorations {
	suspended := d.batch.suspendedLoop()
	var restore dosRestorations
	for loop := d.loop; loop != nil && loop.batch == d.batch && loop != suspended; loop = loop.parent {
		if block := loop.do; block != nil && d.batch.position >= block.start && d.batch.position <= block.end {
			break
		}
		restore = append(restore, d.popDOSLoop(loop))
	}
	return restore
}
