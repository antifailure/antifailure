package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// runInitIn runs af init with the given arguments in dir and returns what it
// printed. A repository with no terminal gets the defaults, so the test needs no
// answers.
func runInitIn(t *testing.T, dir string, args ...string) coverageResult {
	t.Helper()
	var out, errW bytes.Buffer
	code := Execute(context.Background(), append([]string{"init", "--non-interactive"}, args...), Options{
		Stdout:  &out,
		Stderr:  &errW,
		Getenv:  func(string) string { return "" },
		Clock:   clock.NewFake(covEpoch),
		WorkDir: dir,
	})
	return coverageResult{code: code, stdout: out.String(), stderr: errW.String()}
}

// nextPagesProject writes a Next app with the given page files, a package.json
// that lists next, and optionally a middleware file. Each page is written as an
// empty component, which is all the page detector reads.
func nextPagesProject(t *testing.T, pages []string, middleware string) string {
	t.Helper()
	dir := t.TempDir()
	writeCoverageFile(t, filepath.Join(dir, "package.json"), `{"name": "shop", "dependencies": {"next": "15.1.0"}}`+"\n")
	for _, p := range pages {
		writeCoverageFile(t, filepath.Join(dir, "app", filepath.FromSlash(p), "page.tsx"),
			"export default function Page() { return null }\n")
	}
	if middleware != "" {
		writeCoverageFile(t, filepath.Join(dir, "middleware.ts"), middleware)
	}
	return dir
}

// draftedWorkflows returns the manifest's workflows tagged draft, by name.
func draftedWorkflows(t *testing.T, dir string) map[string]schema.Workflow {
	t.Helper()
	m := loadCoverageManifest(t, dir)
	out := map[string]schema.Workflow{}
	for _, w := range m.Workflows {
		for _, tag := range w.Tags {
			if tag == "draft" {
				out[w.Name] = w
			}
		}
	}
	return out
}

// The init stubs for a Next app: one per static page group no workflow reaches,
// after the templated workflows, tagged draft, with no expect. The dashboard
// stub carries the member persona only because the middleware matcher covers
// /dashboard, and the dynamic blog page gets no stub at all.
func TestInitDraft_StubsAfterTheTemplatesForUntouchedPages(t *testing.T) {
	t.Parallel()
	middleware := "export const config = {\n  matcher: ['/dashboard/:path*'],\n}\n"
	dir := nextPagesProject(t, []string{"", "pricing", "dashboard", "dashboard/settings", "blog/[slug]"}, middleware)

	got := runInitIn(t, dir)
	require.Zero(t, got.code, got.stderr)

	drafts := draftedWorkflows(t, dir)
	require.Equal(t, []string{"cover-dashboard", "cover-pricing"}, draftNames(drafts))

	dash := drafts["cover-dashboard"]
	require.Equal(t, "/dashboard", dash.StartPath)
	require.Equal(t, "member", dash.Persona)
	require.Nil(t, dash.Expect, "a stub has no expect for the person to find written")
	require.Equal(t, []string{"draft", "coverage"}, dash.Tags)
	require.True(t, strings.HasPrefix(dash.Description, "DRAFT for review, not a tested task."))

	require.Equal(t, "/pricing", drafts["cover-pricing"].StartPath)
	// Pricing is not behind the middleware, so it never gets the member persona.
	// The manifest then gives it the first persona declared, as it does every
	// workflow that names none, so the assertion is about member only.
	require.NotEqual(t, "member", drafts["cover-pricing"].Persona)

	// The templated workflows come first and are untouched by the drafting.
	m := loadCoverageManifest(t, dir)
	require.Equal(t, "/", m.Workflows[0].StartPath)
	firstDraft := -1
	for i, w := range m.Workflows {
		if len(w.Tags) > 0 && w.Tags[0] == "draft" {
			firstDraft = i
			break
		}
	}
	require.Greater(t, firstDraft, 0, "the templated workflows come before the stubs")
	for _, w := range m.Workflows[:firstDraft] {
		require.NotContains(t, w.Tags, "draft")
	}

	require.Contains(t, prose(got.stdout), "Drafted 2 starter tasks for page groups that no task visits yet (tagged draft).")
}

// The stub count is capped at five at init, and the line says how many more
// page groups af coverage --draft can draft.
func TestInitDraft_AtMostFiveStubsAndSaysWhatIsLeft(t *testing.T) {
	t.Parallel()
	pages := []string{"g1", "g2", "g3", "g4", "g5", "g6", "g7"}
	dir := nextPagesProject(t, pages, "")

	got := runInitIn(t, dir)
	require.Zero(t, got.code, got.stderr)

	require.Equal(t, "/g1", loadCoverageManifest(t, dir).Workflows[0].StartPath)
	require.Len(t, draftedWorkflows(t, dir), 5)
	require.Contains(t, prose(got.stdout), "Drafted 5 starter tasks for page groups that no task visits yet (tagged draft). 1 more page group can be drafted with af coverage --draft.")
}

