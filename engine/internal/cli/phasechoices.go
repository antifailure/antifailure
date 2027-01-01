package cli

import (
	"slices"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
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
	if (pgurl || len(p.Only) > 0) && slices.ContainsFunc(m.Checks, func(c schema.Check) bool {
		return c.Service != "" && (p.Checks == nil || slices.Contains(p.Checks, c.Name))
	}) {
		if pgurl {
			t.choose("Check the running copy", "the selected service needs its current database connection")
		} else {
			t.choose("Prepare the app copy", "the named check runs inside a service")
		}
		return true
	}
	return false
}

// phaseWork separates decisions from execution. Required work survives
// missing observations. Only the optional timing comparison can fall away.
type phaseWork struct {
	monitor, mask, drive, recordVisits bool
	explore, compare, access           bool
	migrate, load, faults              bool
}

func (t runTree) work(throwaway bool) phaseWork {
	p := t.plan
	work := phaseWork{
		explore:      t.run.Exploration != nil,
		compare:      p.App && len(p.Only) == 0,
		access:       p.App && len(p.Only) == 0 && env.HasAccessProbes(t.manifest),
		monitor:      p.App && len(p.Only) == 0,
		mask:         p.Masking,
		drive:        p.App && (!throwaway || t.run.Declared > 0 || len(t.manifest.Invariants) > 0),
		recordVisits: p.AutomaticLoad,
		migrate:      p.Migration,
		load:         p.Load && !p.AutomaticLoad,
		faults:       p.Faults,
	}
	if work.explore {
		t.choose("Explore configured goals before checking writes", "the browser may submit a form that changes the data")
	}
	if work.migrate {
		t.choose("Rehearse migrations", "the database needs to accept the selected changes")
	}
	if work.faults {
		t.choose("Reserve fault injection for last", "the earlier measurements need an undisturbed copy")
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
	if len(t.plan.Only) > 0 && t.plan.Feature == "" && !t.plan.workerOnly {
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

// trafficReason uses observations from the phases that finish after the
// command batch. Only the optional comparison depends on this decision.
func (t runTree) trafficReason(next followUp, faults, interfaceFailed bool) string {
	if next.skipTraffic != "" || !t.plan.AutomaticLoad {
		return next.skipTraffic
	}
	reason := ""
	switch {
	case faults:
		reason = "this run includes faults, which only hit the new copy"
	case t.run.Migration != nil && t.run.Migration.Interrupted:
		reason = "the migration rehearsal was interrupted"
	case interfaceFailed:
		reason = "the interface check could not finish"
	case t.run.Verification != nil && t.run.Verification.Unavailable != "":
		reason = "the starting data could not be verified"
	default:
		t.choose("Compare page timings", "the copy is ready for the optional traffic comparison")
		return ""
	}
	t.choose("Skip the optional traffic comparison", reason)
	return reason
}
