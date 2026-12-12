package detect_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
)

// fetchFindings runs only the plain request analyzer over a tree, so a test
// sees its output and nothing the dependency scan contributes.
func fetchFindings(t *testing.T, files map[string]string) []detect.Finding {
	t.Helper()
	repo, err := detect.NewRepo(tree(files), "shop")
	require.NoError(t, err)
	out, err := (&detect.FetchHostsAnalyzer{}).Analyze(context.Background(), repo)
	require.NoError(t, err)
	return out
}

// fetchHostFixture is a source tree with every shape the analyzer must read
// and every shape it must ignore. Each line is commented with the reason.
var fetchHostFixture = map[string]string{
	// Known to the catalog by its host alone: no package is installed.
	"src/lib/email.ts": `export async function send(body: string) {
  return fetch("https://api.resend.com/emails", { method: "POST", body });
}
`,
	// Unknown host, so it is blocked with the reason.
	"src/lib/vendor.ts": `await fetch("https://api.unknownvendor.io/v2/post/publish/", { method: "POST" });
`,
	// The host is literal before the first slash, so it is known. The ${v} is
	// in the path and does not make the host unknown.
	"src/lib/meta.ts": "const r = await fetch(`https://graph.facebook.com/${v}/me`);\n",
	// A URL stored under a name that says what it is for.
	"src/lib/indexnow.ts": `const INDEXNOW_URL = "https://api.indexnow.org/indexnow";
`,
	// Loopback is the application talking to itself.
	"src/lib/local.ts": `await fetch("http://localhost:3000/health");
`,
	// A comment is not a call, and neither is a schema identifier that is
	// not a remote host.
	"src/lib/docs.ts": `// https://docs.example.com is where the API is described
// fetch("https://old-provider.vendor.io/x")
const SCHEMA_URL = "https://json-schema.org/draft/2020-12/schema";
`,
	// A test file describes a host it fakes, and never reaches it.
	"src/lib/email.test.ts": `await fetch("https://only-in-tests.vendor.dev/hook");
`,
	// The same host in a second file gives one finding, from the first file.
	"src/a/send.ts": `await fetch("https://api.resend.com/batch");
`,
	// A host built from an interpolation is not a host the detector can know.
	"src/lib/tenant.ts": "await fetch(`https://${TENANT}.vendor.io/x`);\n",
	// The call breaks before its URL, which is still read.
	"src/lib/multi.ts": "await fetch(\n  \"https://multi.vendor.io/x\",\n  { method: \"GET\" },\n);\n",
	// A catalog allow is not applied to a literal host: that would reach one
	// specific production project from a preview.
	"src/lib/db.ts": `await fetch("https://abc123.supabase.co/rest/v1/items");
`,
}

func TestFetchHosts_ReadsLiteralHostsAndModesThem(t *testing.T) {
	got := fetchFindings(t, fetchHostFixture)

	var subjects []string
	modes := map[string]string{}
	for _, f := range got {
		subjects = append(subjects, f.Subject)
		modes[f.Subject] = f.Value
	}
	want := []string{
		"abc123.supabase.co",
		"api.indexnow.org",
		"api.resend.com",
		"api.unknownvendor.io",
		"graph.facebook.com",
		"multi.vendor.io",
	}
	require.Equal(t, want, subjects, "exactly the expected hosts, sorted, once each")

	require.Equal(t, "capture", modes["api.resend.com"], "the catalog mode applies to a host the catalog knows")
	require.Equal(t, "block", modes["api.unknownvendor.io"])
	require.Equal(t, "mock", modes["graph.facebook.com"], "the catalog mock applies to a host it knows")
	require.Equal(t, "block", modes["api.indexnow.org"])
	require.Equal(t, "block", modes["abc123.supabase.co"], "a catalog allow is not applied to a literal host")
}

