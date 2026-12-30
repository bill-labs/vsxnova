// SPDX-License-Identifier: GPL-3.0-or-later
//go:build msxqt

package main

import (
	"errors"

	"go.one-one.info/vsxnova/internal/localize"
)

type qtMediaJob struct {
	work                       qtMediaWork
	generation                 uint64
	disk, remember             bool
	creationDone               chan struct{}
	commitDone                 chan struct{}
	commitErr                  error
	releaseCPU                 func()
	ready, finished, restarted bool
	err                        error
}

// Queue preparation without lending the worker access to the running machine.
// The guest lock serializes both publication and the later device switch.
func (g *qtGuest) startMediaJob(action, kind string, slot int, path string, writable bool, partition uint32, remember bool) (bool, error) {
	if g.mediaJob != nil {
		return false, localize.New("Wait for the current media change to finish.")
	}
	var save qtMediaPersistence
	if remember {
		save = g.saveMedia
	}
	work, err := g.session.planQtMedia(action, kind, slot, path, writable, partition, save)
	if err != nil || work.install == nil {
		return false, err
	}
	ctx := g.session.ctx
	job := &qtMediaJob{work: work, generation: g.mediaGeneration, remember: remember, disk: diskMedia(kind) && action != "inspect-image"}
	g.mediaJob = job
	if work.prepare == nil {
		job.ready = true
		g.notify()
		return true, nil
	}
	if action == "create" {
		job.creationDone = make(chan struct{})
	}
	go func() {
		if job.creationDone != nil {
			defer close(job.creationDone)
		}
		err := ctx.Err()
		if err == nil {
			err = work.prepare()
		}
		if err != nil && work.discard != nil {
			err = errors.Join(err, work.discard())
			work.discard = nil
		}
		g.mu.Lock()
		if g.mediaJob == job && ctx.Err() == nil {
			job.work, job.err, job.ready = work, err, true
			g.notify()
			g.mu.Unlock()
			return
		}
		g.mu.Unlock()
		if work.discard != nil {
			_ = work.discard()
		}
	}()
	return true, nil
}

func (g *qtGuest) installPreparedMedia() {
	job := g.mediaJob
	if job == nil || !job.ready || job.finished {
		return
	}
	if g.session.ctx.Err() != nil {
		return
	}
	if job.commitDone != nil {
		select {
		case <-job.commitDone:
			g.completeMediaJob(job, job.commitErr, false)
		default:
		}
		return
	}
	err := job.err
	if err == nil && job.generation != g.mediaGeneration {
		err = localize.New("The machine was reset during media preparation. Try again.")
	}
	if err == nil && (job.disk || job.work.beginCommit != nil) && g.session.machine.HostIOPending() {
		if !g.paused {
			if job.releaseCPU == nil {
				job.releaseCPU = g.session.machine.HoldCPU()
			}
			return
		}
		err = localize.New("The disk is busy. Resume the machine and try again.")
	}
	if err == nil && job.work.beginCommit != nil {
		var commit func() error
		commit, err = job.work.beginCommit()
		if err == nil && commit != nil {
			if job.releaseCPU == nil {
				job.releaseCPU = g.session.machine.HoldCPU()
			}
			job.commitDone = make(chan struct{})
			go func() {
				job.commitErr = commit()
				close(job.commitDone)
				g.notify()
			}()
			return
		}
	}
	g.completeMediaJob(job, err, false)
}

func (g *qtGuest) completeMediaJob(job *qtMediaJob, err error, stopping bool) {
	if job.releaseCPU != nil {
		defer job.releaseCPU()
		job.releaseCPU = nil
	}
	if err == nil {
		err = job.work.install()
		if !stopping {
			job.restarted, err = g.finishMediaChange(err)
		}
	}
	if job.work.discard != nil {
		err = errors.Join(err, job.work.discard())
	}
	job.err, job.finished = err, true
}

func (job *qtMediaJob) committing() bool {
	return job != nil && job.commitDone != nil && !job.finished
}

// Shutdown joins any irreversible handoff before closing devices. It still
// publishes a committed replacement for ownership, but skips its reset.
// The machine lane owns mu on entry and exit.
func (g *qtGuest) drainMediaCommit() error {
	job := g.mediaJob
	if !job.committing() {
		if job != nil && job.releaseCPU != nil {
			job.releaseCPU()
			job.releaseCPU = nil
		}
		return nil
	}
	g.mu.Unlock()
	<-job.commitDone
	g.mu.Lock()
	g.completeMediaJob(job, job.commitErr, true)
	return job.err
}

func (job *qtMediaJob) close() error {
	if job == nil {
		return nil
	}
	if job.creationDone != nil {
		<-job.creationDone
	}
	if job.ready && !job.finished && job.work.discard != nil {
		return job.work.discard()
	}
	return nil
}
