package detect_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// socialProvider is one catalog entry added with its mock pack. The hosts are
// the ones the entry names, and the test below holds the catalog to them.
type socialProvider struct {
	name     string
	hosts    []string
	packages []string
	envHint  string
}

var socialProviders = []socialProvider{
	{
		name:    "TikTok",
		hosts:   []string{"open.tiktokapis.com", "open-upload.tiktokapis.com", "upload.us.tiktokapis.com"},
		envHint: "TIKTOK_ACCESS_TOKEN",
	},
	{
		name:     "Instagram (Meta Graph API)",
		hosts:    []string{"graph.facebook.com", "graph.instagram.com", "rupload.facebook.com"},
		packages: []string{"facebook-business"},
		envHint:  "INSTAGRAM_ACCESS_TOKEN",
	},
	{
		name:     "YouTube",
		hosts:    []string{"www.googleapis.com", "youtube.googleapis.com"},
		packages: []string{"@googleapis/youtube"},
		envHint:  "YOUTUBE_API_KEY",
	},
	{
		name:     "X",
		hosts:    []string{"api.x.com", "api.twitter.com", "upload.twitter.com"},
		packages: []string{"twitter-api-v2"},
		envHint:  "X_BEARER_TOKEN",
	},
	{
		name:    "LinkedIn",
		hosts:   []string{"api.linkedin.com", "www.linkedin.com"},
		envHint: "LINKEDIN_ACCESS_TOKEN",
	},
}

// mockGaps are the mock mode catalog entries that have no pack, so a host they
// name is answered by nothing and the mock mode gives them no answer. Each one
// is named here on purpose. A new mock entry without a pack fails the gap test
// until it is either given a pack or added to this list with a reason.
var mockGaps = []string{"Algolia", "GitHub", "LaunchDarkly"}

func thirdPartyFindings(t *testing.T, files map[string]string) []detect.Finding {
	t.Helper()
	findings, err := (&detect.ThirdPartyAnalyzer{}).Analyze(context.Background(), newTestRepo(t, files))
	require.NoError(t, err)
	return findings
}

// hostsFor returns the host to value map of one provider's findings.
func hostsFor(findings []detect.Finding, provider string) map[string]string {
	out := map[string]string{}
	for _, f := range findings {
		if f.Extra["provider"] == provider {
			out[f.Subject] = f.Value
		}
	}
	return out
}

func wantMock(hosts []string) map[string]string {
	out := map[string]string{}
	for _, h := range hosts {
		out[h] = "mock"
	}
	return out
}

func TestThirdParty_SocialProvidersAreDetectedFromADependency(t *testing.T) {
	t.Parallel()
	for _, p := range socialProviders {
		if len(p.packages) == 0 {
			continue
		}
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			findings := thirdPartyFindings(t, map[string]string{
				"package.json": `{"dependencies": {"` + p.packages[0] + `": "1.0.0"}}`,
			})
			require.Equal(t, wantMock(p.hosts), hostsFor(findings, p.name),
				"every host of %s is mock, and no other host is claimed", p.name)
		})
	}
}

func TestThirdParty_SocialProvidersAreDetectedFromAnEnvHint(t *testing.T) {
	t.Parallel()
	for _, p := range socialProviders {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			findings := thirdPartyFindings(t, map[string]string{
				".env.example": p.envHint + "=\n",
			})
			require.Equal(t, wantMock(p.hosts), hostsFor(findings, p.name),
				"an env hint alone is enough to name every host of %s as mock", p.name)
		})
	}
}

// The catalog is unexported, so the test reads its table from the source, the
// way the capture agreement test in cmd/af-proxy does. A mismatch between that
// table and the expectations above is a failure rather than a silent pass.
type catalogEntry struct {
	name  string
	mode  string
	hosts []string
}

func readCatalog(t *testing.T) []catalogEntry {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "thirdparty.go", nil, 0)
	require.NoError(t, err)

	var table *ast.CompositeLit
	ast.Inspect(file, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "thirdParties" || len(vs.Values) != 1 {
			return true
		}
		table, _ = vs.Values[0].(*ast.CompositeLit)
		return false
	})
	require.NotNil(t, table, "found no thirdParties table in thirdparty.go")

	var out []catalogEntry
	for _, el := range table.Elts {
		entry, ok := el.(*ast.CompositeLit)
		if !ok {
			continue
		}
		var c catalogEntry
		for _, f := range entry.Elts {
			kv, ok := f.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			switch key.Name {
			case "Name":
				c.name = catalogString(t, kv.Value)
			case "Mode":
				c.mode = catalogString(t, kv.Value)
			case "Hosts":
				if list, ok := kv.Value.(*ast.CompositeLit); ok {
					for _, h := range list.Elts {
						c.hosts = append(c.hosts, catalogString(t, h))
					}
				}
			}
		}
		out = append(out, c)
	}
	require.NotEmpty(t, out, "the catalog table has entries")
	return out
}

func catalogString(t *testing.T, e ast.Expr) string {
	t.Helper()
	lit, ok := e.(*ast.BasicLit)
	require.True(t, ok, "a catalog name, mode or host is a string literal")
	v, err := strconv.Unquote(lit.Value)
	require.NoError(t, err)
	return v
}

// concreteHost turns a wildcard host into one name it covers, so the pack check
// asks about a real host and not about the pattern's own text.
func concreteHost(host string) string {
	if rest, ok := strings.CutPrefix(host, "*."); ok {
		return "antifailure." + rest
	}
	return host
}

// Every host the new mock entries name is answered by a built in pack. The
// hosts are read from the catalog itself and checked against the expectations
// above, so a host added to one and not the other fails here.
func TestThirdParty_EveryHostOfANewMockEntryIsAnsweredByAPack(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)
	engine := mockpack.New(packs)

	byName := map[string]catalogEntry{}
	for _, c := range readCatalog(t) {
		byName[c.name] = c
	}
	for _, p := range socialProviders {
		entry, ok := byName[p.name]
		require.Truef(t, ok, "the catalog has an entry named %s", p.name)
		require.Equal(t, "mock", entry.mode, "%s is mock mode", p.name)
		require.ElementsMatch(t, p.hosts, entry.hosts, "the catalog names the hosts this test expects for %s", p.name)
		for _, host := range entry.hosts {
			require.Falsef(t, strings.Contains(host, "*"), "%s host %s is a plain host, so it can be checked as one", p.name, host)
			require.Truef(t, engine.Handles(host), "%s names %s, and no built in pack answers it", p.name, host)
		}
	}
}

// Every mock mode entry in the catalog either has a pack or is named in the gap
// list. A new mock entry with no pack, or a gap that was closed and still listed,
// fails here instead of passing silently.
func TestThirdParty_TheMockEntriesWithoutAPackAreNamed(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)
	engine := mockpack.New(packs)

	var gaps []string
	for _, c := range readCatalog(t) {
		if c.mode != "mock" {
			continue
		}
		answered := false
		for _, host := range c.hosts {
			if engine.Handles(concreteHost(host)) {
				answered = true
				break
			}
		}
		if !answered {
			gaps = append(gaps, c.name)
		}
	}
	sort.Strings(gaps)
	want := append([]string(nil), mockGaps...)
	sort.Strings(want)
	require.Equal(t, want, gaps, "the mock mode entries with no pack must be exactly the named gaps")
}
