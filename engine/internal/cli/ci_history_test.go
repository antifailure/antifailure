package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// af ci tells the control plane that its checks began and how they ended. No
// environment comes up here, which is a run that has to be told like any other.
func TestCI_TellsTheControlPlaneThatItsChecksBeganAndEnded(t *testing.T) {
	t.Parallel()
	type event struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	var mu sync.Mutex
	var sent []event
	plane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/events" {
			http.NotFound(w, r)
			return
		}
		var batch struct {
			Events []event `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		sent = append(sent, batch.Events...)
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]int{"accepted": len(batch.Events)})
	}))
	t.Cleanup(plane.Close)
	dir := t.TempDir()
	nodeProject(t, dir)

	runCLI(t, dir, map[string]string{
		"AF_CONTROL_PLANE_URL": plane.URL, "AF_CONTROL_PLANE_TOKEN": "aft_0123456789012345678901234567890123456789",
	}, "ci", "--timeout", "20s")

	mu.Lock()
	defer mu.Unlock()
	var told []string
	for _, e := range sent {
		if e.Type == "checks.started" || e.Type == "checks.finished" {
			told = append(told, e.Type)
			require.NotEmpty(t, e.Payload["project"], "two projects in one repository would share a history")
		}
	}
	require.Equal(t, []string{"checks.started", "checks.finished"}, told)
}
