package main

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// checkTree is an engine whose whole check runs Scan, through a helper, and
// Rehearse, through a table. It runs Compare through an interface whose type
// here only embeds the orchestrator, as the real one does. Up is run by the test command alone, and Extra by
// the tool alone.
func checkTree(t *testing.T, change func(files map[string]string)) *loadedTree {
	t.Helper()
	const module = "github.com/antifailure/antifailure/engine"
	files := map[string]string{
		"engine/go.mod": "module " + module + "\n\ngo 1.26.0\n\n" +
			"require github.com/spf13/cobra v0.0.0\n\nreplace github.com/spf13/cobra => ./cobra\n",
		"engine/cobra/go.mod": "module github.com/spf13/cobra\n\ngo 1.26.0\n",
		"engine/cobra/cobra.go": `package cobra

type Command struct {
	Use  string
	RunE func() error
}

func (c *Command) AddCommand(...*Command) {}
`,
		"engine/internal/env/env.go": `package env

type Orchestrator struct{}

func (o *Orchestrator) Up() error       { return nil }
func (o *Orchestrator) Scan() error     { return nil }
func (o *Orchestrator) Rehearse() error { return nil }
func (o *Orchestrator) Extra() error    { return nil }
func (o *Orchestrator) Compare() error  { return nil }
func (o *Orchestrator) Golden() error   { return nil }
`,
		"engine/internal/workload/run.go": `package workload

import "` + module + `/internal/env"

func Scan(o *env.Orchestrator) error { return o.Scan() }

func Nothing() error { return nil }
`,
		"engine/internal/mcp/serve.go": `package mcp

import "` + module + `/internal/env"

type Config struct{ CheckChange func() error }

func Serve(cfg Config, o *env.Orchestrator) error { return register(cfg) }

func register(cfg Config) error { return newTool(cfg.CheckChange) }

func newTool(check func() error) error { return check() }
`,
		"engine/internal/cli/check.go": `package cli

import (
	"` + module + `/internal/env"
	"` + module + `/internal/workload"
)

var steps = []func(*env.Orchestrator) error{rehearse}

func rehearse(o *env.Orchestrator) error { return o.Rehearse() }

type target interface {
	Compare() error
	mark()
}

type liveTarget struct{ *env.Orchestrator }

func (liveTarget) mark() {}

func runCheck(t target) error { return t.Compare() }

func CheckChange() error {
	o := &env.Orchestrator{}
	if err := runCheck(liveTarget{o}); err != nil {
		return err
	}
	for _, s := range steps {
		if err := s(o); err != nil {
			return err
		}
	}
	return workload.Scan(o)
}
`,
		"engine/internal/cli/commands.go": `package cli

import (
	"github.com/spf13/cobra"

	"` + module + `/internal/env"
	"` + module + `/internal/mcp"
)

func newRoot() *cobra.Command {
	root := &cobra.Command{Use: "af"}
	root.AddCommand(newTest(), newGolden(), newMCP())
	return root
}

func newTest() *cobra.Command {
	return &cobra.Command{Use: "test [name]", RunE: func() error {
		_ = newRoot
		if err := (&env.Orchestrator{}).Up(); err != nil {
			return err
		}
		return CheckChange()
	}}
}

func newGolden() *cobra.Command {
	c := &cobra.Command{Use: "golden", RunE: func() error { return (&env.Orchestrator{}).Golden() }}
	c.AddCommand(newGoldenTest())
	return c
}

// Another command's own test, as af model test is.
func newGoldenTest() *cobra.Command { return &cobra.Command{Use: "test"} }

func newMCP() *cobra.Command {
	return &cobra.Command{Use: "mcp", RunE: func() error {
		check := func() error {
			_ = newRoot
			if err := (&env.Orchestrator{}).Extra(); err != nil {
				return err
			}
			return CheckChange()
		}
		return mcp.Serve(mcp.Config{CheckChange: check}, nil)
	}}
}
`,
	}
	if change != nil {
		change(files)
	}
	root := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := load(root)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func shared(t *testing.T, tree *loadedTree) ([]string, string, error) {
	t.Helper()
	_, recv, err := capabilities(tree)
	if err != nil {
		t.Fatal(err)
	}
	found, whyNot, err := throughTheCheck(tree, recv)
	var names []string
	for name := range found {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, whyNot, err
}

func TestWhatTheWholeCheckRunsIsReachableFromBothSurfaces(t *testing.T) {
	t.Parallel()
	tree := checkTree(t, nil)
	// Not Up, which only the command runs. Not Extra, which only the tool
	// runs. Not Golden, which is another command beside it in the same root.
	names, whyNot, err := shared(t, tree)
	if err != nil || whyNot != "" || !reflect.DeepEqual(names, []string{"Compare", "Rehearse", "Scan"}) {
		t.Fatalf("got %v, %q, %v", names, whyNot, err)
	}

	// The decision itself: Scan needs no tool of its own, and Golden still
	// does.
	caps, recv, err := capabilities(tree)
	if err != nil {
		t.Fatal(err)
	}
	found, _, err := throughTheCheck(tree, recv)
	if err != nil {
		t.Fatal(err)
	}
	reach := map[string]map[string][]site{
		"cli": callSites(tree, []string{cliPkg, workloadPkg}, recv),
		"mcp": {},
	}
	countForBoth(reach, found)
	uncovered, _, _, covered, _, _ := gaps(caps, reach, nil)
	if covered != 3 || !strings.Contains(strings.Join(uncovered, "\n"), "Golden") {
		t.Fatalf("covered %d, uncovered %v", covered, uncovered)
	}
}

// Each link of the proof is cut alone. A capability must stop counting when
// any one of them is gone.
func TestACutLinkStopsTheWholeCheckFromCounting(t *testing.T) {
	t.Parallel()
	const (
		serve    = "engine/internal/mcp/serve.go"
		check    = "engine/internal/cli/check.go"
		commands = "engine/internal/cli/commands.go"
	)
	for _, tc := range []struct {
		name, file, old, new string
		want                 []string
		whyNot, fails        string
	}{
		{"the server never reads the field", serve, "newTool(cfg.CheckChange)", "newTool(nil)", nil, "reads", ""},
		{"the server only compares the field", serve, "return newTool(cfg.CheckChange)",
			"if cfg.CheckChange == nil {\n\t\treturn nil\n\t}\n\treturn newTool(nil)", nil, "reads", ""},
		{"Serve does not call what reads it", serve, "{ return register(cfg) }", "{ return nil }", nil, "reads", ""},
		{"there is no field", serve, "CheckChange func() error }",
			"Other func() error }\n\nfunc (c Config) CheckChange() error { return nil }", nil, "no field", ""},
		{"the command line sets it to nil", commands, "return mcp.Serve(mcp.Config{CheckChange: check}, nil)",
			"_ = check\n\t\treturn mcp.Serve(mcp.Config{CheckChange: nil}, nil)", nil, "never sets", ""},
		{"af test runs something else", commands, "return err\n\t\t}\n\t\treturn CheckChange()\n\t}}", "return err\n\t\t}\n\t\treturn nil\n\t}}", nil, "", ""},
		{"the check drops a step", check, "return workload.Scan(o)", "return workload.Nothing()", []string{"Compare", "Rehearse"}, "", ""},
		{"a table loses its step", check, "error{rehearse}", "error{}", []string{"Compare", "Scan"}, "", ""},
		{"the interface call goes", check, "return t.Compare()", "return nil", []string{"Rehearse", "Scan"}, "", ""},
		{"no command is called test", commands, `"test [name]"`, `"verify"`, nil, "", "0 top level commands"},
		{"two commands are called test", commands, `"golden"`, `"test"`, nil, "", "2 top level commands"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tree := checkTree(t, func(files map[string]string) {
				if strings.Count(files[tc.file], tc.old) != 1 {
					t.Fatalf("%q is not in %s once, so nothing was cut", tc.old, tc.file)
				}
				files[tc.file] = strings.Replace(files[tc.file], tc.old, tc.new, 1)
				if tc.name == "there is no field" {
					files[commands] = strings.Replace(files[commands], "CheckChange: check", "Other: check", 1)
				}
			})
			names, whyNot, err := shared(t, tree)
			if tc.fails != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fails) {
					t.Fatalf("got %v, %q, %v", names, whyNot, err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(names, tc.want) || !strings.Contains(whyNot, tc.whyNot) {
				t.Fatalf("got %v, %q, %v and want %v, %q", names, whyNot, err, tc.want, tc.whyNot)
			}
		})
	}
}
