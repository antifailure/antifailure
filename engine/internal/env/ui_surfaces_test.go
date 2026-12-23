package env

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func surfacesOf(o *Orchestrator, opts TestOptions) []string {
	var out []string
	for _, i := range o.inspections(opts) {
		out = append(out, i.surface)
	}
	return out
}

// What a manifest has decides what is inspected, with nothing to turn on.
func TestTheManifestDecidesWhichSurfacesAreInspected(t *testing.T) {
	off := false
	page := schema.Workflow{Name: "buy", Surface: schema.SurfaceWeb}
	program := aDeployWorkflow()
	for name, c := range map[string]struct {
		m    *schema.Manifest
		only []string
		want []string
	}{
		"nothing":               {m: &schema.Manifest{Name: "app"}},
		"a page":                {m: &schema.Manifest{Name: "app", Workflows: []schema.Workflow{page}}, want: []string{"web"}},
		"a program":             {m: terminalManifest(program), want: []string{"terminal"}},
		"both, pages first":     {m: &schema.Manifest{Name: "app", Workflows: []schema.Workflow{page}, TerminalWorkflows: []schema.TerminalWorkflow{program}}, want: []string{"web", "terminal"}},
		"a program and a phone": {m: &schema.Manifest{Name: "app", Workflows: []schema.Workflow{{Name: "tap", Surface: schema.SurfaceIOS}}, TerminalWorkflows: []schema.TerminalWorkflow{program}}, want: []string{"terminal"}},
		"turned off":            {m: &schema.Manifest{Name: "app", UI: &schema.UI{Enabled: &off}, TerminalWorkflows: []schema.TerminalWorkflow{program}}},
		"one named workflow":    {m: terminalManifest(program), only: []string{"deploy-plan"}},
	} {
		t.Run(name, func(t *testing.T) {
			o := orchestratorFor(t, t.TempDir(), c.m)
			o.opts.Getenv = func(k string) string { return map[string]string{EnvTryPrograms: "1"}[k] }
			require.Equal(t, c.want, surfacesOf(o, TestOptions{Only: c.only}))
			require.Equal(t, len(c.want) > 0, o.inspects(TestOptions{Only: c.only}))
		})
	}
}

// Nobody's programs are started in new ways until somebody says so.
func TestProgramsAreNotTriedUnlessItIsTurnedOn(t *testing.T) {
	for _, v := range []string{"", "0", "false", "yes"} {
		o := orchestratorFor(t, t.TempDir(), terminalManifest(aDeployWorkflow()))
		o.opts.Getenv = func(string) string { return v }
		require.Empty(t, o.inspections(TestOptions{}), "with %q", v)
	}
}

// The programs reach the runner as something to inspect: under the terminal
// surface, with their directory, and with nothing else to do.
func TestTheProgramsAreSentToBeInspected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand in for the runner is a shell script")
	}
	root := t.TempDir()
	sent := filepath.Join(root, "sent.json")
	runner := filepath.Join(root, "runner.ts")
	require.NoError(t, os.WriteFile(runner, nil, 0o600))
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "node"), []byte(
		"#!/bin/sh\ncat > '"+sent+"'\nprintf '%s' '{\"results\":[],\"ui\":{\"surface\":\"terminal\",\"verdict\":\"pass\"}}'\n"), 0o700)) //nolint:gosec // It has to be executable.
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	m := terminalManifest(aDeployWorkflow())
	m.UI = &schema.UI{Duration: "7m"}
	o := orchestratorFor(t, root, m)
	red := redact.New()
	require.True(t, red.Register("made-up-registered-value"))
	o.opts.Redactor = red
	rep, err := o.inspect(context.Background(), runner, jobDocument{BaseURL: "http://127.0.0.1:1", Artifacts: t.TempDir(), WorkDir: root}, inspection{surface: uiinspect.SurfaceTerminal})
	require.NoError(t, err)
	require.Equal(t, uiinspect.SurfaceTerminal, rep.Surface)

	raw, err := os.ReadFile(sent) //nolint:gosec // A path this test made.
	require.NoError(t, err)
	var doc struct {
		Surface   string           `json:"surface"`
		WorkDir   string           `json:"work_dir"`
		Workflows []map[string]any `json:"workflows"`
		Terminal  []map[string]any `json:"terminal"`
		UI        map[string]any   `json:"ui"`
		Secrets   []string         `json:"secrets"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	require.Equal(t, "terminal", doc.Surface)
	require.Equal(t, root, doc.WorkDir)
	require.Empty(t, doc.Workflows)
	require.Len(t, doc.Terminal, 1)
	require.Equal(t, root, doc.Terminal[0]["cwd"])
	require.Contains(t, doc.Secrets, "made-up-registered-value")
	require.InDelta(t, 420000, doc.UI["maxMs"], 0)
}

func TestOneReasonIsSaidOnce(t *testing.T) {
	down, other := errors.New("nothing is running"), errors.New("no runner")
	require.Equal(t, []error{down}, distinct([]error{down, down, nil}))
	require.Equal(t, []error{down, other}, distinct([]error{down, other}))
	require.NoError(t, errors.Join(distinct([]error{nil, nil})...))
}
