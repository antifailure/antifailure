package detect

import (
	"context"
	"fmt"
	"strings"
)

// KindEmailCodeSignIn is a finding that the application signs people in with a
// code or link mailed to them, through Supabase Auth.
const KindEmailCodeSignIn Kind = "email_code_signin"

// KindPasswordSignIn is a finding that the application also signs people in
// with a password, which is the persona login that needs no mail at all.
const KindPasswordSignIn Kind = "password_signin"

// EmailCodeAnalyzer reads the application's source for how it signs somebody in.
//
// It exists because a persona that signs in with a password cannot work against
// an application with no password form, and the fifth Posthouse proof's
// application signs in only by an emailed code: its personas were drafted as
// passwords, so the runner never found the field it was looking for. The
// signals are the supabase-js and supabase-py calls, whose names are not used
// for anything else.
type EmailCodeAnalyzer struct{}

// Name identifies the analyzer.
func (*EmailCodeAnalyzer) Name() string { return "emailcode" }

var emailCodeCalls = []string{"signInWithOtp", "sign_in_with_otp", "signInWithOTP"}
var passwordCalls = []string{"signInWithPassword", "sign_in_with_password"}
var codeSourceExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".dart", ".swift", ".kt", ".vue", ".svelte"}

// Analyze reports each way the source signs somebody in by mail or password.
func (a *EmailCodeAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	var code, password string
	for _, ext := range codeSourceExtensions {
		for _, p := range r.WithExtension(ext) {
			if strings.Contains(p, "node_modules/") || strings.Contains(p, "/test") || strings.Contains(p, ".test.") {
				continue
			}
			body, ok := r.ReadString(p)
			if !ok {
				continue
			}
			if code == "" && mentionsAny(body, emailCodeCalls) && usesEmail(body) {
				code = p
			}
			if password == "" && mentionsAny(body, passwordCalls) {
				password = p
			}
		}
	}
	var out []Finding
	if code != "" {
		extra := map[string]string{}
		if route := SignInRoute(r, code); route != "" {
			extra["route"] = route
		}
		if storage := detectSessionStorageFromDeps(r); storage != "" {
			extra["storage"] = storage
		}
		out = append(out, Finding{
			Kind: KindEmailCodeSignIn, Subject: "supabase-otp", Value: "email_code",
			Confidence: High, Evidence: code,
			Detail:   fmt.Sprintf("%s asks Supabase Auth to mail a sign in code or link.", code),
			Analyzer: a.Name(),
			Extra:    extra,
		})
	}
	if password != "" {
		out = append(out, Finding{
			Kind: KindPasswordSignIn, Subject: "supabase-password", Value: "password",
			Confidence: High, Evidence: password,
			Detail:   fmt.Sprintf("%s signs in with a password.", password),
			Analyzer: a.Name(),
		})
	}
	return out, nil
}

func mentionsAny(body string, names []string) bool {
	for _, n := range names {
		if strings.Contains(body, n) {
			return true
		}
	}
	return false
}

// usesEmail separates the email flow from a phone one: signInWithOtp takes
// either, and a code sent by sms is a different persona login.
func usesEmail(body string) bool {
	return strings.Contains(strings.ToLower(body), "email")
}

// detectSessionStorageFromDeps checks the repository's package.json files
// (root and one level of subdirectories) for Supabase auth library dependencies
// and returns the session storage mode: "cookie" for @supabase/ssr or auth helpers,
// "local_storage" for @supabase/supabase-js only, or "" if none found.
func detectSessionStorageFromDeps(r *Repo) string {
	deps := collectDependencies(r)
	// Check for cookie-based libraries first (they take precedence)
	cookieLibs := map[string]bool{
		"@supabase/ssr":                    true,
		"@supabase/auth-helpers-nextjs":    true,
		"@supabase/auth-helpers-sveltekit": true,
		"@supabase/auth-helpers-remix":     true,
	}
	hasSupabaseJS := false
	for name := range deps {
		if cookieLibs[name] {
			return "cookie"
		}
		if name == "@supabase/supabase-js" {
			hasSupabaseJS = true
		}
	}
	if hasSupabaseJS {
		return "local_storage"
	}
	return ""
}
