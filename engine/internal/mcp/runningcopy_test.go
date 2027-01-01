package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func allowed() error { return nil }

type fakeRunningCopy struct {
	then     *env.UpToDate
	bringErr error
	drift    env.Drift
	driftErr error
	older    []string
	olderErr error
	brought  int
}

func (f *fakeRunningCopy) BringUpToDate(context.Context) (*env.UpToDate, error) {
	f.brought++
	return f.then, f.bringErr
}

func (f *fakeRunningCopy) Drifted(context.Context, *env.UpToDate) (env.Drift, error) {
	return f.drift, f.driftErr
}

func (f *fakeRunningCopy) OlderThanCode(context.Context) ([]string, error) {
	return f.older, f.olderErr
}

func upToDate(replaced ...string) *env.UpToDate { return &env.UpToDate{Replaced: replaced} }

func no() bool { return false }

// ranOn submits one experiment that uses the copy and gives back what a caller polls.
func ranOn(t *testing.T, c *fakeRunningCopy, native string, oldSettings func() bool) Result {
	t.Helper()
	b := newSecurityBench(t)
	p := &Project{ID: "p", Root: b.root, Gate: report.Policy{}}
	eng := NewEngine(context.Background(), p, b.store, nil)
	ack, fault := eng.Submit(&Call{Caller: "cli", Project: "p"}, "run_browser_workflows", map[string]any{},
		func(ctx context.Context, _ string) (string, *ResultBody, *Fault) {
			if err := bringUpToDate(ctx, c, oldSettings, allowed); err != nil {
				return "", nil, &Fault{Code: FaultSafetyUnavailable, Detail: "The workflows did not run.", wrapped: err}
			}
			return native, &ResultBody{Summary: "The workflows ended.", Security: &securityRecord{}}, nil
		})
	require.Nil(t, fault)
	eng.Wait()
	raw, err := json.Marshal(ack)
	require.NoError(t, err)
	var sent struct {
		RunID string `json:"run_id"`
	}
	require.NoError(t, json.Unmarshal(raw, &sent))
	run, fault := b.store.Get(context.Background(), "cli", "p", sent.RunID)
	require.Nil(t, fault)
	got, fault := view(run, "")
	require.Nil(t, fault)
	return *got
}

func TestRun_NamesWhatItRebuiltFirst(t *testing.T) {
	got := ranOn(t, &fakeRunningCopy{then: upToDate("web", "api")}, report.VerdictPass, no)
	require.Equal(t, VerdictPass, got.Verdict)
	require.Equal(t, &copyDoc{Code: codeCurrent, Rebuilt: []string{"web", "api"}}, got.Copy)
	require.Contains(t, got.Summary, "web and api were replaced")

	got = ranOn(t, &fakeRunningCopy{then: upToDate()}, report.VerdictPass, no)
	require.Equal(t, VerdictPass, got.Verdict)
	require.Equal(t, "The workflows ended.", got.Summary)
	require.Equal(t, []string{}, got.Copy.Rebuilt)
}

func TestRun_AnOldAnswerIsNeverAPass(t *testing.T) {
	for name, c := range map[string]struct {
		copy     fakeRunningCopy
		code     string
		says     string
		keepFail bool
	}{
		"edited":     {fakeRunningCopy{drift: env.Drift{Edited: []string{"web"}}}, codeOlder, "web was edited", true},
		"replaced":   {fakeRunningCopy{drift: env.Drift{Replaced: true}}, codeUnknown, "Something else replaced", false},
		"unreadable": {fakeRunningCopy{driftErr: errors.New("no daemon")}, codeUnknown, "could not be shown", true},
	} {
		t.Run(name, func(t *testing.T) {
			c.copy.then = upToDate()
			for _, native := range []string{report.VerdictPass, report.VerdictWarn} {
				got := ranOn(t, &c.copy, native, no)
				require.Equal(t, VerdictInconclusive, got.Verdict, native)
				require.Equal(t, c.code, got.Copy.Code)
				require.Contains(t, got.Summary, c.says)
				require.Contains(t, got.Summary, "Call this tool again")
			}
			want := VerdictInconclusive
			if c.keepFail {
				want = VerdictFail
			}
			require.Equal(t, want, ranOn(t, &c.copy, report.VerdictFail, no).Verdict)
		})
	}
}

