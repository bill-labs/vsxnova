//go:build !msxdebug

package msx

type schedulerStats struct{}

const schedulerStatsAvailable = false

func (*Machine) recordSchedulerEvent(schedulerEvent, uint64)  {}
func (*Machine) recordSchedulerBudget(uint64, uint64, uint64) {}
func (*Machine) recordSchedulerSlice(uint64, bool)            {}
func (*Machine) recordSchedulerIORefresh(schedulerIORefresh)  {}
