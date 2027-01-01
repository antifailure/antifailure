package env

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/testutil/owncomputer"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// refusedManifest declares an egress credential the checks may not be given, and
// one check that names it in its env list. The check would create a marker file
// if it ran.
func refusedManifest(marker string) *schema.Manifest {
	return &schema.Manifest{
		Name: "shop",
		Egress: &schema.Egress{Rules: []schema.EgressRule{
			{Host: "api.example.test", Mode: schema.ModeAllow, Credential: "FOO_BAR_BAZ"},
		}},
		Checks: []schema.Check{
			{Name: "uses-secret", Command: "sh", Args: []string{"-c", "touch " + marker}, Env: []string{"FOO_BAR_BAZ"}},
		},
	}
}

// A check that names an egress credential is blocked by RunChecks, and it never
// starts: the marker file it would create is absent.
func TestRunChecks_CheckNamingAnEgressCredentialIsBlocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture command is a POSIX shell")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh is not on PATH: %v", err)
	}
	// Outside a pull request. In one, RunChecks first compares the check's env
	// names with the base branch's manifest, which this temporary root has no
	// git history to hold, so on a CI pull_request run, where GITHUB_BASE_REF is
	// set, every check was blocked for the missing base instead of for what
	// this test is about. checks_base_test.go covers the pull request path.
	owncomputer.Use(t)
	t.Setenv("FOO_BAR_BAZ", "egress-credential-value-0001")
	marker := filepath.Join(t.TempDir(), "ran")

	o, err := New(Options{Root: t.TempDir(), Manifest: refusedManifest(marker), Redactor: redact.New()})
	require.NoError(t, err)

	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, "FOO_BAR_BAZ")

	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "a blocked check must not start")
}

// The value of a name a check is allowed to receive is registered with the
// redactor, so a check that prints it has the value removed from its output.
func TestRunChecks_PrintedValueOfADeclaredNameIsRedacted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture command is a POSIX shell")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh is not on PATH: %v", err)
	}
	const value = "plain-looking-value-98765"
	// Outside a pull request, as above.
	owncomputer.Use(t)
	t.Setenv("PLAIN_SETTING_NAME", value)

	m := &schema.Manifest{Name: "shop", Checks: []schema.Check{{
		Name:    "prints",
		Command: "sh",
		Args:    []string{"-c", `echo "$PLAIN_SETTING_NAME"`},
		Env:     []string{"PLAIN_SETTING_NAME"},
	}}}
	o, err := New(Options{Root: t.TempDir(), Manifest: m, Redactor: redact.New()})
	require.NoError(t, err)

	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictPass, results[0].Verdict, results[0].Detail)
	require.NotContains(t, results[0].Output, value, "the printed value must not reach the report")
	require.Contains(t, results[0].Output, redact.Marker, "the printed value is replaced by the redaction marker")
}

// registerCheckSecrets registers the value of an environment name that holds a
// secret word, even when no credential rule matches it, so a check that prints
// the value has it removed from its output.
func TestRegisterCheckSecrets_RegistersDeclaredSecretWordNames(t *testing.T) {
	const value = "auth-header-value-0001"
	t.Setenv("MY_AUTH_HEADER", value)
	require.False(t, check.CredentialName("MY_AUTH_HEADER"), "no credential rule matches the name")

	r := redact.New()
	o, err := New(Options{Root: t.TempDir(), Manifest: &schema.Manifest{Name: "shop"}, Redactor: r})
	require.NoError(t, err)
	o.registerCheckSecrets(nil, nil)

	got := r.String("the header is " + value)
	require.NotContains(t, got, value, "the value of a secret-word name must be redacted")
	require.Contains(t, got, redact.Marker)
}