func TestRun_SettingsThatChangeDuringItAreNoPass(t *testing.T) {
	asked := 0
	got := ranOn(t, &fakeRunningCopy{then: upToDate()}, report.VerdictPass, func() bool { asked++; return asked > 1 })
	// The project of this test has no settings file, so its own answer decides at the end.
	require.Equal(t, VerdictPass, got.Verdict)

	use := &copyUse{copy: &fakeRunningCopy{}, then: upToDate(), doc: &copyDoc{}}
	native, doc, _ := use.settle(context.Background(), report.VerdictPass, func() bool { return true })
	require.Equal(t, VerdictInconclusive, verdictFor(native))
	require.Equal(t, codeUnknown, doc.Code)
}

func TestRun_ACopyThatCannotBeUpdatedTestsNothing(t *testing.T) {
	broken := &fakeRunningCopy{bringErr: aferrors.Coded(aferrors.AFDB051, "checkout", "SECRET-VALUE", "expiry", "x")}
	got := ranOn(t, broken, report.VerdictPass, no)
	require.Equal(t, StatusFailed, got.Status)
	require.Equal(t, VerdictInconclusive, got.Verdict)
	require.Contains(t, got.Error.Detail, "nothing was tested")
	require.Contains(t, got.Error.Detail, "AF-DB-051")
	require.Contains(t, got.Error.Detail, "call this tool again")
	require.NotContains(t, got.Error.Detail, "SECRET-VALUE")

	old := &fakeRunningCopy{then: upToDate()}
	got = ranOn(t, old, report.VerdictPass, func() bool { return true })
	require.Contains(t, got.Error.Detail, "Restart the server")
	require.Zero(t, old.brought, "old settings must not go over the new ones")
}

// Without a copy the tool gives the answer it always gave, and nothing is started.
func TestRun_WithNoCopyUpNothingIsClaimed(t *testing.T) {
	got := ranOn(t, &fakeRunningCopy{bringErr: env.ErrNotUp}, report.VerdictUnverified, no)
	require.Equal(t, VerdictInconclusive, got.Verdict)
	require.Nil(t, got.Copy)
	require.Equal(t, "The workflows ended.", got.Summary)
}

func TestRefineCopyFault_LeavesALockedBranchToItsOwnWords(t *testing.T) {
	locked := &Fault{Code: FaultBranchLocked, Detail: "af up holds it", wrapped: &notCurrent{errors.New("held")}}
	require.Same(t, locked, refineCopyFault(locked))
	other := &Fault{Code: FaultInternal, wrapped: errors.New("x")}
	require.Same(t, other, refineCopyFault(other))
	require.Nil(t, refineCopyFault(nil))
}

func TestCompare_SaysOlderAndUnknownAndRebuildsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		copy fakeRunningCopy
		code string
		says string
	}{
		"current": {fakeRunningCopy{}, codeCurrent, ""},
		"older":   {fakeRunningCopy{older: []string{"web"}}, codeOlder, "older than the code on disk: web changed"},
		"unknown": {fakeRunningCopy{olderErr: errors.New("no")}, codeUnknown, "could not tell"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, use := withCopyUse(context.Background())
			f := &orchestratorFactory{cfg: Config{Log: &bytes.Buffer{}}}
			f.compare(ctx, &c.copy)
			require.Equal(t, c.code, use.answer().Code)
			require.Contains(t, use.said(), c.says)
			require.Zero(t, c.copy.brought)
		})
	}
	ctx, use := withCopyUse(context.Background())
	(&orchestratorFactory{}).compare(ctx, &fakeRunningCopy{olderErr: env.ErrNotUp})
	require.Nil(t, use.answer())
	require.Empty(t, use.said())
}

