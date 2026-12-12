package cli

import (
	"context"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// checkAuthMail says, before a test run starts, that sign in mail does not
// leave an environment's Supabase branch.
//
// An application that signs users in by email sends a code or a magic link
// through its project's mailer. On a branch the mailer is pointed at a sink on
// purpose, so a test run can never send real mail through the project's own
// provider. The result is that a sign in code for a test user never arrives,
// and the person running the test finds out only when the sign in screen waits
// for a code that is not coming. This check states it up front, next to the
// webhook check, so the gap is read before anyone is stuck on it.
//
// It is informational and never a warning: the sink is the designed state, and
// the way through (a persona that logs in by session, or a branch with SMTP of
// its own) is in the remediation. A project that does not use a Supabase branch
// has no branch mailer to report on, so its result is a skip.
func checkAuthMail(_ context.Context, env *Env, _ Prober) CheckResult {
	r := CheckResult{Name: "Outbound auth mail"}
	path, err := manifest.Find(env.WorkDir)
	if err != nil {
		r.Status = CheckSkip
		r.Detail = "no manifest, so there is no database provider to read the mailer from"
		r.Remediation = "No action needed here; the manifest check above says what to do."
		return r
	}
	m, err := manifest.Load(path)
	if err != nil {
		r.Status = CheckSkip
		r.Detail = "not checked because the manifest did not load"
		r.Remediation = "No action needed here; the manifest check above says what to do."
		return r
	}
	return describeAuthMail(m)
}

// describeAuthMail is the pure half of checkAuthMail: the manifest is already
// read, so a test can pass any manifest without touching the disk.
func describeAuthMail(m *schema.Manifest) CheckResult {
	r := CheckResult{Name: "Outbound auth mail"}
	if m.Database == nil || m.Database.Provider != schema.DBSupabase {
		r.Status = CheckSkip
		r.Detail = "this project does not use a Supabase branch, so there is no branch mailer to report on"
		r.Remediation = "No action needed."
		return r
	}
	r.Status = CheckPass
	r.Detail = "off on an environment's Supabase branch: Antifailure points the branch's SMTP at a sink " +
		"so a test run can never send real mail through your project's provider. What is left is " +
		"Supabase's built-in mailer, which only delivers to your team's addresses, so a sign-in code " +
		"or magic link for a test user will not arrive."
	r.Remediation = "To exercise sign-in without mail, use login: session in the persona, or give the " +
		"branch SMTP of your own. See https://antifailure.dev/docs/guides/personas"
	return r
}
