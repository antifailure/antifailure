package env

import (
	"context"
	"fmt"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// authSiteConfigurer is a database provider that can configure a branch's
// auth site URL and redirect allow list. Only a hosted Supabase branch can.
type authSiteConfigurer interface {
	ConfigureAuthSite(ctx context.Context, b provider.Branch, siteURL string) error
}

// authMailClearer is a database provider that can remove the production mail
// provider from a branch. Only a hosted Supabase branch has one to remove.
type authMailClearer interface {
	ClearAuthMail(ctx context.Context, b provider.Branch) error
}

// clearMailOnBranch removes the production mail provider from b, the branch the
// database provider has just returned for this environment. Every path that
// starts services or runs commands against a branch calls it right after the
// branch is returned and before anything else touches the branch. Each call
// site says what happens to the environment on failure: Up (through
// prepareDatabases, which returns a mailClearRefusal) and the rolling check
// tear it down, and the verification, publish and rehearsal paths remove the
// branch they made.
//
// The branch is passed in, not looked up again. A lookup in the journal can
// come back empty, and an empty answer used to mean "nothing to clear", which
// let a branch with production's mail provider through. A provider with the
// capability and a branch with no reference is now refused with AF-DB-050.
//
// It returns nil when there is nothing to clear: the provider has no such
// capability (Docker, or a database with no mail). Any other error is fatal,
// not degraded, and it carries AF-DB-050 with a fixed reason so no provider
// text reaches the terminal, the error or the event stream.
//
// Security self-review, guarantee by guarantee, with the test that guards it:
//   - A failed clear is fatal and the caller removes the branch or environment.
//     Guarded by TestClearMailOnBranch_AFailedClearIsFatalAndIsReturnedUnchanged and, for the whole
//     path, by the ordering tests in clearmail_order_internal_test.go.
//   - A failure with no code becomes AF-DB-050 with a fixed reason, and the
//     provider's text reaches neither the error nor progress. Guarded by
//     TestClearMailOnBranch_AnUncodedFailureBecomesAFDB050WithoutProviderText.
//   - A branch with no provider reference is refused, not skipped, when the
//     provider can clear mail. Guarded by TestClearMailOnBranch_AnEmptyReferenceIsRefusedNotSkipped
//     and by the ordering test that starts with an empty reference.
//   - The clear does not depend on the site address, so an empty one cannot skip
//     it. Guarded by TestClearMailOnBranch_AnEmptySiteURLStillClears.
//   - A provider without the capability is left alone, with no error. Guarded by
//     TestClearMailOnBranch_AProviderWithoutTheCapabilityIsNotAnError and by the
//     ordering test for a provider without the capability.
//   - Production is never touched: the provider refuses the project ref and the
//     default row with AF-DB-048 and sends no request. Guarded by
//     TestClearBranchMail_RefusesProductionWithoutAPatch (internal/db/supabase).
//   - The read back must show the mail cleared before the call returns success.
//     The provider does the read back inside ClearAuthMail. Guarded by the
//     PatchAuthSite read back tests in internal/db/supabase, and by the
//     ordering tests here, which refuse to start when the read back differs.
//   - Ordering: for Up, the clear is recorded in the database phase, after the
//     branch is returned and before the datastores, the platform values, every
//     build and every start. On the previous release path it is recorded before
//     the migrations, the personas, the platform rebuild and the runtime start.
//     A refused clear in Up starts nothing and removes the environment, with the
//     coded error unchanged. Guarded by clearmail_order_internal_test.go,
//     clearmail_prepare_internal_test.go, and by the wiring test in
//     clearbranchmail_wiring_test.go, which fails if a branch-taking path has
//     no clear call or the clear moves after the phase it must precede.
//
// NOT covered by a test in this package, and not guaranteed by this code alone:
//   - Supabase's built-in mailer stays on. It is not under af's control, it
//     delivers only to the team's addresses, and it is rate limited.
//   - Mail sent in the window between the branch being created and this clear
//     is not stopped by this code. The database phase creates the branch and
//     makes no service call in between; the code paths were read, not run
//     against a live Supabase project.
//   - A clear that succeeds is not re-checked after the services start.
//   - The rehearsal, golden verify and golden publish clears are guarded by the
//     structural wiring test only. No test here runs those three paths with a
//     fake that records the clear's order.
//   - A datastore branch (datastores.go) is not cleared: it is made by a
//     datastore provider, not the database provider, and no service of this
//     environment reads its mail settings.
func (o *Orchestrator) clearMailOnBranch(ctx context.Context, s *session, b provider.Branch) error {
	cl, ok := s.dbProv.(authMailClearer)
	if !ok {
		return nil
	}
	if b.ProviderRef == "" {
		return aferrors.Coded(aferrors.AFDB050, "reason", "the branch has no reference to clear its mail provider by")
	}
	// This changes the database, so it must not be production.
	if err := o.notProduction(ctx, s, b); err != nil {
		return err
	}
	err := cl.ClearAuthMail(ctx, b)
	if err == nil {
		o.progress("the production mail provider is cleared from the branch")
		return nil
	}
	if codeOf(err) == "" {
		err = aferrors.Coded(aferrors.AFDB050, "reason", "the branch's mail provider could not be cleared")
	}
	return err
}

// mailClearRefusal is the error prepareDatabases returns when clearMailOnBranch
// refuses. It exists so that Up can tell a refused clear, which removes the
// environment, from every other prepare failure, which does not. It wraps the
// coded error unchanged, so errors.As and the AF-DB-050 lookup still reach it
// and the exit code and the message the user sees are the same as before.
type mailClearRefusal struct{ err error }

func (e *mailClearRefusal) Error() string { return e.err.Error() }

func (e *mailClearRefusal) Unwrap() error { return e.err }

// configureAuthSite sets the environment branch's auth site URL and redirect
// allow list to the environment's own address. It returns (true, nil) on
// success, (false, nil) when there is nothing to do, and (true, err) when the
// provider implements the capability but the call fails. The error is never
// fatal to af up; the caller records it as degraded.
func (o *Orchestrator) configureAuthSite(ctx context.Context, s *session, siteURL string) (done bool, err error) {
	if siteURL == "" {
		return false, nil
	}
	cfg, ok := s.dbProv.(authSiteConfigurer)
	if !ok {
		return false, nil
	}
	b := o.environmentBranch(ctx, s)
	if b.ProviderRef == "" {
		return false, nil
	}
	if err := cfg.ConfigureAuthSite(ctx, b, siteURL); err != nil {
		return true, err
	}
	return true, nil
}

// recordAuthSiteFailure says, three ways, that the branch's sign in site
// address could not be set to the environment's own: a progress line, a
// warning event, and the result's Degraded list. It is modeled on
// recordPersonaFailure. The error is redacted so no secret leaks into logs
// or artifacts.
func (o *Orchestrator) recordAuthSiteFailure(s *session, result *Result, err error) {
	msg := "the branch's sign in site address could not be set to the app copy's own, so a sign in link may lead to the production site: " +
		o.opts.Redactor.String(err.Error())
	o.progress(msg)
	o.emit(s, events.LevelWarn, events.Warning, msg)
	result.Degraded = append(result.Degraded, msg)
}

// applyAuthSite configures the branch's auth site URL to the environment's
// own address once the services are up and before any account is created. A
// sign in link made later must lead to the environment, not production. Most
// failures here are degraded, not fatal: the environment is running and can be
// browsed, only the sign in redirect is affected.
//
// The exception is AF-DB-050: the branch's mail is still on production's
// provider, so a live production mail relay would stay reachable from the
// branch. That case tears the environment down and returns the coded error.
func (o *Orchestrator) applyAuthSite(ctx context.Context, s *session, result *Result, siteURL string) error {
	done, aerr := o.configureAuthSite(ctx, s, siteURL)
	switch {
	case aerr == nil && done:
		o.progress("the database's sign in site address is the app copy's own; the production mail provider was cleared before the services started (Supabase's built-in mailer, team addresses only, remains)")
	case aerr != nil && codeOf(aerr) == aferrors.AFDB050:
		return o.removeAfterMailRefusal(ctx, s, aerr)
	case aerr != nil:
		o.recordAuthSiteFailure(s, result, aerr)
	}
	return nil
}

// removeAfterMailRefusal is the fatal half of applyAuthSite. It says why, once
// as a progress line and once as a warning event, both redacted, then tears the
// environment down and returns the original coded error so the exit code and
// the next step come from the catalog.
func (o *Orchestrator) removeAfterMailRefusal(ctx context.Context, s *session, cause error) error {
	return o.removeAfter(ctx, s, cause, "the branch's mail could not be switched away from production's provider")
}

// lateLimit bounds what must still be done to an environment after the run was stopped.
const lateLimit = 5 * time.Minute

// removeAfter removes an environment that must not stay, and says why. It does so also
// when the run was cancelled, because the environment is there all the same.
func (o *Orchestrator) removeAfter(ctx context.Context, s *session, cause error, why string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lateLimit)
	defer cancel()
	msg := why + ", so the app copy is being removed: " + o.opts.Redactor.String(cause.Error())
	o.progress(msg)
	o.emit(s, events.LevelWarn, events.Warning, msg)

	finish := "af down"
	if branch := o.Branch(); branch != "" {
		finish += " --branch " + shellQuote(branch)
	}
	td := o.teardown(ctx, s, o.envID, finish)
	o.progress(fmt.Sprintf("removed %d resources for this app copy", td.Removed))
	if len(td.Pending) > 0 {
		o.progress(fmt.Sprintf("%d resources were not removed and are still recorded; run: %s", len(td.Pending), finish))
	}
	return o.withHeld(cause, td)
}
