package env

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// publicKeyer is a database provider that can return the branch's publishable
// key and base URL for verifying a sign in code. Only a hosted Supabase branch
// can.
type publicKeyer interface {
	AuthPublic(ctx context.Context, b provider.Branch) (string, secrets.Value, error)
}

// sessionDeps carries the dependencies for personaSession, allowing tests to
// override the redirect function and issue deps.
type sessionDeps struct {
	redirect func(ctx context.Context) (string, error)
	issue    issueDeps
}

// PersonaSession makes a persona's session by minting a sign in code against
// the branch's auth, verifying it, and building the SessionBundle the
// application's auth library expects.
//
// The persona must be declared in the manifest with login: session. The
// environment's database provider must implement authAdminer and publicKeyer
// (a hosted Supabase branch). Each step fails closed with a plain error that
// names the PERSONA NAME (from the manifest, not the address) and never a
// code, token, key, or address.
func (o *Orchestrator) PersonaSession(ctx context.Context, name string, timeout time.Duration) (personas.SessionBundle, error) {
	// Default timeout to 90 seconds when zero.
	if timeout == 0 {
		timeout = 90 * time.Second
	}

	d := o.issueDepsFor(ctx)
	deps := sessionDeps{
		redirect: o.environmentURL,
		issue:    d,
	}
	return o.personaSession(ctx, nil, deps, name, timeout)
}

// personaSession is the internal implementation, split out so tests can
// provide a fake redirect function and issue deps without a running environment.
func (o *Orchestrator) personaSession(ctx context.Context, s *session, deps sessionDeps, name string, timeout time.Duration) (personas.SessionBundle, error) {
	// a) Find the persona by Name in the manifest.
	var persona schema.Persona
	found := false
	for _, p := range o.opts.Manifest.Personas {
		if p.Name == name {
			persona = p
			found = true
			break
		}
	}
	if !found {
		return personas.SessionBundle{}, fmt.Errorf("no test user named %s is declared", name)
	}

	// The persona must use login: session.
	if persona.Login != schema.LoginSession {
		return personas.SessionBundle{}, fmt.Errorf("the test user %q does not sign in with a session the app copy makes (its login is %s)", name, persona.Login)
	}

	// b) Open a reading session if not provided; the database provider must
	// implement authAdminer and publicKeyer.
	if s == nil {
		var err error
		s, err = o.openReading(ctx)
		if err != nil {
			return personas.SessionBundle{}, err
		}
		defer s.close()
	}

	// Check that the provider implements both authAdminer and publicKeyer.
	_, okAdmin := s.dbProv.(authAdminer)
	_, okPublic := s.dbProv.(publicKeyer)
	if !okAdmin || !okPublic {
		return personas.SessionBundle{}, errors.New("this app copy's database cannot make a session for a test user: only a hosted Supabase branch can")
	}

	// c) Get the environment's own address (used only for the "is the
	// environment running" check via issueCode).
	var redirect string
	var err error
	if deps.redirect != nil {
		redirect, err = deps.redirect(ctx)
	} else {
		redirect, err = o.environmentURL(ctx)
	}
	if err != nil {
		return personas.SessionBundle{}, err
	}
	// We only need redirect for the early environment check; discard it to
	// avoid an unused variable.
	_ = redirect

	// d) Get a freshly minted code. Use the highest Seq currently visible as since.
	var sinceVal uint64
	if deps.issue.captured != nil {
		captured, err := deps.issue.captured(ctx, 200)
		if err != nil {
			return personas.SessionBundle{}, err
		}
		minted := o.readMinted()
		for _, m := range captured {
			if m.Seq > sinceVal {
				sinceVal = m.Seq
			}
		}
		for _, m := range minted {
			if m.Seq > sinceVal {
				sinceVal = m.Seq
			}
		}
	}

	issueDeps := deps.issue
	if issueDeps.captured == nil {
		issueDeps = o.issueDepsFor(ctx)
	}
	msg, err := o.issueCode(ctx, issueDeps, persona.Email, sinceVal, true, true, timeout)
	if err != nil {
		return personas.SessionBundle{}, err
	}
	if msg.Code == "" && msg.Link() == "" {
		return personas.SessionBundle{}, errors.New("the branch's sign-in service made neither a code nor a link for the test user")
	}

	// e) Verify the code using the branch's publishable key.
	// Use the same branch reference that mintFor uses (from the journal).
	branch := o.branchFor(ctx, s, o.envID)

	// Get the admin base URL (for VerifyCode endpoint) and the public base URL
	// (for BuildSessionBundle key derivation) plus the publishable key.
	adminBase, _, err := s.dbProv.(authAdminer).AuthAdmin(ctx, branch)
	if err != nil {
		return personas.SessionBundle{}, fmt.Errorf("getting the branch's admin URL: %w", err)
	}
	publicBase, publicKey, err := s.dbProv.(publicKeyer).AuthPublic(ctx, branch)
	if err != nil {
		return personas.SessionBundle{}, fmt.Errorf("getting the branch's publishable key: %w", err)
	}

	// Register the public key so it never appears in errors.
	o.opts.Redactor.Register(publicKey.Reveal())

	// VerifyCode calls the verify endpoint at the admin base URL (in production
	// this is the same as the public base; in tests the fake serves both from
	// the httptest server).
	sessionBytes, err := personas.VerifyCode(ctx, nil, adminBase, publicKey, persona.Email, msg.Code)
	if err != nil {
		return personas.SessionBundle{}, fmt.Errorf("verifying the sign in code for test user %q: %w", name, err)
	}

	// Register the session bytes and the code so they never appear in errors.
	o.opts.Redactor.Register(string(sessionBytes))
	o.opts.Redactor.Register(msg.Code)

	// f) Determine session storage.
	storage := persona.SessionStorage
	if storage == "" {
		dirs := []string{o.opts.Root}
		for _, svc := range o.opts.Manifest.Services {
			dirs = append(dirs, filepath.Join(o.opts.Root, svc.Path))
		}
		storage, err = personas.DetectSessionStorage(dirs)
		if err != nil {
			return personas.SessionBundle{}, err
		}
	}

	// g) Build the session bundle using the branch's public base URL (from
	// AuthPublic), not the environment's address. The storage key is
	// derived from the branch's host label (e.g. "sb-abcdefghijklmnopqrst-auth-token"),
	// which is what the application's auth library reads.
	bundle, err := personas.BuildSessionBundle(publicBase, storage, sessionBytes)
	if err != nil {
		return personas.SessionBundle{}, fmt.Errorf("building the session bundle for test user %q: %w", name, err)
	}

	// h) The session bytes and code are already registered with the redactor above.
	// The minted message is persisted by issueCode; we do not write the session
	// or code to progress output, the journal, or the minted file beyond what
	// issueCode already persists.

	return bundle, nil
}
