//go:build !msxdebug

package main

import "flag"

type debugOptions struct{}
type schedulerDiagnostics struct{}

func addDebugFlags(*flag.FlagSet, *options) {}

func (*frontendMachine) attachSchedulerStats() {}
func (*frontendMachine) reportSchedulerStats() {}
