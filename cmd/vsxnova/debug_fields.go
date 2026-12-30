//go:build msxdebug

package main

import (
	"flag"
	"os"

	msx "go.one-one.info/vsxnova/core"
)

type debugOptions struct {
	schedulerStats bool
}

type schedulerDiagnostics struct {
	stats *msx.SchedulerStats
}

func addDebugFlags(flags *flag.FlagSet, opts *options) {
	flags.IntVar(&opts.fields, "fields", 0, "Exit after the specified number of video fields")
	flags.BoolVar(&opts.schedulerStats, "scheduler-stats", false, "Report scheduler deadlines and host lateness on exit")
}

func (f *frontendMachine) attachSchedulerStats() {
	if !f.session.opts.schedulerStats {
		return
	}
	if f.stats == nil {
		f.stats = &msx.SchedulerStats{}
	}
	f.session.machine.SetSchedulerStats(f.stats)
}

func (f *frontendMachine) reportSchedulerStats() {
	if f.stats != nil {
		f.stats.Report(os.Stderr)
	}
}
