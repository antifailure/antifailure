package env

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// cacheRefs are the names the check cache goes by. A container must never reach
// any of them, so a future volume mount of the cache directory or its key fails
// this guard before it ships.
var cacheRefs = []string{"CacheLocation", "check-cache", "check-cache.key"}

// forbiddenCacheRefs is the subset of cacheRefs that src mentions.
func forbiddenCacheRefs(src string) []string {
	var found []string
	for _, ref := range cacheRefs {
		if strings.Contains(src, ref) {
			found = append(found, ref)
		}
	}
	return found
}

// serviceExecerSource is the source of every method on serviceExecer in a file, the
// code a service check runs through. Other code in the file, such as the runner that
// builds the cache, is not part of the service path and is not returned.
func serviceExecerSource(t *testing.T, path string) string {
	t.Helper()
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	return serviceExecerSourceOf(t, path, src)
}

// serviceExecerSourceOf is serviceExecerSource over bytes already read, so the guard
// can be exercised on a synthetic file.
func serviceExecerSourceOf(t *testing.T, name string, src []byte) string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	require.NoError(t, err)
	var parts []string
	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Recv == nil || len(fd.Recv.List) == 0 {
			continue
		}
		if recvTypeName(fd.Recv.List[0].Type) != "serviceExecer" {
			continue
		}
		start := fset.Position(fd.Pos()).Offset
		end := fset.Position(fd.End()).Offset
		parts = append(parts, string(src[start:end]))
	}
	require.NotEmpty(t, parts, "%s has no methods on serviceExecer, so the guard would check nothing", name)
	return strings.Join(parts, "\n")
}

// recvTypeName is the name of a method receiver's type, with a pointer removed.
func recvTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return recvTypeName(e.X)
	case *ast.Ident:
		return e.Name
	}
	return ""
}

// The local runtime and the service path of the environment never reference the
// check cache. The runtime is every Go file under runtime/local, tests included,
// and the service path is every method on serviceExecer in env/checks.go.
func TestServicePath_NeverReferencesTheCache(t *testing.T) {
	localDir := filepath.Join("..", "runtime", "local")
	var files int
	err := filepath.WalkDir(localDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(p) != ".go" {
			return nil
		}
		files++
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if found := forbiddenCacheRefs(string(data)); len(found) > 0 {
			return fmt.Errorf("%s references the check cache (%s), so a service could reach it", p, strings.Join(found, ", "))
		}
		return nil
	})
	require.NoError(t, err)
	require.Positive(t, files, "the guard must read at least one file under %s", localDir)

	service := serviceExecerSource(t, "checks.go")
	require.Empty(t, forbiddenCacheRefs(service),
		"serviceExecer, the only path from a check to a container, must not reference the check cache")
}

// The guard has to fail when the thing it guards is present. A reference to the
// cache in a service's path is flagged, and a reference that is only in the runner
// that builds the cache is not part of that path.
func TestServicePath_GuardFlagsAReferenceAndIgnoresTheRunner(t *testing.T) {
	if got := forbiddenCacheRefs("dir, id, key, err := check.CacheLocation(root)"); len(got) != 1 {
		t.Fatalf("a call to CacheLocation must be flagged, got %v", got)
	}
	if got := forbiddenCacheRefs(`mount := filepath.Join(home, "check-cache.key")`); len(got) != 2 {
		t.Fatalf("a path to the key must be flagged, got %v", got)
	}

	synthetic := []byte(`package env

func (o *Orchestrator) checkRunner() {
	check.CacheLocation(o.root)
}

func (s serviceExecer) Exec() {
	mount("check-cache")
}
`)
	service := serviceExecerSourceOf(t, "synthetic.go", synthetic)
	require.NotContains(t, service, "checkRunner", "a method that is not on serviceExecer is not part of the service path")
	require.Equal(t, []string{"check-cache"}, forbiddenCacheRefs(service),
		"the reference inside serviceExecer is flagged, and the runner's call is not part of the service path")
}
