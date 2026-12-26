package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
)

// A capability that runs inside the whole check needs no command and no tool
// of its own. `af test` and the MCP tool check_change run the same function,
// so whatever that function reaches, both surfaces reach.
//
// The proof has three parts, and all of them are read from type checked code:
//
//  1. The function the command line puts in mcp.Config.CheckChange reaches the
//     capability.
//  2. The `af test` command reaches it too.
//  3. mcp.Serve reads that field, or something it calls does.
//
// "Reaches" follows every function, closure and variable used in a
// body, inside engine/internal/cli and engine/internal/workload. A call through
// an interface those packages declare is followed into each of their types that
// implements it, which is thinner evidence, and -list names the type. A call
// through a field that was filled in somewhere else is not followed, so such a
// capability is reported as missing. It cannot tell that a branch is never taken.
const (
	cliPkg         = "engine/internal/cli"
	mcpPkg         = "engine/internal/mcp"
	configType     = "Config"
	checkField     = "CheckChange"
	serveFunc      = "Serve"
	rootCommand    = "af"
	testCommand    = "test"
	throughCheck   = "check_change"
	commandPointer = "*github.com/spf13/cobra.Command"
)

// throughTheCheck returns the capabilities both surfaces reach through the
// whole check, with the call sites. It returns none, and says why in a
// sentence, when the check is not wired to the MCP server.
func throughTheCheck(t *loadedTree, recv types.Type) (map[string][]site, string, error) {
	field := checkChangeField(t.byDir[mcpPkg])
	if field == nil {
		return nil, fmt.Sprintf("%s.%s has no field %s yet", mcpPkg, configType, checkField), nil
	}
	mcp := newGraph(t, mcpPkg)
	serve := t.byDir[mcpPkg].Types.Scope().Lookup(serveFunc)
	if serve == nil {
		return nil, "", fmt.Errorf("%s has no function %s, so it is unknown what the server runs", mcpPkg, serveFunc)
	}
	if !mcp.from(mcp.bodies[serve]).reads[field] {
		return nil, fmt.Sprintf("nothing %s runs reads %s.%s", serveFunc, configType, checkField), nil
	}

	cli := newGraph(t, cliPkg, workloadPkg)
	handed := assignedTo(t.byDir[cliPkg], field)
	if len(handed) == 0 {
		return nil, fmt.Sprintf("the command line never sets %s.%s", configType, checkField), nil
	}
	command, err := testCommandNode(t.byDir[cliPkg])
	if err != nil {
		return nil, "", err
	}
	byTest := sitesIn(t, cli.from(command), recv)
	byTool := sitesIn(t, cli.from(handed...), recv)
	out := map[string][]site{}
	for name, sites := range byTool {
		if len(byTest[name]) > 0 {
			out[name] = sites
		}
	}
	return out, "", nil
}

func checkChangeField(pkg *packages.Package) *types.Var {
	obj := pkg.Types.Scope().Lookup(configType)
	if obj == nil {
		return nil
	}
	fields, isStruct := obj.Type().Underlying().(*types.Struct)
	if !isStruct {
		return nil
	}
	for i := range fields.NumFields() {
		if f := fields.Field(i); f.Name() == checkField {
			return f
		}
	}
	return nil
}

// assignedTo finds every value the package gives the field.
func assignedTo(pkg *packages.Package, field *types.Var) []ast.Node {
	var out []ast.Node
	keep := func(value ast.Expr) {
		if !pkg.TypesInfo.Types[value].IsNil() {
			out = append(out, value)
		}
	}
	for _, f := range pkg.Syntax {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.KeyValueExpr:
				if key, isIdent := n.Key.(*ast.Ident); isIdent && pkg.TypesInfo.Uses[key] == field {
					keep(n.Value)
				}
			case *ast.AssignStmt:
				for i, left := range n.Lhs {
					sel, isSel := left.(*ast.SelectorExpr)
					if isSel && pkg.TypesInfo.Uses[sel.Sel] == field && len(n.Rhs) == len(n.Lhs) {
						keep(n.Rhs[i])
					}
				}
			}
			return true
		})
	}
	return out
}

