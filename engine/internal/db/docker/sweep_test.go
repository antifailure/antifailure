package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

// sweepDaemon fakes the Docker API calls sweepCandidates makes.
// It answers GET /containers/json with a list of containers and
// DELETE /containers/{id} to record deletions.
type sweepDaemon struct {
	containers []container.Summary
	deleted    atomic.Value // stores []string
}

func (d *sweepDaemon) init() {
	d.deleted.Store([]string{})
}

func (d *sweepDaemon) handler(w http.ResponseWriter, r *http.Request) {
	// Docker API paths include version prefix like /v1.47/
	path := r.URL.Path
	if strings.HasPrefix(path, "/v") {
		// Strip version prefix: /v1.47/containers/json -> /containers/json
		parts := strings.SplitN(path, "/", 3)
		if len(parts) == 3 {
			path = "/" + parts[2]
		}
	}
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/containers/json"):
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(d.containers)
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/containers/"):
		// Path is /containers/{id} or /containers/{id}?force=true etc.
		id := strings.TrimPrefix(path, "/containers/")
		if idx := strings.Index(id, "?"); idx >= 0 {
			id = id[:idx]
		}
		deleted := d.deleted.Load().([]string)
		d.deleted.Store(append(deleted, id))
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/json"):
		// For remove's waitForRemoval polling
		id := strings.TrimPrefix(strings.TrimSuffix(path, "/json"), "/containers/")
		if idx := strings.Index(id, "?"); idx >= 0 {
			id = id[:idx]
		}
		found := false
		for _, c := range d.containers {
			if c.ID == id {
				found = true
				break
			}
		}
		if found {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":     id,
				"State":  map[string]any{"Status": "running", "Running": true},
				"Config": map[string]any{"Labels": map[string]string{}},
			})
		} else {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such container: ` + id + `"}`))
		}
	default:
		http.NotFound(w, r)
	}
}

func (d *sweepDaemon) deletedIDs() []string {
	if v := d.deleted.Load(); v != nil {
		return v.([]string)
	}
	return nil
}

func makeContainer(id, name string, labels map[string]string, created time.Time, state container.ContainerState) container.Summary {
	if labels == nil {
		labels = map[string]string{}
	}
	labels[LabelCreated] = created.UTC().Format(time.RFC3339)
	return container.Summary{
		ID:      id,
		Names:   []string{"/" + name},
		Labels:  labels,
		Created: created.Unix(),
		State:   state,
	}
}

// makeContainerAt creates a container with the given creation time and labels.
// It automatically adds LabelCreated with the RFC3339 formatted time.
func makeContainerAt(id, name string, created time.Time, labels map[string]string, state container.ContainerState) container.Summary {
	return makeContainer(id, name, labels, created, state)
}

