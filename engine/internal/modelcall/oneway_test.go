package modelcall

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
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

// editioncheck is the name under which tools/editioncheck keeps ee while it runs
// the community build. Nothing else makes that folder.
const editioncheck = ".ee-hidden-by-editioncheck"

// trees are the folders with code that ships. The community build has no ee, and
// only editioncheck makes one here. An ee that is gone for any other reason would
// pass as clean without having been read, so that is an error.
func trees(root string) ([]string, error) {
	info, err := os.Stat(filepath.Join(root, "ee"))
	if err == nil {
		if !info.IsDir() {
			return nil, fmt.Errorf("%s is not a folder", filepath.Join(root, "ee"))
		}
		return []string{"engine", "ee"}, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if away, awayErr := os.Stat(filepath.Join(root, editioncheck)); awayErr != nil || !away.IsDir() {
		return nil, fmt.Errorf("ee is missing and tools/editioncheck did not take it away, so its code would not be read: %w", err)
	}
	return []string{"engine"}, nil
}

func TestAMissingEnterpriseFolderIsOnlyFineInTheCommunityBuild(t *testing.T) {
	t.Parallel()
	folder := func(names ...string) string {
		root := t.TempDir()
		for _, n := range names {
			require.NoError(t, os.Mkdir(filepath.Join(root, n), 0o755))
		}
		return root
	}
	got, err := trees(folder("engine", "ee"))
	require.NoError(t, err)
	require.Equal(t, []string{"engine", "ee"}, got)

	got, err = trees(folder("engine", editioncheck))
	require.NoError(t, err)
	require.Equal(t, []string{"engine"}, got)

	_, err = trees(folder("engine"))
	require.ErrorContains(t, err, "ee is missing")
	_, err = trees(folder("engine", "enterprise"))
	require.ErrorContains(t, err, "ee is missing")

	root := folder("engine")
	require.NoError(t, os.WriteFile(filepath.Join(root, "ee"), nil, 0o600))
	_, err = trees(root)
	require.ErrorContains(t, err, "is not a folder")
}

// A second client would be a second way out, past every guard here. So a new one
// has to be named above, with a reason somebody reads.
func TestNothingElseCallsAModel(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	used, read := map[string]bool{}, map[string]int{}
	tops, err := trees(root)
	require.NoError(t, err)
	for _, top := range tops {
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
			read[top]++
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
	require.Greater(t, read["engine"], 500, "the code was not found, so nothing was checked")
	if len(tops) == 1 {
		t.Log("the community build has no ee, so only engine was read")
	} else {
		require.Greater(t, read["ee"], 20, "the code in ee was not found, so it was not checked")
	}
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
