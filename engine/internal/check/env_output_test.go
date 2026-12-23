package check

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The helper modes this file needs. They live in their own test function, so the
// existing helper is untouched, and the runner reaches this one through its
// own -test.run pattern.
func TestHelperProcessW1(t *testing.T) {
	if os.Getenv("AF_CHECK_HELPER") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	switch args[0] {
	case "envfile":
		// Writes the whole environment to a file, so a test reads every variable
		// without depending on the size of the captured output.
		b, _ := json.Marshal(os.Environ())
		_ = os.WriteFile(args[1], b, 0o644)
		os.Exit(0)
	case "straddle":
		// The secret sits across the 1 KiB head cut, and a second copy sits across
		// the 8 KiB tail cut. Cutting before redacting would show halves of both.
		s := "SECRET-VALUE-123"
		fmt.Print(strings.Repeat("x", 1020) + s + strings.Repeat("y", 200_000) + s + strings.Repeat("z", 8192-8) + "END")
		os.Exit(1)
	case "pem":
		fmt.Print("-----BEGIN RSA PRIVATE KEY-----\nMIIEfakeKeyBodyLine1\nMIIEfakeKeyBodyLine2\n-----END RSA PRIVATE KEY-----\nafter\n")
		os.Exit(1)
	}
	os.Exit(2)
}

func helperSpecW1(name string, expect int, mode ...string) Spec {
	return Spec{
		Name:       name,
		Command:    os.Args[0],
		Args:       append([]string{"-test.run=^TestHelperProcessW1$", "--"}, mode...),
		Timeout:    time.Minute,
		ExpectExit: expect,
	}
}

// The parent environment a host check is given. Each name in the list is one the
// engine holds as a credential or a provider setting, and none may reach a check.
var engineCredentials = []string{
	"SUPABASE_ACCESS_TOKEN", "AF_TOKEN", "ANTHROPIC_API_KEY", "GITHUB_TOKEN",
	"AWS_SECRET_ACCESS_KEY", "DATABASE_URL", "APP_SOURCE_URL", "MY_APP_TOKEN",
}

// A real host check, run by the real runner, prints nothing it was not given.
// The test sets sentinels in the engine's environment and reads the child's.
func TestRun_HostCheckGetsTheAllowlistAndNoCredentials(t *testing.T) {
	t.Setenv("PATH", os.Getenv("PATH"))
	t.Setenv("HOME", "/home/af-test")
	t.Setenv("GOPATH", "/home/af-test/go")
	t.Setenv("CI", "1")
	t.Setenv("LANG", "en_US.UTF-8")
	t.Setenv("FOO_FLAG", "on-for-this-check")
	for _, name := range engineCredentials {
		t.Setenv(name, "sentinel-"+name+"-value")
	}

	envFile := filepath.Join(t.TempDir(), "env.json")
	spec := helperSpecW1("env", 0, "envfile", envFile)
	spec.Env = []string{"FOO_FLAG"}
	res := one(t, runner(t), spec)
	require.Equal(t, VerdictPass, res.Verdict, res.Detail)

	raw, err := os.ReadFile(envFile)
	require.NoError(t, err)
	var pairs []string
	require.NoError(t, json.Unmarshal(raw, &pairs))
	child := map[string]string{}
	for _, kv := range pairs {
		k, v, _ := strings.Cut(kv, "=")
		child[k] = v
	}

	for _, name := range engineCredentials {
		_, present := child[name]
		require.False(t, present, "%s is an engine credential and must not reach a check", name)
		require.NotContains(t, string(raw), "sentinel-"+name+"-value")
	}
	require.Equal(t, os.Getenv("PATH"), child["PATH"])
	require.Equal(t, "/home/af-test", child["HOME"])
	require.Equal(t, "/home/af-test/go", child["GOPATH"])
	require.Equal(t, "1", child["CI"])
	require.Equal(t, "en_US.UTF-8", child["LANG"])
	require.Equal(t, "on-for-this-check", child["FOO_FLAG"], "a declared name arrives with its value")
	require.Equal(t, "1", child["AF_CHECK_HELPER"], "the runner's own injected variable still arrives")
}

func TestAllowedEnv_Table(t *testing.T) {
	parent := []string{
		"PATH=/bin", "HOME=/h", "XNODE_ENV=prod", "NODE_ENV=dev", "LC_ALL=C",
		"SUPABASE_ACCESS_TOKEN=s", "npm_config_cache=/c", "npm_config__authToken=x",
		"GOPATH=/g", "AF_TOKEN=t", "FOO=bar", "MISSING_FROM_PARENT_IS_OK=1",
	}
	got := AllowedEnv(parent, []string{"FOO", "NOT_SET_ANYWHERE"}, []string{"AF_CHECK_HELPER=1"}, nil)
	require.Equal(t, []string{
		"PATH=/bin", "HOME=/h", "NODE_ENV=dev", "LC_ALL=C",
		"npm_config_cache=/c", "GOPATH=/g",
		"AF_CHECK_HELPER=1", "FOO=bar",
	}, got)
}

