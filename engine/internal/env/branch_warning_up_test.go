package env

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

type warningDB struct {
	*fakeDB
	says string
	open bool
}

func (d *warningDB) BranchWarning(context.Context, provider.Branch) (string, bool) {
	return d.says, d.open
}

// A database that works and is open to its neighbours is said on every af up,
// in the progress lines and in the list every front end prints.
func TestUpSaysWhatIsWrongWithADatabaseThatWorks(t *testing.T) {
	const warning = "the database was started by an older af"
	for name, says := range map[string]string{"open": warning, "a warning": warning, "nothing": ""} {
		t.Run(name, func(t *testing.T) {
			reg := extension.NewRegistry()
			reg.AddDatabaseProvider(trustRegistration{&warningDB{newFakeDB("acmedb"), says, name == "open"}})
			reg.AddRuntimeProvider(&fakeRTProvider{name: "acmert", rt: &fakeRT{name: "acmert"}})
			path := filepath.Join(t.TempDir(), "antifailure.yaml")
			require.NoError(t, os.WriteFile(path, []byte(registeredManifest), 0o644))
			m, err := manifest.Load(path)
			require.NoError(t, err)
			var lines []string
			o, err := New(Options{
				Root: filepath.Dir(path), Manifest: m, Branch: "feature/sockets",
				Clock: clock.New(), Redactor: redact.New(),
				Progress:   func(line string) { lines = append(lines, line) },
				Extensions: reg,
				Getenv:     func(string) string { return "" },
			})
			require.NoError(t, err)
			for range 2 {
				lines = nil
				res, err := o.Up(context.Background())
				t.Logf("up: %v", err)
				require.NotNil(t, res)
				if says == "" {
					require.Empty(t, res.Degraded)
					continue
				}
				require.Contains(t, lines, warning)
				require.Contains(t, res.Degraded, warning)
				require.Equal(t, name == "open", len(res.OpenDatabases) == 1)
			}
		})
	}
}

// Two stores on one open server are one sentence.
func TestUpNamesAnOpenServerOnce(t *testing.T) {
	var lines []string
	o := &Orchestrator{opts: Options{Redactor: redact.New()}, progress: func(l string) { lines = append(lines, l) }}
	s := &session{stores: []*datastoreHandle{{warning: "open"}, {}, {warning: "open"}, {warning: "open too"}}}
	res := &Result{Degraded: []string{"other"}}
	o.recordStoreWarnings(s, res)
	require.Equal(t, []string{"open", "open too"}, res.OpenDatabases)
	require.Equal(t, []string{"other", "open", "open too"}, res.Degraded)
	require.Equal(t, res.OpenDatabases, lines)
}
