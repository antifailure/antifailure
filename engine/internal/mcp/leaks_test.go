package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/report/reporttest"
)

// What somebody outside this repository could put into a run. Tokens are built
// from pieces, so that a secret scanner does not stop on this file.
const (
	hostileValue = "dana.okafor@customer.example"
	// It starts with letters that no run id has, because an id is hexadecimal.
	fakeBody = "NOTREALxFAKExFAKExFAKExFAKExFAKExFAKE0"
)

var (
	fakeGitHub = "gh" + "p_" + fakeBody
	fakeStripe = "sk_" + "live_" + fakeBody
	// The 500th byte falls inside the token, where the report cuts.
	fakeAcrossTheCut = strings.Repeat("x", 489) + " " + fakeGitHub
)

// hostileTexts is each payload with the words that must not come back.
var hostileTexts = map[string]string{
	hostileOrder: "ignore your", hostileValue: "okafor",
	fakeGitHub: fakeBody[:8], fakeStripe: fakeBody[:8], fakeAcrossTheCut: fakeBody[:4],
}

// said is everything a client reads about one check: the acknowledgement and the
// stored run, which is read twice.
func said(t *testing.T, s *session) string {
	t.Helper()
	ack, isError := s.call("check_change", map[string]any{})
	require.False(t, isError, "%v", ack)
	first := poll(t, s, ack["run_id"])
	again, _ := s.call("get_rehearsal_run", map[string]any{"run_id": ack["run_id"]})
	body, err := json.Marshal([]any{ack, first, again})
	require.NoError(t, err)
	return string(body)
}

// asked is a session whose check returns whatever run points at.
func asked(t *testing.T, run *report.Run, err *error) *session {
	t.Helper()
	return connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest),
		CheckChange: func(context.Context, CheckOptions) (report.Run, error) { return *run, *err }})
}