func TestSweep_ProjectScope(t *testing.T) {
	// Fixed base time for all tests
	baseTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		project     string
		containers  []container.Summary
		wantDeleted []string
		setInflight []string
	}{
		{
			name:    "project A leaves project B's 3 hour old candidate alone",
			project: "project-a-scope",
			containers: []container.Summary{
				makeContainerAt("id-b1", "af-candidate-b1", baseTime.Add(-3*time.Hour), map[string]string{
					LabelKind:    "candidate",
					LabelProject: "project-b-scope",
				}, container.StateRunning),
			},
			wantDeleted: []string{},
		},
		{
			name:    "another project's candidate 25h old is removed (hard cap)",
			project: "project-a",
			containers: []container.Summary{
				makeContainerAt("id-b-old", "af-candidate-b-old", baseTime.Add(-25*time.Hour), map[string]string{
					LabelKind:      "candidate",
					LabelProject:   "project-b",
					LabelOwnerHost: mustHostname(),
					LabelOwnerPID:  strconv.Itoa(os.Getpid()),
				}, container.StateRunning),
			},
			wantDeleted: []string{"id-b-old"},
		},
		{
			name:    "own project candidate 2h old, owner alive (this pid) is kept",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-own1", "af-candidate-own1", baseTime.Add(-2*time.Hour), map[string]string{
					LabelKind:      "candidate",
					LabelProject:   "project-scope",
					LabelOwnerHost: mustHostname(),
					LabelOwnerPID:  strconv.Itoa(os.Getpid()),
				}, container.StateRunning),
			},
			wantDeleted: []string{},
		},
		{
			name:    "own project candidate 2h old, dead owner pid is removed",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-dead1", "af-candidate-dead1", baseTime.Add(-2*time.Hour), map[string]string{
					LabelKind:      "candidate",
					LabelProject:   "project-scope",
					LabelOwnerHost: mustHostname(),
					LabelOwnerPID:  deadPID(t),
				}, container.StateRunning),
			},
			wantDeleted: []string{"id-dead1"},
		},
		{
			name:    "own project candidate 5m old, dead owner is kept (age is second condition)",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-young1", "af-candidate-young1", baseTime.Add(-5*time.Minute), map[string]string{
					LabelKind:      "candidate",
					LabelProject:   "project-scope",
					LabelOwnerHost: mustHostname(),
					LabelOwnerPID:  deadPID(t),
				}, container.StateRunning),
			},
			wantDeleted: []string{},
		},
		{
			name:    "candidate in inflight 2h old dead owner is kept",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-inflight1", "af-candidate-inflight1", baseTime.Add(-2*time.Hour), map[string]string{
					LabelKind:      "candidate",
					LabelProject:   "project-scope",
					LabelOwnerHost: mustHostname(),
					LabelOwnerPID:  deadPID(t),
				}, container.StateRunning),
			},
			setInflight: []string{"af-candidate-inflight1"},
			wantDeleted: []string{},
		}, {
			name:    "another attempt of a candidate in inflight 2h old dead owner is kept",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-inflight1", "af-candidate-inflight1-again-2", baseTime.Add(-2*time.Hour), map[string]string{
					LabelKind:      "candidate",
					LabelProject:   "project-scope",
					LabelOwnerHost: mustHostname(),
					LabelOwnerPID:  deadPID(t),
				}, container.StateRunning),
			},
			setInflight: []string{"af-candidate-inflight1"},
			wantDeleted: []string{},
		},
		{
			name:    "unlabeled legacy candidate 2h old is kept",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-legacy1", "af-candidate-legacy1", baseTime.Add(-2*time.Hour), map[string]string{
					LabelKind: "candidate",
				}, container.StateRunning),
			},
			wantDeleted: []string{},
		},
		{
			name:    "unlabeled legacy candidate 25h old is removed (hard cap)",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-legacy2", "af-candidate-legacy2", baseTime.Add(-25*time.Hour), map[string]string{
					LabelKind: "candidate",
				}, container.StateRunning),
			},
			wantDeleted: []string{"id-legacy2"},
		},
		{
			name:    "labeled alive owner 25h old is removed (hard cap)",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-cap1", "af-candidate-cap1", baseTime.Add(-25*time.Hour), map[string]string{
					LabelKind:      "candidate",
					LabelProject:   "project-scope",
					LabelOwnerHost: mustHostname(),
					LabelOwnerPID:  strconv.Itoa(os.Getpid()),
				}, container.StateRunning),
			},
			wantDeleted: []string{"id-cap1"},
		},
		{
			name:    "unparseable LabelCreated with recent daemon Created is kept",
			project: "project-scope",
			containers: []container.Summary{
				{
					ID:    "id-badtime1",
					Names: []string{"/af-candidate-badtime1"},
					Labels: map[string]string{
						LabelKind:      "candidate",
						LabelProject:   "project-scope",
						LabelOwnerHost: mustHostname(),
						LabelOwnerPID:  deadPID(t),
						LabelCreated:   "not-a-time",
					},
					Created: baseTime.Add(-5 * time.Minute).Unix(),
					State:   container.StateRunning,
				},
			},
			wantDeleted: []string{},
		},
		{
			name:    "other host same project 2h old is kept",
			project: "project-scope",
			containers: []container.Summary{
				makeContainerAt("id-otherhost1", "af-candidate-otherhost1", baseTime.Add(-2*time.Hour), map[string]string{
					LabelKind:      "candidate",
					LabelProject:   "project-scope",
					LabelOwnerHost: "other-host.example.com",
					LabelOwnerPID:  "12345",
				}, container.StateRunning),
			},
			wantDeleted: []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Use a fake clock for deterministic time control
			startTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			clk := clock.NewFake(startTime)

			d := &sweepDaemon{containers: tc.containers}
			d.init()
			srv := httptest.NewServer(http.HandlerFunc(d.handler))
			defer srv.Close()
			cli, err := client.New(client.WithHost(srv.URL), client.WithAPIVersion("1.47"))
			require.NoError(t, err)
			defer cli.Close()

			p := &Provider{cli: cli, clock: clk, project: tc.project}
			for _, name := range tc.setInflight {
				p.inflight.Store(name, struct{}{})
			}

			p.sweepCandidates(context.Background())

			deleted := d.deletedIDs()
			require.ElementsMatch(t, tc.wantDeleted, deleted, "deleted IDs mismatch")
		})
	}
}

func mustHostname() string {
	h, _ := os.Hostname()
	if h == "" {
		return "localhost"
	}
	return h
}

// deadPID starts a short-lived child process and returns its PID after it exits.
func deadPID(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("sleep", "0")
	cmd.Start()
	pid := cmd.Process.Pid
	cmd.Wait()
	return strconv.Itoa(pid)
}
