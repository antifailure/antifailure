package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
)

// shipRunner puts a runner source beside this test binary, which is where a release
// has it. Tests that use it must not be parallel.
func shipRunner(t *testing.T, main string) string {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	dir := writeRunnerSource(t, filepath.Join(filepath.Dir(self), "runner"))
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "main.ts"), []byte(main), 0o644))
	return dir
}

// tool puts a shell script on the PATH, in front of everything.
func tool(t *testing.T, name, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAnOldInstalledRunnerIsNamedAndInstalledAgain(t *testing.T) {
	stubProbeBrowser(t, browserProof{State: "launched"})
	f := newRunnerFixture(t)
	home := f.homeRunner(t)
	work := t.TempDir()
	e := &Env{Out: NewOutput(&bytes.Buffer{}, &bytes.Buffer{}), WorkDir: work, Getenv: func(string) string { return "" }}
	version := func() (runnerCheck, bool) {
		for _, c := range checkRunner(t.Context(), home) {
			if c.label == "version" {
				return c, true
			}
		}
		return runnerCheck{}, false
	}
	stage := func() stage { return runnerState(t.Context(), e, startProbe{home: os.UserHomeDir}) }

	c, ok := version()
	require.True(t, ok)
	require.Equal(t, SymbolSkip, c.symbol, "nothing came with this af, so nothing was compared")
	require.False(t, c.decides)

	shipRunner(t, "// runner\n")
	_, ok = version()
	require.False(t, ok, "the same files need no line")
	require.NotContains(t, stage().detail, "version")
	require.Equal(t, CheckPass, checkAgentRunner(t.Context(), e, nil).Status)

	shipRunner(t, "// newer\n")
	c, ok = version()
	require.True(t, ok)
	require.Equal(t, SymbolWarn, c.symbol)
	require.Contains(t, c.detail, "from another version")
	require.Contains(t, c.remedy, "af runner install")
	s := stage()
	require.Equal(t, StagePending, s.state, "af setup skips a step that is done")
	require.Contains(t, s.detail, "from another version")
	d := checkAgentRunner(t.Context(), e, nil)
	require.Equal(t, CheckWarn, d.Status)
	require.Contains(t, d.Detail, "from another version")
	require.Contains(t, d.Remediation, "af runner install")
}

func TestRunnerInstallSaysWhenItDidNotFinish(t *testing.T) {
	f := newRunnerFixture(t)
	home := f.homeRunner(t)
	shipRunner(t, "// newer\n")
	install := func() error {
		cmd := newRunnerInstallCommand(&Env{
			Out: NewOutput(&bytes.Buffer{}, &bytes.Buffer{}), WorkDir: t.TempDir(), Getenv: func(string) string { return "" },
		})
		cmd.SetArgs([]string{"--skip-browser"})
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		return cmd.ExecuteContext(t.Context())
	}
	old := func() string { return runnerpath.Inspect(home).Old() }
	require.Contains(t, old(), "from another version")

	// The new files are there and the dependencies are still the old ones.
	tool(t, "npm", "echo no network >&2; exit 1")
	require.ErrorContains(t, install(), "no network")
	require.Contains(t, old(), "did not finish")

	tool(t, "npm", "exit 0")
	require.NoError(t, install())
	require.Empty(t, old())
}

func TestUpdateRefreshesTheInstalledRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for the new af is a shell script")
	}
	const complete = `{"browser":"chromium","complete":true}`
	said := func(err error) string {
		doc, jsonErr := json.Marshal(ErrorDocument(err))
		require.NoError(t, jsonErr)
		return string(doc)
	}
	npm := said(aferrors.Coded(aferrors.AFAGT004, "detail", "npm ci failed: no network"))
	starts := said(browserStartError(browserProof{Reason: "libnss3 is missing", Remedy: "Run: apt-get install libnss3"}))
	for _, c := range []struct {
		name            string
		applied, copied bool
		exit, answer    string
		format          Format
		runner          string
		says, fails     string
	}{
		{"a copy is there", true, true, "0", complete, FormatText, "refreshed", "Run 'af doctor' to check", ""},
		{"no copy", true, false, "0", complete, FormatText, "", "Run 'af runner install' to install the browser runner", ""},
		{"nothing was updated", false, true, "0", complete, FormatText, "", "Nothing changed", ""},
		{"the install fails", true, true, "3", "", FormatText, "failed", "", "exit status 3"},
		{"the install fails and does not say why", true, true, "3", `{}`, FormatText, "failed", "", "installed: exit status 3. Until"},
		{"npm fails", true, true, "3", npm, FormatText, "failed", "", "installed: Antifailure's runner could not be found: npm ci failed: no network. Until"},
		{"npm fails, as JSON", true, true, "3", npm, FormatJSON, "failed", "", "npm ci failed: no network"},
		{"the browser cannot start", true, true, "3", starts, FormatText, "failed", "", "cannot start: libnss3 is missing. Run: apt-get install libnss3. Until"},
		{"the browser is not there", true, true, "0", `{"browser":"failed","browser_error":"no route","complete":false}`, FormatText, "failed", "", "it has no browser: no route"},
		{"the browser is not there, and no reason", true, true, "0", `{"complete":false}`, FormatText, "failed", "", "it has no browser: the download did not finish"},
		{"no answer", true, true, "0", "", FormatText, "failed", "", "its answer could not be read"},
		{"a copy is there, as JSON", true, true, "0", complete, FormatJSON, "refreshed", "", ""},
		{"the install fails, as JSON", true, true, "3", "", FormatJSON, "failed", "", "exit status 3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRunnerFixture(t)
			if c.copied {
				f.homeRunner(t)
			}
			log := filepath.Join(t.TempDir(), "log")
			af := filepath.Join(t.TempDir(), "af")
			answer := filepath.Join(t.TempDir(), "answer")
			require.NoError(t, os.WriteFile(answer, []byte(c.answer), 0o600))
			require.NoError(t, os.WriteFile(af, []byte("#!/bin/sh\necho \"$@\" >> '"+log+"'\necho from the new af >&2\ncat '"+answer+"'\nexit "+c.exit+"\n"), 0o755))
			var out, errs bytes.Buffer
			e := &Env{Out: NewOutput(&out, &errs)}
			e.Out.Format = c.format
			err := finishUpdate(t.Context(), e, updateResult{
				Version: "v9", InstalledPath: af, Applied: c.applied, runnerSource: "/new/runner",
			})
			ran, _ := os.ReadFile(log)
			if c.runner == "" {
				require.Empty(t, string(ran))
			} else {
				require.Equal(t, "runner install --from /new/runner -o json\n", string(ran))
			}
			if c.runner == "failed" {
				require.ErrorContains(t, err, "af is now v9, but its browser runner could not be installed")
				require.ErrorContains(t, err, "Run 'af runner install'")
				require.ErrorContains(t, err, c.fails)
			} else {
				require.NoError(t, err)
			}
			if c.format == FormatJSON {
				var got map[string]any
				require.NoError(t, json.Unmarshal(out.Bytes(), &got), out.String())
				require.Equal(t, c.runner, got["runner"])
				require.Contains(t, errs.String(), "from the new af")
				return
			}
			require.Contains(t, out.String(), c.says)
			require.Equal(t, c.runner != "", bytes.Contains(out.Bytes(), []byte("from the new af")))
			require.Equal(t, c.runner != "", bytes.Contains(out.Bytes(), []byte("can take a few minutes")))
			if c.runner == "failed" {
				require.NotContains(t, out.String(), "af doctor")
			}
		})
	}
}

