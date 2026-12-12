package env

import (
	"context"
	"fmt"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// authSiteConfigurer is a database provider that can configure a branch's
// auth site URL and redirect allow list. Only a hosted Supabase branch can.
type authSiteConfigurer interface {
	ConfigureAuthSite(ctx context.Context, b provider.Branch, siteURL string) error
}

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
	msg := "the branch's sign in site address could not be set to the environment's own, so a sign in link may lead to the production site: " +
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
		o.progress("the branch's sign in site address is the environment's own, and the production mail provider is cleared from it (Supabase's built-in mailer, team addresses only, remains)")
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
	msg := "the branch's mail could not be switched away from production's provider, so the environment is being removed: " +
		o.opts.Redactor.String(cause.Error())
	o.progress(msg)
	o.emit(s, events.LevelWarn, events.Warning, msg)

	finish := "af down"
	if branch := o.Branch(); branch != "" {
		finish += " --branch " + shellQuote(branch)
	}
	td := o.teardown(ctx, s, o.envID, finish)
	o.progress(fmt.Sprintf("removed %d resources for this environment", td.Removed))
	if len(td.Pending) > 0 {
		o.progress(fmt.Sprintf("%d resources were not removed and are still recorded; run: %s", len(td.Pending), finish))
	}
	return cause
}
