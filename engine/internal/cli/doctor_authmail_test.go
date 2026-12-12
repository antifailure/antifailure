package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

// authMailManifest writes a one service manifest on disk whose database block
// names the given provider, or no database block at all when provider is "".
func authMailManifest(t *testing.T, provider string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600))
	body := "version: 1\nname: fixture\nservices:\n  - name: web\n    kind: web\n    path: .\n" +
		"    port: 3000\n    build:\n      strategy: dockerfile\n      dockerfile: Dockerfile\n"
	if provider != "" {
		body += "database:\n  provider: " + provider + "\n"
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(body), 0o600))
	return dir
}

func TestAuthMail_ASupabaseBranchSaysWhatIsNotObserved(t *testing.T) {
	dir := authMailManifest(t, "supabase")

	r := checkAuthMail(context.Background(), &Env{WorkDir: dir}, nil)

	require.Equal(t, CheckSkip, r.Status, r.Detail)
	require.Equal(t, "Outbound auth mail", r.Name)
	require.Equal(t, "not observed: af up clears the branch's mail provider right after it creates the "+
		"environment's branch and before any service starts, then reads the settings back; if that "+
		"cannot be confirmed it stops and removes the environment (AF-DB-050). What remains is "+
		"Supabase's built-in mailer, which only delivers to your team's addresses, so a sign-in code "+
		"or magic link for a test user will not arrive.", r.Detail)
	require.Equal(t, "To exercise sign-in without mail, use login: session in the persona, or give the "+
		"branch SMTP of your own. See https://antifailure.dev/docs/guides/personas", r.Remediation)
}

func TestAuthMail_ADockerDatabaseIsASkip(t *testing.T) {
	dir := authMailManifest(t, "docker")

	r := checkAuthMail(context.Background(), &Env{WorkDir: dir}, nil)

	require.Equal(t, CheckSkip, r.Status)
	require.Equal(t, "this project does not use a Supabase branch, so there is no branch mailer to report on", r.Detail)
	require.Equal(t, "No action needed.", r.Remediation)
}

func TestAuthMail_NoDatabaseBlockIsASkip(t *testing.T) {
	dir := authMailManifest(t, "")

	r := checkAuthMail(context.Background(), &Env{WorkDir: dir}, nil)

	require.Equal(t, CheckSkip, r.Status)
	require.Contains(t, r.Detail, "does not use a Supabase branch")
}

func TestAuthMail_NoManifestIsASkipAndNotAVerdict(t *testing.T) {
	r := checkAuthMail(context.Background(), &Env{WorkDir: t.TempDir()}, nil)

	require.Equal(t, CheckSkip, r.Status)
	require.Contains(t, r.Detail, "no manifest")
}

func TestAuthMail_IsInTheCatalog(t *testing.T) {
	// A check that exists and is not in the catalog is a check nobody runs.
	want := reflect.ValueOf(checkAuthMail).Pointer()
	for _, c := range doctorChecks {
		if reflect.ValueOf(c).Pointer() == want {
			return
		}
	}
	t.Fatal("checkAuthMail is not in doctorChecks")
}
