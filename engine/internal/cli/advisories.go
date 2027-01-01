package cli

import (
	"context"
	"errors"

	"github.com/antifailure/antifailure/engine/internal/advisories"
	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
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
//
// The base that GitHub records in the event goes stale as soon as the target branch
// moves, while the checkout is the change merged into the new tip. Measured from the
// recorded one, everything others merged since looks like a part of this change. In a
// checkout without the history nothing could be compared at all. So the target branch
// itself comes first, where it is here and shares a commit with the change.
func baseCommit(ctx context.Context, e *Env) (string, error) {
	pr, err := ghevent.Read(e.Getenv)
	if err != nil || (pr != nil && !fullHash.MatchString(pr.BaseSHA)) {
		return "", errors.New("GitHub did not give a usable base commit")
	}
	if pr != nil {
		if target := codehost.Read(e.Getenv).Base; target != "" {
			ref := change.FullBranch("origin/" + target)
			if _, err := projectgit.Output(ctx, e.WorkDir, "merge-base", ref, "HEAD"); err == nil {
				return ref, nil
			}
		}
		return pr.BaseSHA, nil
	}
	return change.ResolveBase(ctx, e.WorkDir, e.Getenv)
}