func TestInvariants_NewCodeThatWroteNothingIsNoPass(t *testing.T) {
	ask := func(held bool, replaced ...string) invariantsResult {
		p := evidenceProject(nil)
		p.Manifest.Invariants = oneDeclared()
		out, fault := checkInvariants(context.Background(), p, func(ctx context.Context) ([]env.InvariantResult, bool, error) {
			require.NoError(t, bringUpToDate(ctx, &fakeRunningCopy{then: upToDate(replaced...)}, no, allowed))
			copyUseOf(ctx).unusedAfterRebuild()
			return []env.InvariantResult{{Name: "orders_have_customers", Held: held, Rows: [][]string{{"1"}}}}, true, nil
		})
		require.Nil(t, fault)
		return out.(invariantsResult)
	}
	got := ask(true, "web")
	require.Equal(t, VerdictInconclusive, got.Verdict)
	require.Contains(t, got.Summary, "has written nothing yet")
	require.Equal(t, []string{"web"}, got.Copy.Rebuilt)
	require.Equal(t, VerdictFail, ask(false, "web").Verdict)
	require.Equal(t, VerdictPass, ask(true).Verdict)
}

func TestSyncTools_ACopyThatCannotBeUpdatedIsARefusal(t *testing.T) {
	stale := &notCurrent{errors.New("the build failed")}
	p := evidenceProject(nil)
	p.Manifest.Invariants = oneDeclared()
	_, fault := checkInvariants(context.Background(), p, func(context.Context) ([]env.InvariantResult, bool, error) {
		return nil, false, stale
	})
	require.NotNil(t, fault)
	require.Contains(t, refineCopyFault(fault).Detail, "nothing was tested")

	_, fault = inspectEgress(context.Background(), egressProject(), func(context.Context, int) ([]local.Decision, bool, error) {
		return nil, false, stale
	}, nil)
	require.NotNil(t, fault)
	require.Contains(t, refineCopyFault(fault).Detail, "nothing was tested")
}

func TestEgress_OnlyCallsOfTheCodeThatRunsNowCount(t *testing.T) {
	t0 := time.Now()
	then := &env.UpToDate{Since: t0, Copy: env.RunningCopy{Newest: t0.Add(time.Second)}}
	look := func(at ...time.Time) egressResult {
		out, fault := inspectEgress(context.Background(), egressProject(),
			func(ctx context.Context, _ int) ([]local.Decision, bool, error) {
				require.NoError(t, bringUpToDate(ctx, &fakeRunningCopy{then: then}, no, allowed))
				ds := []local.Decision{}
				for _, when := range at {
					ds = append(ds, local.Decision{Event: "decision", Host: "api.stripe.com", Mode: "block", Rule: "api.stripe.com", At: when})
				}
				return copyUseOf(ctx).driven(ds), true, nil
			}, nil)
		require.Nil(t, fault)
		return out.(egressResult)
	}
	old, start, fresh := t0.Add(-time.Hour), t0.Add(time.Millisecond), t0.Add(2*time.Second)
	require.Equal(t, 1, look(old, fresh).Containment.Decisions, "a call by code that is gone is left out")
	require.Equal(t, VerdictPass, look(old, fresh).Verdict)
	require.Equal(t, VerdictPass, look().Verdict, "an application that calls nothing is still contained")
	for _, only := range []time.Time{old, start} {
		got := look(only)
		require.Equal(t, VerdictInconclusive, got.Verdict)
		require.Contains(t, got.Summary, "has not been used yet")
	}
}

// Asking what the rules would do must not rebuild a copy.
func TestEgress_AProbeRebuildsNothing(t *testing.T) {
	var asIs []bool
	look := func(args map[string]any) {
		_, fault := inspectEgress(context.Background(), egressProject(), func(ctx context.Context, _ int) ([]local.Decision, bool, error) {
			asIs = append(asIs, copyUseOf(ctx).asIs)
			return nil, true, nil
		}, args)
		require.Nil(t, fault)
	}
	look(nil)
	look(map[string]any{"probe": []any{map[string]any{"url": "https://api.stripe.com/v1/charges", "method": "GET"}}})
	require.Equal(t, []bool{false, true}, asIs)
}

