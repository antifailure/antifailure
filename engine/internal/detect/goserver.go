package detect

import (
	"go/parser"
	"go/token"
	"iter"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// goSource answers two questions about the Go in a repository: which
// directories hold a program, and which of those programs listen for requests.
type goSource struct {
	repo *Repo
	// modules maps the directory of each go.mod to the module it declares.
	modules map[string]string
	// files maps a directory to its Go files, without tests.
	files map[string][]string
	// packages holds each directory once read, because many programs share
	// the same packages.
	packages map[string]goPackage
}

// goPackage is what one directory of Go says about serving requests.
type goPackage struct {
	main    bool
	listens bool
	port    int
	imports []string
}

func newGoSource(r *Repo) *goSource {
	if r.goSource != nil {
		return r.goSource
	}
	g := &goSource{
		repo: r, modules: map[string]string{}, files: map[string][]string{}, packages: map[string]goPackage{},
	}
	for _, mod := range r.Glob("go.mod") {
		body, _ := r.ReadString(mod)
		g.modules[dirOf(mod)] = goModulePath(body)
	}
	for _, p := range r.WithExtension(".go") {
		if !strings.HasSuffix(p, "_test.go") {
			g.files[dirOf(p)] = append(g.files[dirOf(p)], p)
		}
	}
	r.goSource = g
	return g
}

// moduleOf returns the directory of the go.mod that a directory belongs to,
// which is the nearest one above it.
func (g *goSource) moduleOf(dir string) (string, bool) {
	for {
		if _, ok := g.modules[dir]; ok {
			return dir, true
		}
		if dir == "" {
			return "", false
		}
		dir = dirOf(dir)
	}
}

// mains lists the directories of one module that hold a program, sorted. A
// directory below a nested go.mod belongs to that module and to no other.
func (g *goSource) mains(modDir string) []string {
	var out []string
	for dir := range g.files {
		if owner, ok := g.moduleOf(dir); ok && owner == modDir && g.read(dir).main {
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out
}

// server reports whether a program starts a server, and the port it binds when
// the code says so. It reads the program's own files first, then the packages
// of this repository that it imports, nearest first.
func (g *goSource) server(mainDir string) (listens bool, port int) {
	for _, pkg := range g.reachable(mainDir) {
		if pkg.listens {
			return true, pkg.port
		}
	}
	return false, 0
}

// Only a package this program imports can supply its server or flags.
func (g *goSource) reachable(mainDir string) iter.Seq2[string, goPackage] {
	return func(yield func(string, goPackage) bool) {
		seen := map[string]bool{mainDir: true}
		for queue := []string{mainDir}; len(queue) > 0; queue = queue[1:] {
			pkg := g.read(queue[0])
			if !yield(queue[0], pkg) {
				return
			}
			for _, imported := range pkg.imports {
				if dir, ok := g.dirOfImport(imported); ok && !seen[dir] {
					seen[dir] = true
					queue = append(queue, dir)
				}
			}
		}
	}
}

// dirOfImport finds the directory of an import that lives in this repository.
func (g *goSource) dirOfImport(imported string) (string, bool) {
	for dir, module := range g.modules {
		if module == "" {
			continue
		}
		if imported == module {
			return dir, len(g.files[dir]) > 0
		}
		if rest, ok := strings.CutPrefix(imported, module+"/"); ok {
			if p := path.Join(dir, rest); len(g.files[p]) > 0 {
				return p, true
			}
		}
	}
	return "", false
}

// goServeRe matches the calls that make a program wait for requests.
var goServeRe = regexp.MustCompile(`\.ListenAndServe(?:TLS)?\s*\(|\bhttp\.Serve(?:TLS)?\s*\(|\bhttp\.Server\s*\{|\bgrpc\.NewServer\s*\(|\bautocert\.NewListener\s*\(`)

// goAnyPortRe matches a listener on a port the system picks. A program does
// that to talk to itself or to a helper it starts, never to be reached by
// others, so it is no evidence of a service.
var goAnyPortRe = regexp.MustCompile("[\"`][^\"`\\s]*:0[\"`]")

// goPortRe matches a literal port given to a listener.
var goPortRe = regexp.MustCompile("(?:ListenAndServe(?:TLS)?|Listen|Run|Start)\\s*\\(\\s*(?:\"tcp\"\\s*,\\s*)?[\"`][^\"`\\s:]*:(\\d{2,5})[\"`]|\\bAddr:\\s*[\"`][^\"`\\s:]*:(\\d{2,5})[\"`]")

// goWebFrameworks are packages a program imports only to serve requests.
var goWebFrameworks = []string{
	"github.com/gin-gonic/gin", "github.com/labstack/echo", "github.com/gofiber/fiber",
	"github.com/valyala/fasthttp", "github.com/beego/beego", "github.com/kataras/iris",
	"github.com/cloudwego/hertz", "github.com/zeromicro/go-zero/rest", "github.com/gogf/gf",
	"github.com/danielgtaylor/huma", "goa.design/goa",
}

// read reads one directory's Go files.
func (g *goSource) read(dir string) goPackage {
	if pkg, ok := g.packages[dir]; ok {
		return pkg
	}
	var pkg goPackage
	for _, p := range g.files[dir] {
		body, ok := g.repo.ReadString(p)
		if !ok || goNotCompiled(body) {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), p, body, parser.ImportsOnly)
		if err != nil || file.Name == nil {
			continue
		}
		pkg.main = pkg.main || file.Name.Name == "main"
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			pkg.imports = append(pkg.imports, imported)
			for _, framework := range goWebFrameworks {
				if imported == framework || strings.HasPrefix(imported, framework+"/") {
					pkg.listens = true
				}
			}
		}
		code := strings.Join(uncommentedLines(body), "\n")
		if goServeRe.MatchString(code) && !goAnyPortRe.MatchString(code) {
			pkg.listens = true
		}
		if pkg.port == 0 {
			pkg.port = goPort(code)
		}
	}
	g.packages[dir] = pkg
	return pkg
}

// goPort returns the first literal port the code listens on, or zero.
func goPort(code string) int {
	for _, m := range goPortRe.FindAllStringSubmatch(code, -1) {
		if n, err := strconv.Atoi(m[1] + m[2]); err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return 0
}

// goNotCompiled reports a file that is not part of the program: a generated
// one, whose text is data, or one the build leaves out.
func goNotCompiled(body string) bool {
	head, _, _ := strings.Cut(body, "\npackage ")
	return strings.Contains(head, "//go:build ignore") ||
		(strings.Contains(head, "// Code generated ") && strings.Contains(head, "DO NOT EDIT."))
}
