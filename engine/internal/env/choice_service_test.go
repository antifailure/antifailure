package env

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/choicecopy"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestChoiceService(t *testing.T) {
	m := &schema.Manifest{Database: &schema.Database{Provider: schema.DBNone}}
	require.Empty(t, choiceService(m, nil))
	require.Equal(t, "none", choiceService(m, &Result{}))
	m.Services = []schema.Service{{Name: "store", Kind: schema.ServiceWeb}}
	const url = "http://127.0.0.1:45678"
	status := &Result{URL: url, Services: []provider.RunningService{{Name: "store", Kind: "web", Ready: true, URL: url}}}
	require.Empty(t, choiceService(m, status))
	m.Services[0].Env = []schema.EnvVar{{Name: "AF_CHOICE_COPIES", Value: "local-v1"}}
	require.Equal(t, "local-v1", choiceService(m, status))
	for _, other := range []string{"http://127.0.0.1:12345", "https://example.com", ""} {
		status.URL = other
		require.Empty(t, choiceService(m, status))
	}
	status.URL = url
	status.Services[0].Ready = false
	require.Empty(t, choiceService(m, status))
	status.Services[0].Ready = true
	m.Database = nil
	require.Empty(t, choiceService(m, status))
}

func TestChoiceServiceReplay(t *testing.T) {
	runner := requireRunner(t)
	root, scratch := t.TempDir(), t.TempDir()
	const seed = "private-synthetic-seed"
	original := filepath.Join(scratch, "original")
	require.NoError(t, os.WriteFile(original, []byte(seed), 0600))
	var mu sync.Mutex
	var files, starts []string
	var changed, unavailable bool
	store := choicecopy.File([]byte(seed), scratch, http.NotFoundHandler(), func(w http.ResponseWriter, r *http.Request, file string) {
		mu.Lock()
		defer mu.Unlock()
		data, err := os.ReadFile(file)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		files = append(files, file)
		starts = append(starts, string(data))
		effect := r.URL.Path
		if changed {
			effect += "-changed"
		}
		if err := os.WriteFile(file, append(data, effect...), 0600); err != nil {
			w.WriteHeader(500)
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		noReceipt := unavailable && strings.HasSuffix(r.URL.Path, "/seal")
		mu.Unlock()
		if noReceipt {
			w.WriteHeader(503)
			return
		}
		store.ServeHTTP(w, r)
	}))
	defer server.Close()
	const menu = `
process.stdin.setRawMode(true);
process.stdin.once('data', async key => {
  const res = await fetch(process.env.AF_BASE_URL + '/' + key, {method:'POST'});
  console.log(res.ok ? 'Order accepted' : 'Unavailable');
  process.exit();
});
console.log('1. Pickup\n2. Delivery');
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "menu.cjs"), []byte(menu), 0600))
	m := terminalManifest(schema.TerminalWorkflow{
		Name: "orders", Command: "node", Args: []string{"menu.cjs"},
		Control: "Pickup", AlternativeControls: []string{"Delivery"},
		Expect: []string{`"Order accepted"`}, Screen: &schema.TerminalScreen{Rows: 24, Cols: 80},
	})
	m.Database = &schema.Database{Provider: schema.DBNone}
	m.Services = []schema.Service{{Name: "store", Kind: schema.ServiceWeb,
		Env: []schema.EnvVar{{Name: "AF_CHOICE_COPIES", Value: "local-v1"}}}}
	status := &Result{URL: server.URL, Services: []provider.RunningService{{Name: "store", Kind: "web", URL: server.URL, Ready: true}}}
	o := orchestratorFor(t, root, m)
	drive := func(expected []string) *TestReport {
		t.Helper()
		report, err := o.driveTasks(t.Context(), runnerJob{
			Runner: runner, BaseURL: server.URL, Artifacts: filepath.Join(root, "artifacts"),
			ChoiceService: choiceService(m, status), Decisions: &DecisionPath{Expected: expected},
			Terminal: o.terminalDocs(nil), Surface: "terminal", WorkDir: root,
		}, false)
		require.NoError(t, err)
		require.Len(t, report.Results, 1)
		require.NotContains(t, strings.Join(report.PathEvents, " "), seed)
		return report
	}
	first := drive(nil)
	require.Equal(t, []string{"pass", "pass"}, first.Results[0].ControlVerdicts, first.Results[0].Outcome.Detail)
	require.Len(t, first.PathEvents, 9)
	require.Equal(t, first.PathEvents, drive(first.PathEvents).PathEvents)
	mu.Lock()
	changed = true
	mu.Unlock()
	drift := drive(first.PathEvents)
	require.Equal(t, first.PathEvents[:3], drift.PathEvents[:3])
	require.NotEqual(t, first.PathEvents[3], drift.PathEvents[3])
	require.Equal(t, 1, drift.Blocked)
	status.Services[0].Ready = false
	require.Equal(t, 1, drive(nil).Blocked)
	status.Services[0].Ready = true
	mu.Lock()
	unavailable = true
	mu.Unlock()
	require.Equal(t, 1, drive(nil).Blocked)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{seed, seed, seed, seed, seed, seed}, starts)
	require.NotEqual(t, files[0], files[1])
	for file, want := range map[string]string{original: seed, files[0]: seed + "/1", files[1]: seed + "/2"} {
		got, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
}