// A tool that looks at the running application goes through current. One that does not
// is listed here with the reason, so a new one cannot test old code by accident.
func TestEveryToolAboutTheApplicationBringsTheCopyUpToDate(t *testing.T) {
	const (
		static  = "reads files, or the machine, and not the running application"
		itself  = "brings up what it tests itself"
		reading = "only reads, and says when the copy is older"
	)
	uses := map[string]string{
		"current": "is the one place", "lastCheck": static, "rehearse": itself, "reviewChange": static, "analyseChange": static,
		"compareReleases": itself, "crons": static, "inventory": static, "sweep": static, "extend": static,
		"goldens": static, "goldensToSweep": static, "publishedGoldens": static, "goldenPolicy": static, "destroyGolden": static, "prepare": static,
		"bringUp": itself, "tearDown": "takes it away", "maskingReaders": static, "maskApply": static,
		"status": reading, "messages": reading, "waitForMessage": reading, "fidelity": reading, "readStatus": reading, "readLogs": reading,
		"observe": reading, "sendLoad": itself, "sendSQLWorkload": itself,
	}
	current := map[string]bool{
		"observe": true, "sendLoad": true, "invariants": true, "runChaos": true, "fireCron": true, "deliver": true,
		"driveWorkflows": true, "driveExploration": true, "sendSQLWorkload": true,
	}
	pkgs, err := parser.ParseDir(token.NewFileSet(), ".", nil, 0) //nolint:staticcheck // one folder, no build tags
	require.NoError(t, err)
	seen := map[string]bool{}
	for path, file := range pkgs["mcp"].Files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				on, _ := sel.X.(*ast.Ident)
				if on == nil || on.Name != "f" {
					return true
				}
				switch sel.Sel.Name {
				case "build":
					require.Contains(t, uses, fn.Name.Name, "%s builds without bringing the copy up to date", fn.Name.Name)
				case "current":
					seen[fn.Name.Name] = true
				case "compare":
					require.Equal(t, reading, uses[fn.Name.Name], fn.Name.Name)
					seen["compare "+fn.Name.Name] = true
				}
				return true
			})
		}
	}
	for name := range current {
		require.True(t, seen[name], "%s tests old code", name)
	}
	for name, why := range uses {
		if why == reading {
			require.True(t, seen["compare "+name], "%s does not say that the copy is older", name)
		}
	}
}

// A rebuild takes minutes. A call that antifailure.yaml refuses anyway does not start one:
// with no Docker to rebuild with, the answer is still the refusal.
func TestACallThatIsRefusedAnywayRebuildsNothing(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	f := &orchestratorFactory{
		project: &Project{ID: "p", Root: t.TempDir(), Manifest: &schema.Manifest{
			Name: "app", Personas: []schema.Persona{{Name: "owner"}},
			Explore: &schema.Explore{Enabled: true, Goals: []schema.Goal{{Name: "billing", Goal: "Pay."}}},
		}},
		cfg: Config{Getenv: func(string) string { return "" }, RefuseFork: noFork, Clock: clock.New()},
	}
	ctx := context.Background()
	explored := func(o env.ExploreOptions) error { _, _, err := f.driveExploration(ctx, o); return err }
	require.ErrorIs(t, explored(env.ExploreOptions{Steer: explore.Steering{Persona: "admin"}}), aferrors.Coded(aferrors.AFAGT022))
	require.ErrorIs(t, explored(env.ExploreOptions{Only: []string{"nothing"}}), aferrors.Coded(aferrors.AFAGT021))
	_, err := f.fireCron(ctx, "nightly")
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN053))
	_, _, err = f.deliver(ctx, "stripe", "checkout.session.completed", nil)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFNET012))

	// A good call does ask for the rebuild, so the refusals above are what stopped it.
	var stale *notCurrent
	require.ErrorAs(t, explored(env.ExploreOptions{}), &stale)

	// A server with the old antifailure.yaml says that, and not what the old file refuses.
	f.project.ManifestPath = filepath.Join(f.project.Root, "antifailure.yaml")
	require.NoError(t, os.WriteFile(f.project.ManifestPath, []byte("name: app\n"), 0o600))
	require.ErrorIs(t, explored(env.ExploreOptions{Steer: explore.Steering{Persona: "admin"}}), errOldSettings)
}
