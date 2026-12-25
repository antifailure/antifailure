// Package freecpu says how many processors a run may count on.
package freecpu

import (
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Count is how many processors nothing else is using.
//
// GOMAXPROCS honours a container's own limit, which NumCPU does not. It says
// nothing about the neighbours: on a machine that runs twelve jobs at once,
// each of them is told about all of its processors. With two pull requests on it, three environments
// for one of them left the others' tests short, and four that watch the clock
// failed. So what the machine is already doing comes off first.
func Count() int {
	limit := runtime.GOMAXPROCS(0)
	if limit < runtime.NumCPU() {
		// A limit of its own, so the machine's load is not this run's to count.
		return limit
	}
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return limit
	}
	return free(limit, string(raw))
}

// free takes the load of the last minute off. A line it cannot read is no
// reason to run slower than before, so it takes nothing off.
func free(cpus int, loadavg string) int {
	first, _, _ := strings.Cut(loadavg, " ")
	load, err := strconv.ParseFloat(first, 64)
	if err != nil || load < 0 {
		return cpus
	}
	return max(0, cpus-int(math.Ceil(load)))
}
