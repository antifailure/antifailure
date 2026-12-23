package env

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// inspectChange runs the real inspection of a change, on a repository with two
// applications, up to the runner. A shell script stands in for that one: it keeps each
// job it is given and answers with one finding.
func inspectChange(t *testing.T, prepare func(*ownOrderRuntime), changed ...string) (jobs map[string]jobDocument, got inspectedApps) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in runner is a shell script")
	}
	env, rt, _ := twoApps(t)
	if prepare != nil {
		prepare(rt)
	}
	root := env.o.opts.Root
	put := func(p, body string) {
		full := filepath.Join(root, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	for _, app := range []string{"site", "api"} {
		put(app+"/package.json", `{"name":"`+app+`","dependencies":{"next":"16.0.0"}}`)
		put(app+"/app/page.tsx", "export default function P() { return null }\n")
		put(app+"/app/only-"+app+"/page.tsx", "export default function P() { return null }\n")
	}
	put("api/app/login/page.tsx", "export default function P() { return null }\n")
	// Leaves out the state folder, as af init does.
	put(".gitignore", ".antifailure\n")
	gitIn(t, root, "init", "-q", "-b", "main", ".")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-qm", "base")
	gitIn(t, root, "checkout", "-qb", "feature/order")
	for _, p := range changed {
		put(p, "// changed\nexport default function P() { return null }\n")
	}
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-qm", "change", "--allow-empty")

	// site depends on api, so a change to api is one to site. Not in this test.
	for i := range env.o.opts.Manifest.Services {
		env.o.opts.Manifest.Services[i].DependsOn = nil
	}

	bin, kept := t.TempDir(), t.TempDir()
	answer := `{"ui":{"verdict":"fail","findings":[{"kind":"overlap","severity":"high","url":"/","confidence":"certain","detail":"seen by hidden-word-1234","fix":"f"}]}}`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "node"),
		[]byte("#!/bin/sh\ncat > '"+kept+"'/$$.json\nprintf '%s' '"+answer+"'\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	runner := filepath.Join(kept, "runner.ts")
	require.NoError(t, os.WriteFile(runner, nil, 0o600))

	env.o.opts.Redactor.Register("hidden-word-1234")
	rep, findings, err := env.o.InspectInterface(context.Background(), TestOptions{RunnerPath: runner})
	got.err = err
	for _, f := range findings {
		require.NotContains(t, f.Detail, "hidden-word-1234")
		got.titles = append(got.titles, f.Title)
	}
	if rep != nil {
		got.first, got.closed, got.also = rep.Service, rep.NotOpened, len(rep.Also)
	}
	files, err := filepath.Glob(filepath.Join(kept, "*.json"))
	require.NoError(t, err)
	jobs = map[string]jobDocument{}
	for _, f := range files {
		body, err := os.ReadFile(f)
		require.NoError(t, err)
		var job jobDocument
		require.NoError(t, json.Unmarshal(body, &job))
		jobs[job.BaseURL] = job
	}
	return jobs, got
}

type inspectedApps struct {
	first          string
	also           int
	titles, closed []string
	err            error
}

func TestAChangeOpensTheAppsItTouches(t *testing.T) {
	const site, api = "http://site.test", "http://api.test"

	jobs, got := inspectChange(t, nil, "api/app/only-api/page.tsx", ".changes/a.md")
	require.NoError(t, got.err)
	require.Len(t, jobs, 1)
	require.Equal(t, []string{"/only-api"}, jobs[api].UI.Changed)
	require.ElementsMatch(t, []string{"/", "/login", "/only-api"}, jobs[api].UI.Routes)
	require.Equal(t, "api", got.first)
	require.Len(t, got.titles, 1)
	require.True(t, strings.HasSuffix(got.titles[0], " on / in api"), got.titles[0])
	require.Equal(t, []string{"The pages of site were not opened: the change does not reach it."}, got.closed)

	jobs, got = inspectChange(t, nil, "site/app/only-site/page.tsx")
	require.NoError(t, got.err)
	require.Len(t, jobs, 1)
	require.ElementsMatch(t, []string{"/", "/only-site"}, jobs[site].UI.Routes)
	require.Empty(t, got.first)
	require.True(t, strings.HasSuffix(got.titles[0], " on /"), got.titles[0])

	// Nothing says whose this one is.
	jobs, got = inspectChange(t, nil, "shared/x.ts")
	require.NoError(t, got.err)
	require.Len(t, jobs, 2)
	require.Equal(t, 1, got.also)
	require.Len(t, got.titles, 2)
	require.Empty(t, got.closed)
}

func TestOneAppWithoutAnAddressDoesNotStopTheOther(t *testing.T) {
	jobs, got := inspectChange(t, func(rt *ownOrderRuntime) { rt.unpublished = "api" }, "shared/x.ts")
	require.Len(t, jobs, 1)
	require.Contains(t, jobs, "http://site.test")
	require.ErrorContains(t, got.err, "api has no address, so it could not be opened")
	require.Len(t, got.titles, 2)
	require.Equal(t, "The interface was not inspected in api", got.titles[1], "and that one is a finding")

	// The change is to a page of api alone. The first service is no stand in for it.
	for _, prepare := range []func(*ownOrderRuntime){
		func(rt *ownOrderRuntime) { rt.unpublished = "api" },
		func(rt *ownOrderRuntime) { rt.gone = "api" },
	} {
		jobs, got = inspectChange(t, prepare, "api/app/only-api/page.tsx")
		require.Empty(t, jobs)
		require.ErrorContains(t, got.err, "api has no address")
		require.Equal(t, []string{"The interface was not inspected in api"}, got.titles)
	}

	jobs, got = inspectChange(t, func(rt *ownOrderRuntime) { rt.unpublished = "site" }, "shared/x.ts")
	require.Len(t, jobs, 1)
	require.Contains(t, jobs, "http://api.test")
	require.ErrorContains(t, got.err, "nothing is running for this branch")
	require.Equal(t, "The interface was not inspected", got.titles[0])
}

func TestAPersonaSignsInOnlyWhereItsPageIs(t *testing.T) {
	status := &Result{URL: "http://site.test", Services: []provider.RunningService{{Name: "api", URL: "http://api.test"}}}
	routes := []coverage.Route{{Kind: coverage.KindPage, Method: "GET", Pattern: "/login"}}
	all := []personaDoc{{Name: "here", SignInPath: "/login"}, {Name: "nowhere", SignInPath: "/admin"}, {Name: "unsaid"}}

	address, signIn, err := whereToInspect(status, "api", routes)
	require.NoError(t, err)
	require.Equal(t, "http://api.test", address)
	require.Equal(t, all[:1], signIn(all))
	require.Len(t, all, 3)
	require.Equal(t, "nowhere", all[1].Name, "the list it was given is left alone")

	address, signIn, err = whereToInspect(status, "", routes)
	require.NoError(t, err)
	require.Equal(t, "http://site.test", address)
	require.Equal(t, all, signIn(all), "the first one signs in as it always did")
}

func TestARenamedFileCountsWhereItWas(t *testing.T) {
	env, _, _ := twoApps(t)
	root := env.o.opts.Root
	gitIn(t, root, "init", "-q", "-b", "main", ".")
	require.NoError(t, os.WriteFile(filepath.Join(root, "api", "moved.ts"), []byte(strings.Repeat("const a = 1\n", 30)), 0o644))
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-qm", "base")
	gitIn(t, root, "checkout", "-qb", "feature/order")
	_, read := env.o.changedPaths(context.Background(), true)
	require.False(t, read, "a branch with no change says nothing")
	gitIn(t, root, "mv", "api/moved.ts", "site/moved.ts")
	gitIn(t, root, "commit", "-qm", "move")
	paths, read := env.o.changedPaths(context.Background(), true)
	require.True(t, read)
	require.ElementsMatch(t, []string{"api/moved.ts", "site/moved.ts"}, paths)

	some := []change.File{{Path: "api/a.ts"}}
	_, read = pathsOf(some, true, nil)
	require.False(t, read, "a list that was cut short")
	_, read = pathsOf(some, false, errors.New("no git"))
	require.False(t, read)
}

// The name of a file reaches the progress lines, which are the log of a build service.
func TestAFileNameStaysOnOneLineOfTheProgress(t *testing.T) {
	var lines []string
	env, _, _ := twoApps(t)
	env.o.progress = func(line string) { lines = append(lines, line) }
	root := env.o.opts.Root
	gitIn(t, root, "init", "-q", "-b", "main", ".")
	for _, app := range []string{"site", "api"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, app, "app"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, app, "package.json"), []byte(`{"dependencies":{"next":"16.0.0"}}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, app, "app", "page.tsx"), []byte("export default function P() { return null }\n"), 0o644))
	}
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-qm", "base")
	gitIn(t, root, "checkout", "-qb", "feature/order")
	if err := os.WriteFile(filepath.Join(root, "api", "a\n::error::b.tsx"), nil, 0o644); err != nil {
		t.Skipf("no such names here: %v", err)
	}
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-qm", "change")
	_, _, err := env.o.inspectApps(context.Background(), func(context.Context, string, []coverage.Route) (*uiinspect.Report, error) {
		return &uiinspect.Report{Verdict: "pass"}, nil
	})
	require.NoError(t, err)
	said := strings.Join(lines, "|")
	require.Contains(t, said, "because api/a ::error::b.tsx is part of it")
	require.NotContains(t, said, "\n")
}
