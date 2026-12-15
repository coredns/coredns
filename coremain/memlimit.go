package coremain

import (
	"errors"
	"runtime/debug"

	clog "github.com/coredns/coredns/plugin/pkg/log"

	"github.com/KimMachineGun/automemlimit/memlimit"
)

// setMemoryLimit sets GOMEMLIMIT to 90% of the cgroup memory limit unless
// GOMEMLIMIT is set. With only GOGC, the heap can reach twice the live data
// before a collection, enough to get OOM-killed under a container limit.
// AUTOMEMLIMIT=<ratio> changes the fraction; AUTOMEMLIMIT=off disables it.
func setMemoryLimit() {
	prev := debug.SetMemoryLimit(-1)
	limit, err := memlimit.Set()
	switch {
	case errors.Is(err, memlimit.ErrCgroupsNotSupported), errors.Is(err, memlimit.ErrNoCgroup):
		// Not on Linux, or not in a cgroup: there is no limit to derive one from.
	case err != nil:
		clog.Warningf("%v", err)
	case limit != prev: // unchanged when GOMEMLIMIT is set, AUTOMEMLIMIT=off, or there is no limit
		clog.Infof("Setting GOMEMLIMIT to %d bytes from the cgroup memory limit", limit)
	}
}