// testCommandNode finds the function that builds `af test`. Other commands
// have a test of their own, as `af model test` does, so it has to be one that
// the function building af itself uses.
func testCommandNode(pkg *packages.Package) (ast.Node, error) {
	roots := commandsCalled(pkg, rootCommand)
	atTop := map[types.Object]bool{}
	for _, root := range roots {
		ast.Inspect(root.Body, func(n ast.Node) bool {
			if id, isIdent := n.(*ast.Ident); isIdent {
				atTop[pkg.TypesInfo.Uses[id]] = true
			}
			return true
		})
	}
	var found []ast.Node
	for _, fn := range commandsCalled(pkg, testCommand) {
		if atTop[pkg.TypesInfo.Defs[fn.Name]] {
			found = append(found, fn.Body)
		}
	}
	if len(found) != 1 {
		return nil, fmt.Errorf(
			"%d top level commands in %s are called %q and one was expected, so it is unknown what af test runs",
			len(found), cliPkg, testCommand)
	}
	return found[0], nil
}

// commandsCalled finds the functions that build a command with this name.
func commandsCalled(pkg *packages.Package, name string) []*ast.FuncDecl {
	var found []*ast.FuncDecl
	for _, f := range pkg.Syntax {
		for _, d := range f.Decls {
			fn, isFunc := d.(*ast.FuncDecl)
			if !isFunc || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				kv, isKV := n.(*ast.KeyValueExpr)
				if !isKV {
					return true
				}
				key, isIdent := kv.Key.(*ast.Ident)
				if !isIdent || key.Name != "Use" {
					return true
				}
				v := pkg.TypesInfo.Types[kv.Value].Value
				if v != nil && v.Kind() == constant.String {
					if words := strings.Fields(constant.StringVal(v)); len(words) > 0 && words[0] == name {
						found = append(found, fn)
					}
				}
				return true
			})
		}
	}
	return found
}

// graph holds what each function and variable is made of.
type graph struct {
	tree   *loadedTree
	bodies map[types.Object]ast.Node
	pkgOf  []*packages.Package
}

func newGraph(t *loadedTree, dirs ...string) *graph {
	g := &graph{tree: t, bodies: map[types.Object]ast.Node{}}
	for _, d := range dirs {
		pkg := t.byDir[d]
		g.pkgOf = append(g.pkgOf, pkg)
		for _, f := range pkg.Syntax {
			// A closure kept in a local variable and handed over by name.
			ast.Inspect(f, func(n ast.Node) bool {
				set, isSet := n.(*ast.AssignStmt)
				if !isSet || set.Tok != token.DEFINE || len(set.Lhs) != len(set.Rhs) {
					return true
				}
				for i, left := range set.Lhs {
					if id, isIdent := left.(*ast.Ident); isIdent && pkg.TypesInfo.Defs[id] != nil {
						g.bodies[pkg.TypesInfo.Defs[id]] = set.Rhs[i]
					}
				}
				return true
			})
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if d.Body != nil {
						g.bodies[pkg.TypesInfo.Defs[d.Name]] = d.Body
					}
				case *ast.GenDecl:
					for _, s := range d.Specs {
						v, isVar := s.(*ast.ValueSpec)
						if !isVar || d.Tok != token.VAR {
							continue
						}
						for i, name := range v.Names {
							if len(v.Values) == len(v.Names) {
								g.bodies[pkg.TypesInfo.Defs[name]] = v.Values[i]
							} else if len(v.Values) == 1 {
								g.bodies[pkg.TypesInfo.Defs[name]] = v.Values[0]
							}
						}
					}
				}
			}
		}
	}
	return g
}

// walked is everything used in the bodies reached from one start.
type walked struct {
	uses  map[use]bool
	reads map[*types.Var]bool
}

// use is one mention of a function. through names the type an interface call
// was followed into, and is empty for every other mention.
type use struct {
	at      *ast.Ident
	fn      *types.Func
	pkg     *packages.Package
	through string
}

