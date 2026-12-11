package env

import (
	"context"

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
// sign in link made later must lead to the environment, not production. A
// failure here is degraded, not fatal: the environment is running and can be
// browsed, only the sign in redirect is affected.
func (o *Orchestrator) applyAuthSite(ctx context.Context, s *session, result *Result, siteURL string) {
	done, aerr := o.configureAuthSite(ctx, s, siteURL)
	if aerr != nil {
		o.recordAuthSiteFailure(s, result, aerr)
	} else if done {
		o.progress("the branch's sign in site address is the environment's own, and its outbound auth mail is switched off")
	}
}