// A second update finds nothing newer, and the runner of the first may have failed.
func TestAnUpdateWithNothingNewerNamesAnOldRunner(t *testing.T) {
	f := newRunnerFixture(t)
	f.homeRunner(t)
	for main, old := range map[string]bool{"// runner\n": false, "// newer\n": true} {
		shipRunner(t, main)
		var text, doc bytes.Buffer
		require.NoError(t, finishUpdate(t.Context(), &Env{Out: NewOutput(&text, &text)}, updateResult{Version: "v9"}))
		require.Contains(t, text.String(), "Nothing changed")
		require.Equal(t, old, bytes.Contains(text.Bytes(), []byte("Run 'af runner install'")), text.String())
		e := &Env{Out: NewOutput(&doc, &doc)}
		e.Out.Format = FormatJSON
		require.NoError(t, finishUpdate(t.Context(), e, updateResult{Version: "v9"}))
		require.Equal(t, old, bytes.Contains(doc.Bytes(), []byte(`"runner": "old"`)), doc.String())
	}
}

// An install without a browser must not say that it is ready.
func TestRunnerInstallWithoutABrowserIsNotReady(t *testing.T) {
	newRunnerFixture(t)
	shipRunner(t, "// runner\n")
	tool(t, "npm", "exit 0")
	tool(t, "npx", "echo no route >&2; exit 1")
	for _, format := range []Format{FormatText, FormatJSON} {
		var out bytes.Buffer
		e := &Env{Out: NewOutput(&out, &out), WorkDir: t.TempDir(), Getenv: func(string) string { return "" }}
		e.Out.Format = format
		cmd := newRunnerInstallCommand(e)
		cmd.SetArgs([]string{})
		require.NoError(t, cmd.ExecuteContext(t.Context()))
		if format == FormatText {
			require.Contains(t, out.String(), "has no browser yet")
			require.NotContains(t, out.String(), "Ready.")
			continue
		}
		var got RunnerInstallJSON
		require.NoError(t, json.Unmarshal(out.Bytes(), &got), out.String())
		require.False(t, got.Complete)
		require.Equal(t, "failed", got.Browser)
		require.Contains(t, got.BrowserError, "no route")
	}
}

func TestExplorePrintsANoteOfTheRun(t *testing.T) {
	var out bytes.Buffer
	r := &explore.Report{Notes: []string{"a note of the run"}}
	printExplorations(&Env{Out: NewOutput(&out, &out)}, r)
	require.Contains(t, out.String(), "a note of the run")
	require.Equal(t, r.Notes, exploreJSON(r).Notes)
}
