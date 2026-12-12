package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestInit_AFDET004ErrorIncludesOptions tests that the AFDET004 error for a
// question with options contains the option names.
func TestInit_AFDET004ErrorIncludesOptions(t *testing.T) {
	t.Parallel()
	// Create a repo that triggers a question with options (migration.supabase.service)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(
		`{"name":"shop","scripts":{"start":"next start"},"dependencies":{"next":"15.1.0","@supabase/supabase-js":"2.45.0"}}`), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "supabase"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "supabase", "config.toml"), []byte("[api]\nport = 54321\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "supabase", "migrations"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "supabase", "migrations", "20260101_a.sql"), []byte("create table a (id int);\n"), 0o600))
	// No Dockerfile with supabase CLI, so migration.supabase.service question arises
	// Run with --non-interactive and no answer for the question
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	// The error should contain the options
	require.NotZero(t, got.code)
	require.Contains(t, got.stderr, "AF-DET-004")
	require.Contains(t, got.stderr, "migration.supabase.service")
	require.Contains(t, got.stderr, "one of:")
	require.Contains(t, got.stderr, "manual:configure")
}

// TestInit_SessionPersonasAssumedByConstruction tests the assumedByConstruction
// sentence for session personas.
func TestInit_SessionPersonasAssumedByConstruction(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(
		`{"name":"shop","scripts":{"start":"next start"},"dependencies":{"next":"15.1.0","@supabase/supabase-js":"2.45.0","@supabase/ssr":"0.5.0"}}`), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "supabase"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "supabase", "config.toml"), []byte("[api]\nport = 54321\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "supabase", "migrations"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "supabase", "migrations", "20260101_a.sql"), []byte("create table a (id int);\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "app", "api", "auth", "otp"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app", "api", "auth", "otp", "route.ts"), []byte(
		"await supabase.auth.signInWithOtp({ email })\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(
		"FROM node:20\nRUN npm install -g supabase\nWORKDIR /app\nCOPY . .\nEXPOSE 3000\nCMD [\"npm\", \"start\"]\n"), 0o600))

	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration.supabase.service=shop")
	require.Zero(t, got.code, got.stderr)

	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	// Check that personas have login: session
	require.Regexp(t, `(?m)^\s+login: session$`, string(body))
	require.NotRegexp(t, `(?m)^\s+login: email_code$`, string(body))
	require.NotRegexp(t, `(?m)^\s+login: password$`, string(body))

	// Check that session_storage is set to cookie (because @supabase/ssr is present)
	require.Regexp(t, `(?m)^\s+session_storage: cookie$`, string(body))

	// Check that sign_in_path is NOT set for session personas
	require.NotRegexp(t, `(?m)^\s+sign_in_path:`, string(body))

	// Check the assumedByConstruction output
	require.Contains(t, prose(got.stdout), "signed in by the environment itself (login: session)")
	require.Contains(t, prose(got.stdout), "engine verifies a code it makes against the branch's own auth")
	require.Contains(t, prose(got.stdout), "runner installs the session")
	require.Contains(t, prose(got.stdout), "Supabase branch's mailer cannot send the code")
	require.Contains(t, prose(got.stdout), "set login: email_code and give the branch a working mailer")

	// Check the personaNote in the manifest (note: lines are wrapped at 76 chars)
	require.Contains(t, string(body), "Starting points, not detected")
	require.Contains(t, string(body), "They use 'login: session' because this is a Supabase project")
	require.Contains(t, string(body), "branch's mailer cannot send the code")
	require.Contains(t, string(body), "mints a code")
	require.Contains(t, string(body), "verifies it against the branch's own auth")
	require.Contains(t, string(body), "installs the session")
	require.Contains(t, string(body), "login: email_code")
}

