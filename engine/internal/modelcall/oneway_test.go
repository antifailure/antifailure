package modelcall

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// others are the files that know how a model provider is asked, beside this
// package, and why each may.
var others = map[string]string{
	"engine/internal/model/model.go":        "names the addresses, and sends nothing",
	"engine/internal/model/probe.go":        "asks whether a key works, with a fixed text of our own",
	"engine/internal/review/client.go":      "the code reviewer, which moves to this package next",
	"engine/internal/redact/redact.go":      "knows what a key looks like, to hide it",
	"engine/cmd/af-proxy/sandbox.go":        "puts a test key into the application's own request, which goes to its vendor",
	"engine/cmd/af-proxy/pagecredential.go": "knows the headers a key travels in, to report one a page sends",
	"engine/internal/detect/thirdparty.go":  "knows the hosts an application calls",
}

// asksAModel finds what each call to a provider needs, in the texts of the code.
var asksAModel = regexp.MustCompile(`(?i)x-api-key|/v1/messages|chat/completions|anthropic-version|^max_tokens$|api\.anthropic\.com|api\.openai\.com`)

// A second client would be a second way out, past every guard here. So a new one
// has to be named above, with a reason somebody reads.
func TestNothingElseCallsAModel(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	used, read := map[string]bool{}, 0
	for _, top := range []string{"engine", "ee"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, ".gen.go") {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			require.NoError(t, err)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "engine/internal/modelcall/") || rel == "engine/cmd/af-proxy/synth.go" {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
			require.NoError(t, err)
			read++
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING || !asksAModel.MatchString(strings.Trim(lit.Value, "\"`")) {
					return true
				}
				if others[rel] == "" {
					t.Errorf("%s has %s, which a call to a model needs. Send it with modelcall.Send, which takes only text that went through a guard.", rel, lit.Value)
				}
				used[rel] = true
				return true
			})
			return nil
		}))
	}
	require.Greater(t, read, 500, "the code was not found, so nothing was checked")
	for f := range others {
		require.True(t, used[f], "%s no longer asks a model, so take it off the list", f)
	}
}

// The proxy is left out above because it holds the addresses. It has no client of
// its own.
func TestTheProxySendsOnlyThroughHere(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "cmd", "af-proxy", "synth.go"), nil, 0)
	require.NoError(t, err)
	sends := 0
	ast.Inspect(file, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok {
			switch s.Sel.Name {
			case "Send":
				sends++
			case "Do", "Post", "RoundTrip", "NewRequest", "NewRequestWithContext":
				t.Errorf("synth.go calls %s itself", s.Sel.Name)
			}
		}
		return true
	})
	require.Equal(t, 1, sends)
}
