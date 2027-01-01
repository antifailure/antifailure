package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// TestPersonasSignInSessionDraft_WithSupabaseProject tests that when a
// repository has a Supabase project (supabase/config.toml) and an email code
// sign in, the drafted personas use login: session with session_storage from
// the detected Supabase library dependencies.
func TestPersonasSignInSessionDraft_WithSupabaseProject(t *testing.T) {
	t.Parallel()

	baseWithSSG := map[string]string{
		"package.json":              `{"name":"web","dependencies":{"next":"15.0.0","@supabase/ssr":"0.5.0"},"scripts":{"start":"next start"}}`,
		"supabase/config.toml":      "[api]\nport = 54321\n",
		"app/api/auth/otp/route.ts": "await supabase.auth.signInWithOtp({ email })\n",
		"app/login/page.tsx":        "export default function Login() { return <form/> }\n",
	}

	baseWithSupabaseJS := map[string]string{
		"package.json":              `{"name":"web","dependencies":{"next":"15.0.0","@supabase/supabase-js":"2.45.0"},"scripts":{"start":"next start"}}`,
		"supabase/config.toml":      "[api]\nport = 54321\n",
		"app/api/auth/otp/route.ts": "await supabase.auth.signInWithOtp({ email })\n",
		"app/login/page.tsx":        "export default function Login() { return <form/> }\n",
	}

	baseWithNeither := map[string]string{
		"package.json":              `{"name":"web","dependencies":{"next":"15.0.0"},"scripts":{"start":"next start"}}`,
		"supabase/config.toml":      "[api]\nport = 54321\n",
		"app/api/auth/otp/route.ts": "await supabase.auth.signInWithOtp({ email })\n",
		"app/login/page.tsx":        "export default function Login() { return <form/> }\n",
	}

	for _, tc := range []struct {
		name           string
		files          map[string]string
		wantLogin      schema.LoginStrategy
		wantSession    string
		wantSignInPath string
	}{
		{
			name:           "with @supabase/ssr drafts session with cookie storage",
			files:          baseWithSSG,
			wantLogin:      schema.LoginSession,
			wantSession:    "cookie",
			wantSignInPath: "",
		},
		{
			name:           "with @supabase/supabase-js drafts session with local_storage",
			files:          baseWithSupabaseJS,
			wantLogin:      schema.LoginSession,
			wantSession:    "local_storage",
			wantSignInPath: "",
		},
		{
			name:           "with neither Supabase library drafts session with empty storage",
			files:          baseWithNeither,
			wantLogin:      schema.LoginSession,
			wantSession:    "",
			wantSignInPath: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, "repo", tc.files)

			require.NotEmpty(t, res.Draft.Personas, "no personas were drafted")
			for _, p := range ownerAndMember(t, res.Draft) {
				require.Equal(t, tc.wantLogin, p.Login, "persona %q", p.Name)
				require.Equal(t, tc.wantSession, p.SessionStorage, "persona %q session_storage", p.Name)
				require.Equal(t, tc.wantSignInPath, p.SignInPath, "persona %q sign_in_path", p.Name)
			}

			// Verify the email code sign in finding exists with the expected extra fields
			emailCodeFindings := detect.OfKind(res.Findings, detect.KindEmailCodeSignIn)
			require.NotEmpty(t, emailCodeFindings, "email code sign in finding missing")
			if tc.wantSession != "" {
				require.Equal(t, tc.wantSession, emailCodeFindings[0].Extra["storage"], "finding storage")
			}
		})
	}
}