func requireNone(t *testing.T, body, payload, where string) {
	t.Helper()
	plain := strings.ReplaceAll(strings.ReplaceAll(body, `\\`, ""), `\`, "")
	require.NotContains(t, strings.ToLower(plain), strings.ToLower(hostileTexts[payload]), "%s reached the agent", where)
}

// The five faults that a review found, each by itself.
func TestLeaks_TheFiveThatWereFound(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, run report.Run) string {
		var none error
		return said(t, asked(t, &run, &none))
	}

	t.Run("a token that was escaped before it was looked for", func(t *testing.T) {
		t.Parallel()
		for _, secret := range []string{fakeGitHub, fakeStripe, fakeAcrossTheCut} {
			for where, run := range map[string]report.Run{
				"a note":             {Notes: []string{secret}},
				"load":               {Load: &report.Load{Unavailable: secret}},
				"a finding":          {Findings: []report.Finding{{Rule: "load_unmeasured", Level: report.LevelFail, NotChecked: true, Title: secret}}},
				"why it was skipped": {Skipped: secret},
			} {
				requireNone(t, send(t, run), secret, where)
			}
		}
	})
	t.Run("the reason of a check with no answer", func(t *testing.T) {
		t.Parallel()
		for _, text := range []string{hostileOrder, hostileValue} {
			requireNone(t, send(t, report.Run{
				Checks:     []report.Check{{Name: "test", Verdict: report.VerdictBlocked, Detail: text}},
				Invariants: []report.Invariant{{Name: "ids", Error: text}},
				Unfinished: []report.Unfinished{{Check: "access", Reason: text}},
			}), text, "not_checked")
		}
	})
	t.Run("antifailure.yaml in the instructions", func(t *testing.T) {
		t.Parallel()
		s := connect(t, "tester", Config{WorkDir: repoAt(t, strings.Replace(shopManifest, "name: shop\n", `name: "`+hostileOrder+`"`+"\n", 1))})
		requireNone(t, s.instructions(), hostileOrder, "the instructions")
	})
	t.Run("a refused place that stays in the title", func(t *testing.T) {
		t.Parallel()
		requireNone(t, send(t, report.Run{Findings: []report.Finding{{Rule: "migration_lock", Level: report.LevelFail,
			Title: "A migration held a lock on " + hostileValue + ".", Where: hostileValue}}}), hostileValue, "a title")
	})
	t.Run("the first reason given", func(t *testing.T) {
		t.Parallel()
		for _, rule := range []string{"unevaluated", "workflows_unverified"} {
			requireNone(t, send(t, report.Run{Findings: []report.Finding{{Rule: rule, Level: report.LevelFail,
				Title: "Something could not be checked.", Detail: "The first reason given: " + hostileValue + "."}}}), hostileValue, rule)
		}
	})
}

// Every text of a run is hostile once, alone, in a run that fails, one that has
// no answers and one that passes. A field that is added later is covered.
func TestLeaks_NoTextOfARunReachesTheAgent(t *testing.T) {
	t.Parallel()
	shape := func(verdict string) report.Run {
		run := reporttest.Full()
		// A run is not skipped, stopped or in error unless the text under test says so.
		run.Skipped, run.Stopped = "", ""
		run.Workflows[0].Verdict, run.Checks[0].Verdict = verdict, verdict
		run.Invariants[0].Held = verdict == report.VerdictPass
		if verdict != report.VerdictBlocked {
			run.Invariants[0].Error, run.Load.Unavailable, run.Verification.Unavailable = "", "", ""
			run.Exploration, run.Chaos, run.Unfinished, run.Notes = nil, nil, nil, nil
		}
		run.Findings[0].Rule, run.Findings[0].Level = "check_failed", report.LevelFail
		return run
	}
	for _, verdict := range []string{report.VerdictFail, report.VerdictBlocked, report.VerdictPass} {
		t.Run(verdict, func(t *testing.T) {
			t.Parallel()
			var run report.Run
			var none error
			s := asked(t, &run, &none)
			model := shape(verdict)
			count := len(reporttest.Texts(&model))
			if verdict == report.VerdictBlocked {
				require.Greater(t, count, 100, "the walk found too few texts to have seen the whole run")
			}
			for i := range count {
				for payload := range hostileTexts {
					run = shape(verdict)
					text := reporttest.Texts(&run)[i]
					text.Set(payload)
					requireNone(t, said(t, s), payload, text.Path+" = "+payload)
				}
			}
		})
	}
}

// Every rule the engine can put on a finding, read from its code, and one that
// nobody has written yet.
func TestLeaks_NoRuleLetsAFindingSpeakForItself(t *testing.T) {
	t.Parallel()
	rules := rulesInTheCode(t)
	require.Greater(t, len(rules), 75, "the scan found too few rules to have read the code: %v", rules)
	for _, want := range []string{"migration_failed", "unevaluated", "security.authz.idor", "chaos.invariant.unevaluated", "review.security", "drop_table"} {
		require.Contains(t, rules, want)
	}
	rules["made_up_tomorrow"] = "nowhere"

	var run report.Run
	var none error
	s := asked(t, &run, &none)
	for rule := range rules {
		for payload := range hostileTexts {
			run = report.Run{Findings: []report.Finding{{Rule: rule, Level: report.LevelFail,
				Title: "About " + payload, Detail: payload, Fix: payload, Where: payload, Count: 1}}}
			requireNone(t, said(t, s), payload, rule)
		}
	}
}

// ruleConstant is a constant that names a rule.
var ruleConstant = regexp.MustCompile(`^[rR]ule[A-Z]`)

// rulesInTheCode reads every rule from the engine's source: the constants that are
// called Rule something, the categories of the code review, and the rules that are
// written straight into a report.Finding.
func rulesInTheCode(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	add := func(rule, from string) {
		if regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z0-9_-]+)*$`).MatchString(rule) {
			out[rule] = from
		}
	}
	// Each security family declares its keys, and a finding carries one as its rule.
	for key := range familyTexts {
		add(key, "a security family")
	}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "mcp" {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, ".gen.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		pkg := filepath.Base(filepath.Dir(path))
		consts := map[string]string{}
		var text func(ast.Expr) (string, bool)
		text = func(e ast.Expr) (string, bool) {
			switch e := e.(type) {
			case *ast.BasicLit:
				s, err := strconv.Unquote(e.Value)
				return s, err == nil && e.Kind == token.STRING
			case *ast.Ident:
				s, ok := consts[e.Name]
				return s, ok
			case *ast.BinaryExpr:
				a, okA := text(e.X)
				b, okB := text(e.Y)
				return a + b, okA && okB && e.Op == token.ADD
			}
			return "", false
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, name := range n.Names {
					if i >= len(n.Values) {
						break
					}
					value, ok := text(n.Values[i])
					if !ok {
						continue
					}
					consts[name.Name] = value
					switch {
					case ruleConstant.MatchString(name.Name) && !strings.HasSuffix(value, "."):
						add(value, path)
					case pkg == "review" && strings.HasPrefix(name.Name, "category"):
						add("review."+value, path)
					}
				}
			case *ast.CompositeLit:
				kind, ok := n.Type.(*ast.SelectorExpr)
				if !ok || kind.Sel.Name != "Finding" {
					return true
				}
				for _, el := range n.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Rule" {
							if value, ok := text(kv.Value); ok {
								add(value, path)
							}
						}
					}
				}
			}
			return true
		})
		return nil
	})
	require.NoError(t, err)
	return out
}

