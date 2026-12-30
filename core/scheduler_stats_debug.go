//go:build msxdebug

package msx

import (
	"fmt"
	"io"
	"time"

	"go.one-one.info/clock/mono"
	"go.one-one.info/pcm"
)

type schedulerStats struct{ data *SchedulerStats }

const schedulerStatsAvailable = true

// SchedulerStats measures a paced machine from its owning lane.
type SchedulerStats struct {
	budgets   [3]uint64
	refreshes [schedulerIORefresh8251 + 1]uint64
	held      uint64
	shortened uint64
	traps     uint64
	lateness  [schedulerSerialTXEnqueue + 1]schedulerLateness
}

var schedulerBoundsUS = [...]time.Duration{
	0, 1, 2, 4, 8, 16, 32, 64, 125, 250, 500, 1000, 2000, 4000, 8000, 16000, 32000, 64000, 128000, 256000, 512000, 1000000,
}

type schedulerLateness struct {
	counts [len(schedulerBoundsUS) + 1]uint64
	total  uint64
	max    time.Duration
}

func (l *schedulerLateness) observe(delay time.Duration) {
	bin := 0
	for bin < len(schedulerBoundsUS) && delay > schedulerBoundsUS[bin]*time.Microsecond {
		bin++
	}
	l.counts[bin]++
	l.total++
	l.max = max(l.max, delay)
}

func (l *schedulerLateness) upperBound(percent uint64) time.Duration {
	rank := (l.total*percent + 99) / 100
	for bin, count := range l.counts[:len(schedulerBoundsUS)] {
		if rank <= count {
			return schedulerBoundsUS[bin] * time.Microsecond
		}
		rank -= count
	}
	return l.max
}

func (m *Machine) SetSchedulerStats(stats *SchedulerStats) {
	m.schedulerStats.data = stats
}

func (m *Machine) recordSchedulerEvent(event schedulerEvent, due uint64) {
	stats, q := m.schedulerStats.data, m.hostIO
	if stats == nil || q == nil || q.clock == nil {
		return
	}
	now := q.clock(mono.Mark())
	delta := max(due, now) - due
	ns := pcm.MulDiv64(delta, MasterClockDenominator*uint64(time.Second), MasterClockNumerator)
	stats.lateness[event].observe(time.Duration(ns))
}

func (m *Machine) recordSchedulerBudget(target, device, host uint64) {
	stats := m.schedulerStats.data
	if stats == nil {
		return
	}
	switch {
	case host <= min(target, device):
		stats.budgets[2]++
	case device <= target:
		stats.budgets[1]++
	default:
		stats.budgets[0]++
	}
	if m.cpuExecutionHeld() {
		stats.held++
	}
}

func (m *Machine) recordSchedulerSlice(originalLimit uint64, trap bool) {
	stats := m.schedulerStats.data
	if stats == nil {
		return
	}
	if m.schedule.limit < originalLimit {
		stats.shortened++
	}
	if trap {
		stats.traps++
	}
}

func (m *Machine) recordSchedulerIORefresh(source schedulerIORefresh) {
	if stats := m.schedulerStats.data; stats != nil {
		stats.refreshes[source]++
	}
}

// Report prints wall-clock lateness at field completion, UART service and
// worker delivery. The worker's completion timestamp is the deadline for
// delivery. Percentiles are upper bounds from fixed histogram bins.
func (s *SchedulerStats) Report(w io.Writer) {
	fmt.Fprintf(w, "scheduler budgets target=%d device=%d host=%d held=%d shortened=%d traps=%d\n",
		s.budgets[0], s.budgets[1], s.budgets[2], s.held, s.shortened, s.traps)
	fmt.Fprintf(w, "scheduler slice-refresh full=%d ym3802=%d i8251=%d\n",
		s.refreshes[schedulerIORefreshAll], s.refreshes[schedulerIORefreshYM3802], s.refreshes[schedulerIORefresh8251])
	for id, name := range [...]string{
		"field", "uart-rx", "uart-tx", "storage", "host-task",
		"uart-tx-write", "uart-tx-complete", "uart-tx-enqueue",
	} {
		l := &s.lateness[id]
		if l.total == 0 {
			fmt.Fprintf(w, "scheduler %s count=0\n", name)
			continue
		}
		fmt.Fprintf(w, "scheduler %s count=%d p95<=%s p99<=%s max=%s\n",
			name, l.total, l.upperBound(95), l.upperBound(99), l.max)
	}
}