func TestFetchHosts_UnknownHostNamesItsFileAndTheReason(t *testing.T) {
	for _, f := range fetchFindings(t, fetchHostFixture) {
		if f.Subject != "api.unknownvendor.io" {
			continue
		}
		require.Equal(t, "src/lib/vendor.ts", f.Evidence)
		require.Equal(t, detect.KindThirdParty, f.Kind)
		require.Equal(t, "Called with a plain request from src/lib/vendor.ts. Nothing is known about it, so it is blocked until you decide.",
			f.Extra["why"])
		return
	}
	t.Fatal("api.unknownvendor.io was not found")
}

func TestFetchHosts_KnownHostKeepsItsCatalogReason(t *testing.T) {
	for _, f := range fetchFindings(t, fetchHostFixture) {
		if f.Subject != "api.resend.com" {
			continue
		}
		require.Equal(t, "Resend", f.Extra["provider"])
		require.Contains(t, f.Extra["why"], "captured into the inbox")
		require.Equal(t, "src/a/send.ts", f.Evidence, "two files give one finding, from the first sorted file")
		return
	}
	t.Fatal("api.resend.com was not found")
}

// Each ignored host must be absent from the output. A failure here names the
// host that leaked, so a regression in the ignore list is visible at once.
func TestFetchHosts_IgnoredHostsNeverBecomeRules(t *testing.T) {
	ignored := []string{
		"localhost", "docs.example.com", "old-provider.vendor.io",
		"json-schema.org", "only-in-tests.vendor.dev", "127.0.0.1",
	}
	subjects := map[string]bool{}
	for _, f := range fetchFindings(t, fetchHostFixture) {
		subjects[f.Subject] = true
	}
	for _, host := range ignored {
		require.False(t, subjects[host], "%s must not become a rule", host)
	}
	require.False(t, subjects["vendor.io"], "a host built from an interpolation is skipped, not guessed")
}

func TestFetchHosts_ASchemeOnlyHostCannotBeAHost(t *testing.T) {
	files := map[string]string{
		"src/a.ts": "const SITE_URL = \"https://intranet\";\nawait fetch(\"https://\");\n",
	}
	require.Empty(t, fetchFindings(t, files), "a host with no dot is not a host")
}

func TestFetchHosts_OutputIsCappedAndSorted(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 45; i++ {
		files[fmt.Sprintf("src/h%02d.ts", i)] = fmt.Sprintf("await fetch(\"https://host%02d.vendor.io/x\");\n", i)
	}
	got := fetchFindings(t, files)
	require.Len(t, got, 40, "the draft keeps the first forty hosts in sorted order")
	subjects := make([]string, 0, len(got))
	for _, f := range got {
		subjects = append(subjects, f.Subject)
	}
	require.True(t, sort.StringsAreSorted(subjects))
	require.Equal(t, "host00.vendor.io", subjects[0])
	require.Equal(t, "host39.vendor.io", subjects[39])
}

// The analyzer needs no package file: a plain fetch alone is enough to get a
// rule, which is the whole reason it exists.
func TestFetchHosts_NeedsNoPackageToFindAHost(t *testing.T) {
	got := fetchFindings(t, map[string]string{
		"src/a.ts": strings.TrimSpace(`await fetch("https://api.indexnow.org/indexnow");`),
	})
	require.Len(t, got, 1)
	require.Equal(t, "api.indexnow.org", got[0].Subject)
}

// Operator scripts, workers in another language and hidden directories are not
// the application's environment. The same call is read from the application's
// own source and from nowhere else.
func TestFetchHosts_OnlyApplicationSourceIsRead(t *testing.T) {
	call := "await fetch(\"https://api.resend.com/emails\");\n"
	got := fetchFindings(t, map[string]string{
		"src/lib/x.ts":      call,
		"worker/x.py":       "requests.post('https://worker-only.vendor.io/x')\n",
		".port-ref/page.js": "await fetch(\"https://graph.instagram.com/v1/me\");\n",
		"scripts/qa/run.js": "await fetch(\"https://registry.npmjs.org/x\");\n",
	})
	subjects := map[string]string{}
	for _, f := range got {
		subjects[f.Subject] = f.Evidence
	}
	require.Equal(t, map[string]string{"api.resend.com": "src/lib/x.ts"}, subjects)
}