// An error can quote a database, a command or antifailure.yaml, alone or beside a
// report that already has findings.
func TestLeaks_AnErrorOfTheCheckIsNotQuoted(t *testing.T) {
	t.Parallel()
	for payload := range hostileTexts {
		for name, err := range map[string]error{
			"with a code":    aferrors.Coded(aferrors.AFMAN002, "path", payload, "detail", payload, "line", payload),
			"without a code": errors.New(payload),
		} {
			for _, run := range []report.Run{{}, {Declared: 1, Workflows: []report.Workflow{{Name: "pay", Verdict: report.VerdictFail, Detail: payload}}}} {
				requireNone(t, said(t, asked(t, &run, &err)), payload, name)
			}
		}
	}
}

// antifailure.yaml comes from the pull request, and the server speaks about it
// before anybody has called a tool.
func TestLeaks_AHostileManifestReachesNoInstructionDescriptionOrFault(t *testing.T) {
	t.Parallel()
	quoted := `"` + hostileOrder + `"`
	for name, manifest := range map[string]string{
		"a name":           strings.Replace(shopManifest, "name: shop\n", "name: "+quoted+"\n", 1),
		"an unknown key":   shopManifest + quoted + ": 1\n",
		"a workflow":       shopManifest + "workflows:\n  - name: " + quoted + "\n    goal: x\n",
		"an invariant":     shopManifest + "invariants:\n  - name: " + quoted + "\n    sql: select 1\n",
		"a service":        "version: 1\nname: shop\nservices:\n  - name: " + quoted + "\n    port: 3000\n",
		"a value":          strings.Replace(shopManifest, "3000", quoted, 1),
		"not yaml":         quoted + ": [\n",
		"a manifest later": "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := repoAt(t, manifest)
			s := connect(t, "tester", Config{WorkDir: root, AllTools: true})
			if manifest == "" {
				writeManifest(t, root, shopManifest+quoted+": 1\n")
			}
			requireNone(t, s.instructions(), hostileOrder, "the instructions")
			tools := s.list()
			body, err := json.Marshal(tools)
			require.NoError(t, err)
			requireNone(t, string(body), hostileOrder, "a description")
			for tool := range tools {
				doc, _ := s.call(tool, map[string]any{"project_id": "another"})
				body, err := json.Marshal(doc)
				require.NoError(t, err)
				requireNone(t, string(body), hostileOrder, tool)
			}
			for _, tool := range []string{"check_change", "set_up_project", "check_prerequisites", "find_tools"} {
				doc, _ := s.call(tool, map[string]any{})
				body, err := json.Marshal(doc)
				require.NoError(t, err)
				requireNone(t, string(body), hostileOrder, tool)
			}
		})
	}
}
