// SPDX-License-Identifier: GPL-3.0-or-later
//go:build msxqt

package main

import (
	"go.one-one.info/vsxnova/internal/localize"
	"maps"
	"slices"
)

type qtDiskJob struct {
	done     chan struct{}
	readOnly bool
	result   map[string]any
	err      error
}

// Disk operations use a snapshot and return file information to the editor.
// The editor applies drive assignments after the user accepts them.
func (d *qtDesktop) startDiskJob(action, key, path, payload string) map[string]any {
	draft := *d.draft
	draft.Values = maps.Clone(draft.Values)
	draft.regionDefaults = maps.Clone(draft.regionDefaults)
	draft.SoundFonts = slices.Clone(draft.SoundFonts)
	draft.EthernetForwards = slices.Clone(draft.EthernetForwards)
	worker := qtDesktop{draft: &draft, locale: d.locale}
	job := &qtDiskJob{
		done: make(chan struct{}), readOnly: action == "machine-draft-image-layout",
	}
	d.diskJob = job
	go func() {
		defer close(job.done)
		job.result, job.err = worker.draftDiskAction(action, key, path, payload)
	}()
	return map[string]any{"Pending": true}
}

func (d *qtDesktop) diskJobResult() (map[string]any, error) {
	job := d.diskJob
	if job == nil {
		return nil, localize.New("There is no pending disk operation.")
	}
	select {
	case <-job.done:
		d.diskJob = nil
		return job.result, job.err
	default:
		return map[string]any{"Pending": true}, nil
	}
}

func (d *qtDesktop) cancelDiskRead() {
	if d.diskJob != nil && d.diskJob.readOnly {
		// The operating system may still be completing the read. The worker
		// only holds its own snapshot, so its result can simply be discarded.
		d.diskJob = nil
	}
}

func (d *qtDesktop) waitForDiskWrite() {
	if d.diskJob != nil && !d.diskJob.readOnly {
		<-d.diskJob.done
	}
}