// TestPersonasSignInEmailCodeDraft_NoSupabaseProject tests that when a
// repository has NO Supabase project but has an email code sign in, the
// drafted personas use login: email_code with sign_in_path from the detected
// sign in page route.
func TestPersonasSignInEmailCodeDraft_NoSupabaseProject(t *testing.T) {
	t.Parallel()

	baseWithLoginPage := map[string]string{
		"package.json":              `{"name":"web","dependencies":{"next":"15.0.0","@supabase/ssr":"0.5.0"},"scripts":{"start":"next start"}}`,
		"app/api/auth/otp/route.ts": "await supabase.auth.signInWithOtp({ email })\n",
		"app/login/page.tsx":        "export default function Login() { return <form/> }\n",
	}

	baseNoLoginPage := map[string]string{
		"package.json":              `{"name":"web","dependencies":{"next":"15.0.0","@supabase/ssr":"0.5.0"},"scripts":{"start":"next start"}}`,
		"app/api/auth/otp/route.ts": "await supabase.auth.signInWithOtp({ email })\n",
	}

	for _, tc := range []struct {
		name           string
		files          map[string]string
		wantLogin      schema.LoginStrategy
		wantSession    string
		wantSignInPath string
	}{
		{
			name:           "with sign in page drafts email_code with sign_in_path",
			files:          baseWithLoginPage,
			wantLogin:      schema.LoginEmailCode,
			wantSession:    "",
			wantSignInPath: "/login",
		},
		{
			name:           "without sign in page drafts email_code with empty sign_in_path",
			files:          baseNoLoginPage,
			wantLogin:      schema.LoginEmailCode,
			wantSession:    "",
			wantSignInPath: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := run(t, "repo", tc.files)

			require.NotEmpty(t, res.Draft.Personas, "no personas were drafted")
			for _, p := range ownerAndMember(t, res.Draft) {
				require.Equal(t, tc.wantLogin, p.Login, "persona %q", p.Name)
				require.Equal(t, tc.wantSession, p.SessionStorage, "persona %q session_storage", p.Name)
				require.Equal(t, tc.wantSignInPath, p.SignInPath, "persona %q sign_in_path", p.Name)
			}

			// Verify the email code sign in finding exists with the expected route
			emailCodeFindings := detect.OfKind(res.Findings, detect.KindEmailCodeSignIn)
			require.NotEmpty(t, emailCodeFindings, "email code sign in finding missing")
			if tc.wantSignInPath != "" {
				require.Equal(t, tc.wantSignInPath, emailCodeFindings[0].Extra["route"], "finding route")
			}
		})
	}
}

// TestPersonasSignInSessionDraft_RequiresEmailCodeSignIn tests that the
// session draft only applies when there is an email code sign in (otp), not
// when there is only a password sign in.
func TestPersonasSignInSessionDraft_RequiresEmailCodeSignIn(t *testing.T) {
	t.Parallel()

	// Supabase project with ONLY password sign in (no otp)
	files := map[string]string{
		"package.json":                   `{"name":"web","dependencies":{"next":"15.0.0","@supabase/ssr":"0.5.0"},"scripts":{"start":"next start"}}`,
		"supabase/config.toml":           "[api]\nport = 54321\n",
		"app/api/auth/password/route.ts": "await supabase.auth.signInWithPassword({ email, password })\n",
		"app/login/page.tsx":             "export default function Login() { return <form/> }\n",
	}

	res := run(t, "repo", files)

	require.NotEmpty(t, res.Draft.Personas, "no personas were drafted")
	for _, p := range ownerAndMember(t, res.Draft) {
		// Should be LoginPassword, not LoginSession, because there's no email code sign in
		require.Equal(t, schema.LoginPassword, p.Login, "persona %q should be password not session", p.Name)
		require.Empty(t, p.SessionStorage, "persona %q session_storage should be empty for password login", p.Name)
	}

	// Verify there is NO email code sign in finding
	emailCodeFindings := detect.OfKind(res.Findings, detect.KindEmailCodeSignIn)
	require.Empty(t, emailCodeFindings, "email code sign in finding should not exist")

	// But there SHOULD be a password sign in finding
	passwordFindings := detect.OfKind(res.Findings, detect.KindPasswordSignIn)
	require.NotEmpty(t, passwordFindings, "password sign in finding should exist")
}

// TestPersonasSignInSessionDraft_SMSOTPNotSession tests that an SMS OTP
// source (signInWithOtp with phone) with a Supabase project does NOT draft
// session personas.
func TestPersonasSignInSessionDraft_SMSOTPNotSession(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"package.json":              `{"name":"web","dependencies":{"next":"15.0.0","@supabase/ssr":"0.5.0"},"scripts":{"start":"next start"}}`,
		"supabase/config.toml":      "[api]\nport = 54321\n",
		"app/api/auth/sms/route.ts": "await supabase.auth.signInWithOtp({ phone })\n",
		"app/login/page.tsx":        "export default function Login() { return <form/> }\n",
	}

	res := run(t, "repo", files)

	require.NotEmpty(t, res.Draft.Personas, "no personas were drafted")
	for _, p := range ownerAndMember(t, res.Draft) {
		// SMS OTP should not trigger session draft; it falls through to password/none
		// Since there's a UI (login page) and framework, it should be LoginPassword
		require.Equal(t, schema.LoginPassword, p.Login, "persona %q should be password for SMS OTP", p.Name)
		require.Empty(t, p.SessionStorage, "persona %q session_storage should be empty", p.Name)
	}

	// Verify there is NO email code sign in finding (SMS is not email)
	emailCodeFindings := detect.OfKind(res.Findings, detect.KindEmailCodeSignIn)
	require.Empty(t, emailCodeFindings, "email code sign in finding should not exist for SMS OTP")
}
