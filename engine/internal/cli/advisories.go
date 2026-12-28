package cli

import (
	"context"
	"errors"

	"github.com/antifailure/antifailure/engine/internal/advisories"
	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

// vulnerablePackageFindings looks for packages with a known vulnerability in
// the lockfiles.
//
// Like the search for leaked keys it needs only the files, so af ci calls it
// before the environment starts and a run that never gets one still reports it.
func vulnerablePackageFindings(ctx context.Context, e *Env, gate report.Policy, run *report.Run) []report.Finding {
	fam := advisories.New(e.WorkDir, advisories.Options{
		Note: func(note string) { run.Notes = append(run.Notes, note) },
		Base: func(ctx context.Context) (string, error) { return baseCommit(ctx, e) },
	})
	reg := security.NewRegistry()
	reg.Register(fam)
	found, err := fam.Probe(ctx, security.Input{Policy: resolveSecurityPolicy(gate, reg), Clock: e.Clock})
	if err != nil {
		run.Notes = append(run.Notes, "the search for vulnerable packages did not finish: "+err.Error())
	}
	return found
}

// baseCommit is what the change is measured from. A local branch may have moved
// since the pull request opened.
func baseCommit(ctx context.Context, e *Env) (string, error) {
	pr, err := ghevent.Read(e.Getenv)
	if err != nil || (pr != nil && !fullHash.MatchString(pr.BaseSHA)) {
		return "", errors.New("GitHub did not give a usable base commit")
	}
	if pr != nil {
		return pr.BaseSHA, nil
	}
	return change.ResolveBase(ctx, e.WorkDir, e.Getenv)
}