func (g *graph) from(starts ...ast.Node) walked {
	out := walked{uses: map[use]bool{}, reads: map[*types.Var]bool{}}
	seen := map[ast.Node]bool{}
	next := append([]ast.Node(nil), starts...)
	for len(next) > 0 {
		body := next[0]
		next = next[1:]
		if body == nil || seen[body] {
			continue
		}
		seen[body] = true
		pkg := g.packageOf(body)
		written := map[*ast.Ident]bool{}
		ast.Inspect(body, func(n ast.Node) bool {
			// Setting a field is not reading it.
			if set, isSet := n.(*ast.AssignStmt); isSet {
				for _, left := range set.Lhs {
					if sel, isSel := left.(*ast.SelectorExpr); isSel {
						written[sel.Sel] = true
					}
				}
			}
			if kv, isKV := n.(*ast.KeyValueExpr); isKV {
				if key, isIdent := kv.Key.(*ast.Ident); isIdent {
					written[key] = true
				}
			}
			// Neither is comparing it, which is how a server says that the
			// check is not there.
			if cmp, isCmp := n.(*ast.BinaryExpr); isCmp {
				for _, side := range []ast.Expr{cmp.X, cmp.Y} {
					if sel, isSel := side.(*ast.SelectorExpr); isSel {
						written[sel.Sel] = true
					}
				}
			}
			if sel, isSel := n.(*ast.SelectorExpr); isSel {
				for through, fn := range g.behind(pkg.TypesInfo.Selections[sel]) {
					out.uses[use{at: sel.Sel, fn: fn, pkg: pkg, through: through}] = true
					next = append(next, g.bodies[fn.Origin()])
				}
			}
			id, isIdent := n.(*ast.Ident)
			if !isIdent {
				return true
			}
			obj := pkg.TypesInfo.Uses[id]
			switch obj := obj.(type) {
			case *types.Func:
				out.uses[use{at: id, fn: obj, pkg: pkg}] = true
				// A function that builds a command does not run it. Without
				// this, one mention of the root command reaches everything.
				if !buildsCommand(obj) {
					next = append(next, g.bodies[obj.Origin()])
				}
			case *types.Var:
				if obj.IsField() && !written[id] {
					out.reads[obj] = true
				}
				next = append(next, g.bodies[obj])
			}
			return true
		})
	}
	return out
}

// behind finds what a call through an interface can land on: the method of each
// type in these packages that implements it. Only an interface these packages
// declare is followed. A common one, such as error, would lead everywhere.
func (g *graph) behind(call *types.Selection) map[string]*types.Func {
	if call == nil {
		return nil
	}
	named, isNamed := types.Unalias(call.Recv()).(*types.Named)
	if !isNamed || !types.IsInterface(named) || !g.declares(named.Obj().Pkg()) {
		return nil
	}
	out := map[string]*types.Func{}
	for _, p := range g.pkgOf {
		for _, name := range p.Types.Scope().Names() {
			t, isType := p.Types.Scope().Lookup(name).(*types.TypeName)
			if !isType || types.IsInterface(t.Type()) {
				continue
			}
			pointer := types.NewPointer(t.Type())
			if !types.Implements(pointer, named.Underlying().(*types.Interface)) {
				continue
			}
			method, _, _ := types.LookupFieldOrMethod(pointer, true, call.Obj().Pkg(), call.Obj().Name())
			if fn, isFunc := method.(*types.Func); isFunc {
				out[name] = fn
			}
		}
	}
	return out
}

func (g *graph) declares(pkg *types.Package) bool {
	for _, p := range g.pkgOf {
		if p.Types == pkg {
			return true
		}
	}
	return false
}

func (g *graph) packageOf(n ast.Node) *packages.Package {
	for _, p := range g.pkgOf {
		for _, f := range p.Syntax {
			if f.FileStart <= n.Pos() && n.Pos() < f.FileEnd {
				return p
			}
		}
	}
	return g.pkgOf[0]
}

func buildsCommand(fn *types.Func) bool {
	sig, isSig := fn.Type().(*types.Signature)
	if !isSig {
		return false
	}
	for i := range sig.Results().Len() {
		if types.TypeString(sig.Results().At(i).Type(), nil) == commandPointer {
			return true
		}
	}
	return false
}

// sitesIn keeps the uses that land on the capability type.
func sitesIn(t *loadedTree, w walked, recv types.Type) map[string][]site {
	out := map[string][]site{}
	for u := range w.uses {
		if found, ok := siteOf(t, u.pkg, u.at, u.fn, recv); ok {
			if u.through != "" {
				found.through = u.through
			}
			found.where += " in " + throughCheck
			out[u.fn.Name()] = append(out[u.fn.Name()], found)
		}
	}
	for name := range out {
		sort.Slice(out[name], func(i, j int) bool { return out[name][i].where < out[name][j].where })
	}
	return out
}
