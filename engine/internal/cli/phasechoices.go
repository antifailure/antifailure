package cli

import (
	"slices"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// setup is decided before looking for a running copy. A service check
// against pgurl needs the current container's login even with --only.
func (t runTree) setup(pgurl bool) bool {
	m, p := t.manifest, t.plan
	if m.ChecksOnly() {
		return false
	}
	if p.copyNeeded() {
		t.choose("Prepare the app copy", "the selected work depends on running services or their data")
		return true
	}
	if pgurl && slices.ContainsFunc(m.Checks, func(c schema.Check) bool {
		return c.Service != "" && (p.Checks == nil || slices.Contains(p.Checks, c.Name))
	}) {
		t.choose("Check the running copy", "the selected service needs its current database connection")
		return true
	}
	return false
}

// phaseWork separates decisions from execution. Required work survives
// missing observations. Only the optional timing comparison can fall away.
type phaseWork struct {
	monitor, mask, drive, recordVisits bool
	migrate, load, faults              bool
}

func (t runTree) work(throwaway bool) phaseWork {
	p := t.plan
	work := phaseWork{
		monitor:      p.App && len(p.Only) == 0,
		mask:         p.Masking,
		drive:        p.App && (!throwaway || t.run.Declared > 0 || len(t.manifest.Invariants) > 0),
		recordVisits: p.AutomaticLoad,
		migrate:      p.Migration,
		load:         p.Load && !p.AutomaticLoad,
		faults:       p.Faults,
	}
	if work.monitor {
		t.choose("Watch services during the run", "a successful client response can hide a service restart")
	}
	if work.mask {
		t.choose("Check the starting data", "tasks can change the rows that masking must cover")
	}
	if work.recordVisits {
		t.choose("Record visits", "a timing comparison needs pages used by this run")
	}
	return work
}

func (t runTree) afterChecks(next followUp, results []check.Result, stopped bool) followUp {
	if len(t.plan.Only) > 0 && t.plan.Feature == "" {
		return next
	}
	reason := ""
	switch {
	case stopped:
		reason = "a command could not finish"
	case slices.ContainsFunc(results, func(r check.Result) bool { return r.Verdict == check.VerdictFail }):
		reason = "a command check failed"
	case slices.ContainsFunc(results, func(r check.Result) bool { return r.Verdict == check.VerdictBlocked }):
		reason = "a command check lacks evidence"
	}
	if reason == "" {
		return next
	}
	if t.plan.AutomaticLoad && next.skipTraffic == "" {
		next.skipTraffic = reason
		t.choose("Skip the optional traffic comparison", reason)
	}
	if !next.queries && !t.plan.Migration && t.manifest.HasPostgres() && insights.Configure(t.manifest.Insights).Enabled {
		next.queries = true
		t.choose("Read query statistics after command checks", reason)
	}
	return next
}
