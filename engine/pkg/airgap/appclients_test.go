package airgap_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// anywhere lists every client and transport that may follow a redirect to
// another place, and why that is not a danger where it is.
//
// The engine runs on somebody's own machine or in their CI, outside the
// environment's network rules. An address that the code under test answers is
// asked with airgap.SameOriginClient, which needs no line here. A new client
// that is not on this list fails, so whoever adds one decides which it is. A file
// that makes more than one for a site has the number at the end, as in " x2".
var anywhere = map[string]string{
	"engine/internal/security/injection/injection.go Client(the injection prober)": "ASKS THE APP. It gets SameOriginClient with the next change to that file",
	"engine/conformance/runtime.go Transport(SiteConformance)":                     "asks containers this suite started from images it names itself",
	"engine/internal/auth/device.go Client(SiteDeviceAuth)":                        "asks the control plane, and refuses a redirect away from https",
	"engine/internal/cli/model.go Client(SiteModelProbe)":                          "asks the model provider the person configured",
	"engine/internal/cli/updates.go Transport(SiteReleaseCheck)":                   "asks GitHub for releases, which redirects to its storage, and refuses a redirect away from https",
	"engine/internal/controlplane/client.go Client(SiteControlPlane) x2":           "asks the control plane, with a redirect rule of its own",
	"engine/internal/controlplane/oidc.go Client(SiteControlPlaneID)":              "asks the control plane, with the same rule",
	"engine/internal/db/dblab/client.go Client(SiteDBLab)":                         "asks the database provider's own API",
	"engine/internal/db/neon/client.go Client(SiteNeon)":                           "asks the database provider's own API",
	"engine/internal/db/supabase/client.go Client(SiteSupabase)":                   "asks the database provider's own API",
	"engine/internal/db/xata/client.go Client(SiteXata)":                           "asks the database provider's own API",
	"engine/internal/golden/store_azure.go Client(SiteGoldenAzure)":                "asks the storage the person configured",
	"engine/internal/golden/store_gcs.go Client(SiteGoldenGCS)":                    "asks the storage the person configured",
	"engine/internal/golden/store_s3.go Client(SiteGoldenS3)":                      "asks the storage the person configured",
	"engine/internal/load/run.go Transport(SiteLoadTest)":                          "asks the app, and its client stops at the first answer",
	"engine/internal/load/scenario_run.go Transport(SiteLoadTest)":                 "asks the app, and its client stops at the first answer",
	"engine/internal/mcp/tools_model.go Client(SiteModelProbe)":                    "asks the model provider the person configured",
	"engine/internal/model/probe.go Client(SiteModelProbe)":                        "asks the model provider the person configured",
	"engine/internal/review/client.go Client(SiteReviewer)":                        "asks the model provider the person configured",
	"engine/internal/runtime/local/seed.go Transport(SiteEmulatorSeeding)":         "every request goes through the environment's own gateway, so its network rules hold",
	"engine/internal/telemetry/otlpjson.go Client(SiteTelemetry)":                  "asks the collector the person configured",
	"ee/engine/auditsink/objectstore.go Client(SiteAuditSink)":                     "asks the storage the person configured",
	"ee/engine/auditsink/webhook.go Client(SiteAuditSink)":                         "asks the address the person configured",
	"ee/engine/cloudauth/http.go Client(SiteCloudAuth)":                            "asks the cloud's own API",
	"ee/engine/db/aurora/rds.go Client(SiteAurora)":                                "asks the cloud's own API",
	"ee/engine/db/azurepg/api.go Client(SiteAzurePostgres)":                        "asks the cloud's own API",
	"ee/engine/db/cloudsql/api.go Client(SiteCloudSQL)":                            "asks the cloud's own API",
	"ee/engine/db/rds/api.go Client(SiteRDS)":                                      "asks the cloud's own API",
}