// Nothing is drafted when every page is an existing start path, and init says
// nothing about stubs then. A project with no pages at all gets none either.
func TestInitDraft_NoPagesNoStubsAndNoLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"),
		[]byte("module example.test/orders\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"),
		[]byte("package main\n\nfunc main() {}\n"), 0o600))

	got := runInitIn(t, dir)
	require.Zero(t, got.code, got.stderr)
	require.Empty(t, draftedWorkflows(t, dir))
	require.NotContains(t, got.stdout, "starter task")
}

// af coverage --draft prints the stubs for untouched pages as a YAML list under a
// DRAFT header, writes the same text beside the stored report, and leaves
// antifailure.yaml exactly as it was. /about is not drafted because the
// workflow starting there already targets it, and the dynamic post page is
// noted, not drafted.
func TestCoverageDraft_PrintsAndWritesStubsAndNeverTouchesTheManifest(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	manifestPath := filepath.Join(dir, "antifailure.yaml")
	before, err := os.ReadFile(manifestPath)
	require.NoError(t, err)

	// A stored report is needed for the command to read. --refresh recomputes
	// it from the source and manifest, so the placeholder's contents do not
	// matter.
	writeCoverageFile(t, filepath.Join(dir, coverageDir, coverageFileName),
		`{"generated_at":"2026-01-01T00:00:00Z","command":"test","visits":[],"report":{}}`+"\n")

	got := runCoverage(t, dir, "coverage", "--draft", "--refresh")
	require.Zero(t, got.code, got.stderr)

	require.Contains(t, got.stdout, "# DRAFT tasks for routes no run has reached. Review each one, write its expect list, then copy it into the workflows: list of antifailure.yaml.")
	require.Contains(t, got.stdout, "- name: cover-home")
	require.Contains(t, got.stdout, "start_path: /\n")
	require.NotContains(t, got.stdout, "expect:")
	// /about is a workflow's start path, so the run targets it and it is not
	// untouched: no stub is considered for it, and no note is needed.
	require.NotContains(t, got.stdout, "about")
	require.Contains(t, got.stdout, "# - page group posts has only dynamic routes")

	drafts, err := os.ReadFile(filepath.Join(dir, coverageDir, coverageDraftsName))
	require.NoError(t, err)
	require.Equal(t, got.stdout, string(drafts), "the file holds the text that was printed")
	info, err := os.Stat(filepath.Join(dir, coverageDir, coverageDraftsName))
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		// Windows has no POSIX permission bits: Go reports 0666 for any file
		// that is not read only, so the mode says nothing there.
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	after, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after), "antifailure.yaml is never edited by --draft")
}

// --output json prints the draft result itself, so a script can read the stubs
// and the notes without parsing comments.
func TestCoverageDraft_JSONIsTheResult(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	writeCoverageFile(t, filepath.Join(dir, coverageDir, coverageFileName),
		`{"generated_at":"2026-01-01T00:00:00Z","command":"test","visits":[],"report":{}}`+"\n")

	got := runCoverage(t, dir, "coverage", "--draft", "--refresh", "-o", "json")
	require.Zero(t, got.code, got.stderr)

	var result coverage.DraftResult
	require.NoError(t, json.Unmarshal([]byte(got.stdout), &result))
	require.Len(t, result.Drafts, 1)
	require.Equal(t, "cover-home", result.Drafts[0].Workflow.Name)
	require.Equal(t, 0, result.Skipped)
}

// --limit applies to the drafts, so without --draft it is refused rather than
// quietly ignored.
func TestCoverageDraft_LimitNeedsDraft(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	writeCoverageFile(t, filepath.Join(dir, coverageDir, coverageFileName),
		`{"generated_at":"2026-01-01T00:00:00Z","command":"test","visits":[],"report":{}}`+"\n")

	got := runCoverage(t, dir, "coverage", "--limit", "2")
	require.NotZero(t, got.code)
	require.Contains(t, got.stderr, "--limit only applies with --draft")
}

// The limit reaches the drafting: one stub, and the rest counted.
func TestCoverageDraft_LimitKeepsTheBiggestGroup(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	writeCoverageFile(t, filepath.Join(dir, coverageDir, coverageFileName),
		`{"generated_at":"2026-01-01T00:00:00Z","command":"test","visits":[],"report":{}}`+"\n")

	got := runCoverage(t, dir, "coverage", "--draft", "--refresh", "--limit", "1")
	require.Zero(t, got.code, got.stderr)
	require.Contains(t, got.stdout, "- name: cover-home")
	require.Equal(t, 1, strings.Count(got.stdout, "- name: "))
}

// draftNames returns the names of the drafted workflows, sorted.
func draftNames(m map[string]schema.Workflow) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
