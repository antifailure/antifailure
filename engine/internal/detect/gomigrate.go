package detect

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A file of Go functions says nothing about how to run them. Look for
// a flag in the program or its packages, or an invocation of this binary.
func (g *goSource) draftMigration(s *schema.Service) {
	dir := normalizeDir(s.Path)
	mod, ok := g.moduleOf(dir)
	if !ok || !g.read(dir).main || s.Migrate != "" || s.Kind != schema.ServiceWeb || fromImage(*s) {
		return
	}
	name := goModuleName(g.modules[mod])
	if dir != mod {
		name = path.Base(dir)
	}
	// The Go buildpack always installs the program here.
	binary := "/app"
	if s.Build != nil && s.Build.Dockerfile != "" {
		body, _ := g.repo.ReadString(s.Build.Dockerfile)
		df := dockerStage(body, s.Build.Target)
		start := df.entry
		if start == "" {
			start = df.cmd
		}
		words := strings.Fields(start)
		if len(words) == 0 || !goExecutable.MatchString(words[0]) || !showable(words[0]) {
			return
		}
		binary = words[0]
		if base := path.Base(binary); base != name && base != s.Name && base != "app" && base != "server" && base != "web" {
			return
		}
	}

	// Compose can give an entrypoint just the flag. Do not start the
	// service with that same flag again after the migration finishes.
	invocation := func(words []string) string {
		if len(words) == 2 && (path.Base(words[0]) == name || path.Base(words[0]) == path.Base(binary)) && migrateFlag.MatchString(words[1]) {
			return words[1]
		}
		return ""
	}
	args := s.Args
	if len(args) == 0 {
		args = strings.Fields(s.Command)
	}
	flag := invocation(args)
	if len(args) == 1 && migrateFlag.MatchString(args[0]) {
		flag = args[0]
	}
	if flag != "" {
		s.Command, s.Args = "", nil
	}
	if flag == "" && g.hasMigrateFlag(dir) {
		flag = "-migrate"
	}
	if flag == "" {
		for _, file := range g.repo.Glob("README.md", "README", "README.rst") {
			if dirOf(file) != dir && dirOf(file) != mod {
				continue
			}
			body, _ := g.repo.ReadString(file)
			for _, line := range strings.Split(body, "\n") {
				line = strings.TrimPrefix(strings.Trim(strings.TrimSpace(line), "`"), "$ ")
				for _, part := range strings.Split(line, "`") {
					if flag = invocation(strings.Fields(part)); flag != "" {
						break
					}
				}
				if flag != "" {
					break
				}
			}
			if flag != "" {
				break
			}
		}
	}
	if flag != "" {
		s.Migrate = binary + " " + flag
	}
}

var goExecutable = regexp.MustCompile(`^(?:/|\./)?(?:[A-Za-z0-9_][A-Za-z0-9_.-]*/)*[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
var migrateFlag = regexp.MustCompile(`^-{1,2}migrate$`)

func (g *goSource) hasMigrateFlag(dir string) bool {
	for pkg := range g.reachable(dir) {
		for _, p := range g.files[pkg] {
			body, ok := g.repo.ReadString(p)
			if !ok || !strings.Contains(body, "migrate") || goNotCompiled(body) {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), p, body, parser.SkipObjectResolution)
			if err != nil {
				continue
			}
			if !slices.ContainsFunc(file.Imports, func(imp *ast.ImportSpec) bool {
				return imp.Path.Value == `"flag"` || imp.Path.Value == `"github.com/spf13/pflag"`
			}) {
				continue
			}
			for node := range ast.Preorder(file) {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					continue
				}
				fn, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !slices.Contains([]string{"Bool", "BoolVar"}, fn.Sel.Name) {
					continue
				}
				i := 0
				if fn.Sel.Name == "BoolVar" {
					i++
				}
				if len(call.Args) == i+3 {
					if lit, ok := call.Args[i].(*ast.BasicLit); ok && lit.Value == `"migrate"` {
						return true
					}
				}
			}
		}
	}
	return false
}
