package env

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// af up says, on every run, which exact Supabase host its egress allows
// beside a database that is not a Supabase branch. The notice is printed
// before anything is created, so it is in the progress lines even when the
// environment fails later for a reason this test does not model.
func TestUpPrintsTheSupabaseNoticeBeforeAnythingIsCreated(t *testing.T) {
	database := newFakeDB("acmedb")
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&fakeDBProvider{name: "acmedb", db: database})
	reg.AddRuntimeProvider(&fakeRTProvider{name: "acmert", rt: &fakeRT{name: "acmert"}})

	dir := t.TempDir()
	body := strings.TrimSpace(registeredManifest) + "\n" +
		"egress:\n  default: block\n  rules:\n" +
		"    - host: abcdefghijklmnopqrst.supabase.co\n      mode: allow\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(body+"\n"), 0o644))
	m, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	var lines []string
	o, err := New(Options{
		Root: dir, Manifest: m, Branch: "feature/sockets",
		Clock: clock.New(), Redactor: redact.New(),
		Progress:   func(line string) { lines = append(lines, line) },
		Extensions: reg,
		Getenv:     func(string) string { return "" },
	})
	require.NoError(t, err)
	_, _ = o.Up(context.Background())

	require.NotEmpty(t, lines)
	require.Equal(t, manifest.EgressNotices(m)[0], lines[0],
		"the first thing af up prints is the Supabase notice")
	require.Contains(t, lines[0], "Egress allows abcdefghijklmnopqrst.supabase.co, a Supabase project")
}
