package uiinspect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestAChangeThatNamesNoPageIsLookedForEverywhere(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"app/orders/page.tsx": `import { Table } from "../../lib/table"`, "app/team/page.tsx": `export default 1`,
		"lib/table.tsx": `export const Table = 1`, "server/orders.go": `package server`,
		"test/people.ts": `export const people = []`, "lib/seed.ts": `import { people } from "../test/people"`,
		"test/only.ts": `export const x = 1`, "test/orders.test.ts": `import { x } from "./only"`,
		"content/prices.md": `# Prices`, "docs/how.md": `# How`,
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	routes := []coverage.Route{
		{Kind: coverage.KindPage, Pattern: "/orders", Source: "app/orders/page.tsx"},
		{Kind: coverage.KindPage, Pattern: "/team", Source: "app/team/page.tsx"},
	}
	aside := func(p string) bool { return strings.HasPrefix(p, "test/") || strings.HasSuffix(p, ".md") }
	for name, tc := range map[string]struct {
		files      []string
		read       bool
		pages      []string
		everywhere bool
	}{
		"a component is tied to its page":  {[]string{"lib/table.tsx"}, true, []string{"/orders"}, false},
		"a migration names no page":        {[]string{"db/0004_orders.sql"}, true, nil, true},
		"a page and an endpoint":           {[]string{"lib/table.tsx", "server/orders.go"}, true, []string{"/orders"}, true},
		"documents and tests only":         {[]string{"docs/how.md", "test/only.ts", "test/orders.test.ts"}, true, nil, false},
		"a document that is served":        {[]string{"content/prices.md"}, true, nil, true},
		"something under test/ in the app": {[]string{"test/people.ts"}, true, nil, true},
		"nobody could say what changed":    {nil, false, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			got := ReachOf(root, tc.files, aside, tc.read, routes)
			require.Equal(t, tc.pages, got.Pages)
			require.Equal(t, tc.everywhere, got.Everywhere, got.Note)
		})
	}
}

func TestWhatAChangeWithoutPagesBreaksFailsTheCheck(t *testing.T) {
	r := &Report{Verdict: "fail", Changed: []string{"/orders"}, Findings: []Finding{{Kind: "server_error", Severity: "defect", URL: "/team"}}}
	level := func() report.Level { return Findings(r, nil, report.Configure(nil))[0].Level }
	require.Equal(t, report.LevelWarn, level(), "the control: the change is tied to another page")
	r.Everywhere = true
	require.Equal(t, report.LevelFail, level())
}

func TestPlacesWithCoreChecksOnlyAreNamed(t *testing.T) {
	require.Empty(t, NotLookedAt(nil))
	require.Empty(t, NotLookedAt(&Report{}))
	got := NotLookedAt(&Report{CoreOnly: []string{"/a", "/b", "/c", "/d"}, LeftOut: "Later."})
	require.Equal(t, []string{"Core checks only, for being furthest from the change: /a, /b, /c, and 1 more", "Later."}, got)
	require.Less(t, len(got[0]), 120, "a longer note loses its end in the comment")
}

func TestARepositoryTooLargeToReadIsLookedAtEverywhere(t *testing.T) {
	was := maxScopeFiles
	maxScopeFiles = 1
	t.Cleanup(func() { maxScopeFiles = was })
	root := t.TempDir()
	for _, name := range []string{"a.ts", "b.ts", "c.ts"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(`export default 1`), 0o600))
	}
	page := []coverage.Route{{Kind: coverage.KindPage, Pattern: "/", Source: "a.ts"}}
	got := ReachOf(root, []string{"a.ts"}, func(string) bool { return false }, true, page)
	require.Equal(t, []string{"/"}, got.Pages)
	require.True(t, got.Everywhere)
}

// A page imports the only file that changed, which lies under test/. Read whole,
// the import shows it. Cut short, nobody may conclude that nothing does.
func TestAnImportThatWasNeverReadIsNotAMissingOne(t *testing.T) {
	was := maxScopeFiles
	t.Cleanup(func() { maxScopeFiles = was })
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "test"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "page.tsx"), []byte(`import { x } from "./test/people"`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "test", "people.ts"), []byte(`export const x = 1`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.ts"), []byte(`export default 1`), 0o600))
	page := []coverage.Route{{Kind: coverage.KindPage, Pattern: "/", Source: "page.tsx"}}
	aside := func(p string) bool { return strings.HasPrefix(p, "test/") }
	reach := func(files string) Reach { return ReachOf(root, []string{files}, aside, true, page) }

	require.Equal(t, []string{"/"}, reach("test/people.ts").Pages, "the control: the import was read")
	require.False(t, reach("test/people.ts").Everywhere)
	maxScopeFiles = 1
	require.True(t, reach("test/people.ts").Everywhere)
}

func TestTheHostsOfAnErrorAreReadAndNeverWritten(t *testing.T) {
	const key = "the-key-of-this-run"
	hash := HostHash(key, "API.github.com")
	r, err := Decode([]byte(`{"verdict":"fail","findings":[{"kind":"server_error","severity":"defect","url":"/a","measured":{"status":502,"saidHosts":"` + hash + `,ff"}}]}`))
	require.NoError(t, err)
	r.HostKey = key
	require.Equal(t, []string{HostHash(key, "api.github.com"), "ff"}, r.Findings[0].SaidHosts)
	require.NotContains(t, r.Findings[0].Measured, "saidHosts")

	asJSON, err := json.Marshal(r)
	require.NoError(t, err)
	run := report.Run{Findings: Findings(r, nil, report.Configure(nil))}
	for _, written := range []string{string(asJSON), run.Markdown(), run.Comment()} {
		require.NotContains(t, written, hash)
		require.NotContains(t, written, key)
	}
	require.Contains(t, run.Markdown(), "/a", "the control: the finding was written")
}