func TestAllowedEnv_PrefixMustStartTheName(t *testing.T) {
	got := AllowedEnv([]string{"XNODE_ENV=1", "MYLC_ALL=1", "NOTCGO_X=1", "CGO_ENABLED=0"}, nil, nil, nil)
	require.Equal(t, []string{"CGO_ENABLED=0"}, got, "a name that only contains an allowed prefix is not allowed")
}

func TestAllowedEnv_NoCredentialIsAllowedEvenByPrefix(t *testing.T) {
	got := AllowedEnv([]string{"NODE_AUTH_TOKEN=x", "npm_config__authtoken=y", "CARGO_HOME=/c"}, nil, nil, nil)
	require.Equal(t, []string{"CARGO_HOME=/c"}, got, "a toolchain prefix must not carry a token through")
}

func TestCredentialName_Classes(t *testing.T) {
	for _, name := range []string{
		"DATABASE_URL", "GITHUB_TOKEN", "github_token", "AF_ENV_ID", "SUPABASE_URL",
		"PGPASSWORD", "MY_APP_TOKEN", "X_SECRET", "X_PASSWORD", "X_API_KEY",
		"X_ACCESS_KEY", "X_PRIVATE_KEY", "AWS_REGION",
	} {
		require.True(t, CredentialName(name), "%s is a credential class", name)
	}
	for _, name := range []string{"FOO_FLAG", "PATH", "TOKEN_COUNT", "MY_TOKENIZER", "XNODE_ENV"} {
		require.False(t, CredentialName(name), "%s is not refused", name)
	}
}

// A secret split exactly across the old 1 KiB head cut and 8 KiB tail cut is
// redacted whole, because the redactor sees the full capture before anything is
// cut. Checking for a fragment catches the old order, which kept "SECR".
func TestRun_SecretAcrossTheCutsIsRedactedWhole(t *testing.T) {
	r := runner(t)
	r.Redact = func(s string) string { return strings.ReplaceAll(s, "SECRET-VALUE-123", "[redacted]") }
	res := one(t, r, helperSpecW1("straddle", 0, "straddle"))
	require.Equal(t, VerdictFail, res.Verdict)
	for _, text := range []string{res.Output, res.Detail} {
		require.NotContains(t, text, "SECRET-VALUE-123")
		require.NotContains(t, text, "VALUE-123", "no fragment of the secret may survive the cut")
		require.NotContains(t, text, "SECR")
	}
	// The placeholder is itself cut by the excerpt, so only its start is shown
	// here; what matters is that the secret is gone from both halves.
	require.Contains(t, res.Output, "[red")
}

func TestRun_PrivateKeyBlockIsRedactedWithoutAnyRedactor(t *testing.T) {
	res := one(t, runner(t), helperSpecW1("pem", 0, "pem"))
	require.Equal(t, VerdictFail, res.Verdict)
	for _, text := range []string{res.Output, res.Detail} {
		require.NotContains(t, text, "MIIEfake")
		require.NotContains(t, text, "BEGIN RSA PRIVATE KEY")
	}
	// The output tail lives in Output now, not in Detail.
	require.Contains(t, res.Output, "[redacted private key]")
	require.Contains(t, res.Output, "after", "the text outside the key is kept")
}

func TestRun_SecretPrintedTwiceIsRedactedEachTime(t *testing.T) {
	r := runner(t)
	r.Redact = func(s string) string { return strings.ReplaceAll(s, "SECRET-VALUE-123", "[redacted]") }
	res := one(t, r, helperSpec("leaky", 0, "secret"))
	require.NotContains(t, res.Output, "SECRET-VALUE-123")
	require.Equal(t, 2, strings.Count(res.Output, "[redacted]"), "printed once on stdout, once on stderr")
}

// The excerpt is cut from the redacted capture, so a long output's head and
// tail are both present and the marker says what was left out.
func TestExcerptOf_KeepsTheHeadAndTheTail(t *testing.T) {
	text := "H" + strings.Repeat("m", 20_000) + "T"
	out := excerptOf(text)
	require.True(t, strings.HasPrefix(out, "H"))
	require.True(t, strings.HasSuffix(out, "T"))
	require.Contains(t, out, "bytes not shown")
	require.Less(t, len(out), 10<<10)
}

// Playwright's container image keeps its browsers where this variable says, so
// a browser test that does not get it fails with no browser to start.
func TestAllowedEnv_PlaywrightFindsItsBrowsers(t *testing.T) {
	got := AllowedEnv([]string{"PLAYWRIGHT_BROWSERS_PATH=/ms-playwright", "PLAYWRIGHT_SERVICE_ACCESS_TOKEN=x"}, nil, nil, nil)
	require.Equal(t, []string{"PLAYWRIGHT_BROWSERS_PATH=/ms-playwright"}, got)
}