// clientsIn returns each airgap.Client and airgap.Transport a file makes, with
// the site it is for.
func clientsIn(t *testing.T, path string, src any) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	require.NoError(t, err)
	// The name the file gives the package, so that an import under another name
	// is seen. One with a dot has no name to look for and is refused.
	name := ""
	for _, imp := range file.Imports {
		at, err := strconv.Unquote(imp.Path.Value)
		require.NoError(t, err)
		if at != "github.com/antifailure/antifailure/engine/pkg/airgap" {
			continue
		}
		name = "airgap"
		if imp.Name != nil {
			name = imp.Name.Name
		}
		require.NotEqual(t, ".", name, "%s imports airgap with a dot, so its clients cannot be seen", path)
	}
	if name == "" {
		return nil
	}
	isAirgap := func(e ast.Expr, fn string) bool {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != fn {
			return false
		}
		pkg, ok := sel.X.(*ast.Ident)
		return ok && pkg.Name == name
	}
	sites := map[string]string{}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		// A file may name a site of its own: const airgapSite = airgap.Site("x").
		if spec, ok := n.(*ast.ValueSpec); ok && len(spec.Names) == 1 && len(spec.Values) == 1 {
			if call, ok := spec.Values[0].(*ast.CallExpr); ok && isAirgap(call.Fun, "Site") && len(call.Args) == 1 {
				if lit, ok := call.Args[0].(*ast.BasicLit); ok {
					sites[spec.Names[0].Name] = strings.Trim(lit.Value, `"`)
				}
			}
		}
		sel, ok := n.(*ast.CallExpr)
		if !ok || len(sel.Args) == 0 || (!isAirgap(sel.Fun, "Client") && !isAirgap(sel.Fun, "Transport")) {
			return true
		}
		site := "a site this test cannot read"
		switch a := sel.Args[0].(type) {
		case *ast.SelectorExpr:
			site = a.Sel.Name
		case *ast.Ident:
			if named := sites[a.Name]; named != "" {
				site = named
			}
		}
		out = append(out, sel.Fun.(*ast.SelectorExpr).Sel.Name+"("+site+")")
		return true
	})
	return out
}

func TestEveryClientThatFollowsRedirectsAnywhereIsListed(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	found := map[string]bool{}
	var unlisted []string
	for _, tree := range []string{"engine", "ee"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, tree), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			made := map[string]int{}
			for _, c := range clientsIn(t, p, nil) {
				made[c]++
			}
			for c, n := range made {
				key := filepath.ToSlash(rel) + " " + c
				if n > 1 {
					key += fmt.Sprintf(" x%d", n)
				}
				if anywhere[key] == "" {
					unlisted = append(unlisted, key)
				}
				found[key] = true
			}
			return nil
		}))
	}
	require.Empty(t, unlisted, "a client that follows a redirect anywhere. If the code under test answers its "+
		"address, make it with airgap.SameOriginClient. If not, add it to the list with the reason")
	for key := range anywhere {
		require.True(t, found[key], "%s is on the list and no longer in the code", key)
	}
}

// The test above passes on a tree it cannot read, so this one shows that it sees
// each way such a client is written, and none that is safe.
func TestTheListSeesEveryWayAClientIsWritten(t *testing.T) {
	t.Parallel()
	const src = `package p
import guard "github.com/antifailure/antifailure/engine/pkg/airgap"
const mine = guard.Site("the new probe")
var a, a2 = guard.Client(guard.SiteOracle, time.Second), guard.Client(guard.SiteOracle, 0)
var b = &http.Client{Transport: guard.Transport(mine)}
func f(s guard.Site) { guard.Client(s, 0).Get("http://app") }
var safe = guard.SameOriginClient(guard.SiteOracle, time.Second, 0)
`
	want := []string{"Client(SiteOracle)", "Client(SiteOracle)", "Transport(the new probe)", "Client(a site this test cannot read)"}
	require.Equal(t, want, clientsIn(t, "invented.go", src))
	require.Equal(t, want, clientsIn(t, "invented.go", strings.NewReplacer("import guard ", "import ", "guard.", "airgap.").Replace(src)))
}