// TestInit_EmailCodePersonasSignInPathCaveat tests that email_code personas
// get the sign_in_path caveat when sign_in_path could not be determined.
func TestInit_EmailCodePersonasSignInPathCaveat(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Next.js app with @supabase/supabase-js but NO supabase/config.toml
	// and no sign-in page that SignInRoute can detect
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(
		`{"name":"web","scripts":{"start":"next start"},"dependencies":{"next":"15.0.0","@supabase/supabase-js":"2.0.0"}}`), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "app"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app", "page.tsx"), []byte(
		"export default function Page() { return <main>Hello</main> }\n"), 0o600))
	// Add an API route that uses signInWithOtp (but no login page)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "app", "api", "auth", "otp"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app", "api", "auth", "otp", "route.ts"), []byte(
		"await supabase.auth.signInWithOtp({ email })\n"), 0o600))

	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)

	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	// Check that personas have login: email_code
	require.Regexp(t, `(?m)^\s+login: email_code$`, string(body))

	// Check that sign_in_path is NOT set (no sign-in page detected)
	require.NotRegexp(t, `(?m)^\s+sign_in_path:`, string(body))

	// Check the assumedByConstruction output includes the caveat
	require.Contains(t, prose(got.stdout), "sign_in_path could not be determined from the source")
	require.Contains(t, prose(got.stdout), "set it if the form is not at the workflow's start path")

	// Check the personaNote in the manifest
	require.Contains(t, string(body), "They use 'login: email_code' because this repository's sign in asks for a")
	require.Contains(t, string(body), "code mailed by Supabase Auth")
	require.Contains(t, string(body), "If the application also has a password form, change to 'login: password'")
}

// TestInit_EmailCodePersonasWithSignInPath tests that email_code personas
// get sign_in_path when a sign-in page is detected.
func TestInit_EmailCodePersonasWithSignInPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Next.js app with @supabase/supabase-js but NO supabase/config.toml
	// WITH a login page that SignInRoute can detect
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(
		`{"name":"web","scripts":{"start":"next start"},"dependencies":{"next":"15.0.0","@supabase/supabase-js":"2.0.0"}}`), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "app"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app", "page.tsx"), []byte(
		"export default function Page() { return <main>Hello</main> }\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "app", "login"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app", "login", "page.tsx"), []byte(
		"export default function Login() { return <form>Login</form> }\n"), 0o600))
	// Add an API route that uses signInWithOtp
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "app", "api", "auth", "otp"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app", "api", "auth", "otp", "route.ts"), []byte(
		"await supabase.auth.signInWithOtp({ email })\n"), 0o600))

	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)

	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	// Check that personas have login: email_code
	require.Regexp(t, `(?m)^\s+login: email_code$`, string(body))

	// Check that sign_in_path IS set to /login
	require.Regexp(t, `(?m)^\s+sign_in_path: /login$`, string(body))

	// Check the assumedByConstruction output does NOT include the caveat
	require.NotContains(t, prose(got.stdout), "sign_in_path could not be determined from the source")
}

// TestInit_SessionPersonasWithSupabaseJSOnly tests that session_storage is
// local_storage when only @supabase/supabase-js is present (no @supabase/ssr).
func TestInit_SessionPersonasWithSupabaseJSOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(
		`{"name":"shop","scripts":{"start":"next start"},"dependencies":{"next":"15.1.0","@supabase/supabase-js":"2.45.0"}}`), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "supabase"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "supabase", "config.toml"), []byte("[api]\nport = 54321\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "supabase", "migrations"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "supabase", "migrations", "20260101_a.sql"), []byte("create table a (id int);\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "app", "api", "auth", "otp"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app", "api", "auth", "otp", "route.ts"), []byte(
		"await supabase.auth.signInWithOtp({ email })\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(
		"FROM node:20\nRUN npm install -g supabase\nWORKDIR /app\nCOPY . .\nEXPOSE 3000\nCMD [\"npm\", \"start\"]\n"), 0o600))

	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration.supabase.service=shop")
	require.Zero(t, got.code, got.stderr)

	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	// Check that personas have login: session
	require.Regexp(t, `(?m)^\s+login: session$`, string(body))

	// Check that session_storage is set to local_storage (only @supabase/supabase-js)
	require.Regexp(t, `(?m)^\s+session_storage: local_storage$`, string(body))
}
