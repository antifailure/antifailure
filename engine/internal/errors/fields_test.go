package errors

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var placeholder = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

type fieldScan struct {
	missing  []string
	checked  int
	unread   int
	compared int
	testOnly int
}

// Only a direct argument of Is is compared without showing its message.
func comparison(stack []ast.Node) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		if _, ok := stack[i].(*ast.ParenExpr); ok {
			continue
		}
		parent, ok := stack[i].(*ast.CallExpr)
		if !ok {
			return false
		}
		fun, ok := parent.Fun.(*ast.SelectorExpr)
		if !ok || fun.Sel.Name != "Is" {
			return false
		}
		pkg, ok := fun.X.(*ast.Ident)
		return ok && (pkg.Name == "errors" || pkg.Name == "stderrors" || pkg.Name == "aferrors")
	}
	return false
}

// Count calls in the test harness separately. Their messages never reach a user.
func (s *fieldScan) unfilled(t *testing.T, name string, src any) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	require.NoError(t, err)
	path := filepath.ToSlash(name)
	testOnly := strings.HasPrefix(path, "../../internal/testutil/") || strings.HasPrefix(path, "../../conformance/")
	ast.PreorderStack(file, nil, func(n ast.Node, stack []ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fun, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		at := 0
		switch fun.Sel.Name {
		case "Coded":
		case "Wrap":
			at = 1
		default:
			return true
		}
		if len(call.Args) <= at {
			return true
		}
		sel, ok := call.Args[at].(*ast.SelectorExpr)
		if !ok || !codeName.MatchString(sel.Sel.Name) {
			return true
		}
		if testOnly {
			s.testOnly++
			return true
		}
		if comparison(stack) {
			s.compared++
			return true
		}
		c := sel.Sel.Name
		entry, known := catalog[Code(c[:2]+"-"+c[2:len(c)-3]+"-"+c[len(c)-3:])]
		if !known {
			s.missing = append(s.missing, fmt.Sprintf("%s: %s is not in the catalog", fset.Position(call.Pos()), c))
			return true
		}
		given := map[string]bool{}
		fields := call.Args[at+1:]
		for i := 0; i < len(fields); i += 2 {
			lit, ok := fields[i].(*ast.BasicLit)
			if !ok || call.Ellipsis.IsValid() {
				s.unread++
				return true
			}
			key, _ := strconv.Unquote(lit.Value)
			given[key] = i+1 < len(fields)
		}
		s.checked++
		for _, m := range placeholder.FindAllStringSubmatch(entry.Message+" "+entry.NextStep, -1) {
			if !given[m[1]] {
				given[m[1]] = true
				s.missing = append(s.missing, fmt.Sprintf("%s: %s shows {%s} and the call does not give it", fset.Position(call.Pos()), entry.Code, m[1]))
			}
		}
		return true
	})
}

var codeName = regexp.MustCompile(`^AF[A-Z0-9]+[0-9]{3}$`)

func TestEveryErrorIsGivenTheValuesItsMessageShows(t *testing.T) {
	var scan fieldScan
	for _, root := range []string{"../..", "../../../ee"} {
		require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			scan.unfilled(t, path, nil)
			return nil
		}))
	}
	sort.Strings(scan.missing)
	require.Empty(t, scan.missing, strings.Join(scan.missing, "\n"))
	require.Greater(t, scan.checked, 500, "the scan reads the calls")
	t.Logf("%d calls checked, %d comparisons, %d in testutil or conformance, %d build their fields elsewhere",
		scan.checked, scan.compared, scan.testOnly, scan.unread)
}

func TestUnfilled(t *testing.T) {
	version := fieldScan{checked: 1, missing: []string{"AF-DB-004 shows {version}"}}
	for _, tc := range []struct {
		name, call string
		want       fieldScan
	}{
		{"missing", `aferrors.Coded(aferrors.AFDB004)`, version},
		{"key alone", `aferrors.Coded(aferrors.AFDB004, "version")`, version},
		{"filled", `aferrors.Wrap(err, aferrors.AFDB004, "version", version)`, fieldScan{checked: 1}},
		{"next step", `aferrors.Coded(aferrors.AFSEC001, "names", name)`, fieldScan{checked: 1, missing: []string{"AF-SEC-001 shows {sources}"}}},
		{"comparison", `errors.Is(err, aferrors.Coded(aferrors.AFDB004))`, fieldScan{compared: 1}},
		{"alias", `stderrors.Is(err, (aferrors.Coded(aferrors.AFDB004)))`, fieldScan{compared: 1}},
		{"reexport", `aferrors.Is(aferrors.Wrap(err, aferrors.AFDB004), target)`, fieldScan{compared: 1}},
		{"unrelated Is", `other.Is(err, aferrors.Coded(aferrors.AFDB004))`, version},
		{"nested", `errors.Is(show(aferrors.Coded(aferrors.AFDB004)), err)`, version},
		{"unknown", `aferrors.Coded(aferrors.AFZZZ999)`, fieldScan{missing: []string{"AFZZZ999 is not in the catalog"}}},
		{"elsewhere", `aferrors.Wrap(err, aferrors.AFDB004, fields...)`, fieldScan{unread: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got fieldScan
			got.unfilled(t, "sample.go", "package sample\nvar _ = "+tc.call)
			require.Len(t, got.missing, len(tc.want.missing))
			for i, want := range tc.want.missing {
				require.Contains(t, got.missing[i], want)
			}
			require.Equal(t, tc.want.checked, got.checked)
			require.Equal(t, tc.want.compared, got.compared)
			require.Equal(t, tc.want.unread, got.unread)
			require.Zero(t, got.testOnly)
		})
	}
}

func TestUnfilledCountsTestHelpersSeparately(t *testing.T) {
	var scan fieldScan
	for _, name := range []string{"../../internal/testutil/fakes/db.go", "../../conformance/db.go"} {
		scan.unfilled(t, name, "package sample\nvar _ = aferrors.Coded(aferrors.AFDB004)")
	}
	require.Equal(t, fieldScan{testOnly: 2}, scan)
}
