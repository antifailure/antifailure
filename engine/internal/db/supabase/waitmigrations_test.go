package supabase

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// migrationsAPI is a fake Supabase project whose branch listing a test can
// script call by call. The client under test sees nothing but the listing, so
// this is all it needs: it cannot tell a fake from the real API.
type migrationsAPI struct {
	mu sync.Mutex
	// replies answers successive GET /projects/proj/branches calls. Once the
	// last reply is exhausted it is repeated, so a branch that stays in one
	// status keeps answering the same way.
	replies [][]Branch
	// calls records every listing call in order, so a test can count polls.
	calls []string
}

func (m *migrationsAPI) serve() *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.calls = append(m.calls, r.Method+" "+r.URL.Path)
		n := len(m.calls) - 1
		var branches []Branch
		if len(m.replies) > 0 {
			if n < len(m.replies) {
				branches = m.replies[n]
			} else {
				branches = m.replies[len(m.replies)-1]
			}
		}
		m.mu.Unlock()

		if r.Method == http.MethodGet && r.URL.Path == "/projects/proj/branches" {
			out := make([]map[string]any, 0, len(branches))
			for _, b := range branches {
				out = append(out, map[string]any{
					"id":                     b.ID,
					"name":                   b.Name,
					"project_ref":            "preview",
					"parent_project_ref":     "proj",
					"is_default":             b.IsDefault,
					"persistent":             b.Persistent,
					"with_data":              b.WithData,
					"git_branch":             b.GitBranch,
					"status":                 b.Status,
					"preview_project_status": b.PreviewStatus,
					"created_at":             b.CreatedAt.UTC().Format(time.RFC3339),
				})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	}))
	return srv
}

func (m *migrationsAPI) client(srv *httptest.Server) *Client {
	return &Client{
		BaseURL:    srv.URL,
		Key:        secrets.New("sbp_test"),
		ProjectRef: "proj",
		// Sleeping is stubbed out: polls run back to back, and the only time
		// a test spends is the real HTTP round trip through httptest.
		Sleep:        func(context.Context, time.Duration) error { return nil },
		PollInterval: time.Millisecond,
		PollTimeout:  10 * time.Second,
	}
}

func migrationBranch(id, status string) Branch {
	return Branch{
		ID:               id,
		Name:             PrefixCandidate + "gv_20260101000000_abcd1234",
		ProjectRef:       "preview",
		ParentProjectRef: "proj",
		IsDefault:        false,
		Persistent:       true,
		WithData:         false,
		GitBranch:        "",
		Status:           status,
		PreviewStatus:    "ACTIVE_HEALTHY",
		CreatedAt:        time.Now().UTC(),
	}
}

func TestWaitMigrationsDoneReturnsNilAfterRunningThenFailed(t *testing.T) {
	// RUNNING_MIGRATIONS twice, then MIGRATIONS_FAILED: nil on the third poll.
	f := &migrationsAPI{replies: [][]Branch{
		{migrationBranch("br-1", "RUNNING_MIGRATIONS")},
		{migrationBranch("br-1", "RUNNING_MIGRATIONS")},
		{migrationBranch("br-1", "MIGRATIONS_FAILED")},
	}}
	srv := f.serve()
	defer srv.Close()
	c := f.client(srv)

	require.NoError(t, c.WaitMigrationsDone(context.Background(), "br-1"))
	require.Len(t, f.calls, 3, "it polled until the failure status arrived")
}

func TestWaitMigrationsDoneReturnsAtOnceForTerminalStatus(t *testing.T) {
	for _, status := range []string{"MIGRATIONS_PASSED", "MIGRATIONS_FAILED"} {
		t.Run(status, func(t *testing.T) {
			f := &migrationsAPI{replies: [][]Branch{{migrationBranch("br-1", status)}}}
			srv := f.serve()
			defer srv.Close()
			c := f.client(srv)

			require.NoError(t, c.WaitMigrationsDone(context.Background(), "br-1"))
			require.Len(t, f.calls, 1, status+" should return on the first poll")
		})
	}
}

// TestWaitMigrationsDoneDoesNotTrustFunctionsDeployedAlone is the ordering a
// real run showed: FUNCTIONS_DEPLOYED first, the migration replay still writing,
// MIGRATIONS_FAILED some seconds later. Returning at FUNCTIONS_DEPLOYED let the
// restore start while the replay recreated objects (claim_free already exists).
func TestWaitMigrationsDoneDoesNotTrustFunctionsDeployedAlone(t *testing.T) {
	f := &migrationsAPI{replies: [][]Branch{
		{migrationBranch("br-1", "FUNCTIONS_DEPLOYED")},
		{migrationBranch("br-1", "FUNCTIONS_DEPLOYED")},
		{migrationBranch("br-1", "MIGRATIONS_FAILED")},
	}}
	srv := f.serve()
	defer srv.Close()
	c := f.client(srv)
	c.MigrationQuiet = 10 * time.Millisecond // ten polls of quiet are needed

	require.NoError(t, c.WaitMigrationsDone(context.Background(), "br-1"))
	require.Len(t, f.calls, 3, "it kept polling past FUNCTIONS_DEPLOYED until the replay reported")
}

// A branch that stays at one of the ambiguous statuses for the whole quiet
// period is believed, and not before.
func TestWaitMigrationsDoneAcceptsAQuietAmbiguousStatus(t *testing.T) {
	for _, status := range []string{"FUNCTIONS_DEPLOYED", "FUNCTIONS_FAILED", ""} {
		t.Run(status, func(t *testing.T) {
			f := &migrationsAPI{replies: [][]Branch{{migrationBranch("br-1", status)}}}
			srv := f.serve()
			defer srv.Close()
			c := f.client(srv)
			c.MigrationQuiet = 5 * time.Millisecond // five polls at 1ms

			require.NoError(t, c.WaitMigrationsDone(context.Background(), "br-1"))
			require.Len(t, f.calls, 5, "returns on the fifth identical poll, not the first")
		})
	}
}

// Another status in between restarts the quiet count.
func TestWaitMigrationsDoneRestartsTheQuietCountOnAChange(t *testing.T) {
	f := &migrationsAPI{replies: [][]Branch{
		{migrationBranch("br-1", "FUNCTIONS_DEPLOYED")},
		{migrationBranch("br-1", "FUNCTIONS_DEPLOYED")},
		{migrationBranch("br-1", "RUNNING_MIGRATIONS")},
		{migrationBranch("br-1", "FUNCTIONS_DEPLOYED")},
	}}
	srv := f.serve()
	defer srv.Close()
	c := f.client(srv)
	c.MigrationQuiet = 3 * time.Millisecond

	require.NoError(t, c.WaitMigrationsDone(context.Background(), "br-1"))
	require.Len(t, f.calls, 6, "two polls, a reset, then three more")
}

func TestWaitMigrationsDoneGivesUpWhileStillWriting(t *testing.T) {
	for _, status := range []string{"CREATING_PROJECT", "RUNNING_MIGRATIONS"} {
		t.Run(status, func(t *testing.T) {
			// The branch stays in a writing status for every call, so the
			// client must keep polling until the timeout gives up.
			f := &migrationsAPI{replies: [][]Branch{{migrationBranch("br-1", status)}}}
			srv := f.serve()
			defer srv.Close()

			// A fake clock injects the sleeps, so advancing it pumps the
			// polls without spending real seconds between them.
			fc := clock.NewFake(time.Now())
			c := &Client{
				BaseURL:      srv.URL,
				Key:          secrets.New("sbp_test"),
				ProjectRef:   "proj",
				Sleep:        fc.Sleep,
				PollInterval: time.Second,
				PollTimeout:  100 * time.Millisecond,
			}

			done := make(chan error, 1)
			go func() {
				done <- c.WaitMigrationsDone(context.Background(), "br-1")
			}()

			// Release each blocked sleep, then the next poll runs, while the
			// short real deadline runs down. The watchdog keeps a dead client
			// from hanging the suite.
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			watchdog := time.After(5 * time.Second)
			for {
				select {
				case err := <-done:
					require.Error(t, err)
					require.Contains(t, err.Error(),
						"supabase: branch br-1 was still "+status+" after")
					require.GreaterOrEqual(t, len(f.calls), 2,
						"it kept polling while the branch was still writing")
					return
				case <-ticker.C:
					fc.Advance(time.Second)
				case <-watchdog:
					t.Fatal("WaitMigrationsDone did not return before the timeout")
				}
			}
		})
	}
}

func TestWaitMigrationsDoneErrorsWhenTheBranchDisappears(t *testing.T) {
	// Seen once, then gone: Supabase is not hiding it between polls, so that
	// is an error rather than more polling.
	f := &migrationsAPI{replies: [][]Branch{
		{migrationBranch("br-1", "RUNNING_MIGRATIONS")},
		{},
	}}
	srv := f.serve()
	defer srv.Close()
	c := f.client(srv)

	err := c.WaitMigrationsDone(context.Background(), "br-1")
	require.Error(t, err)
	require.Equal(t, "supabase: branch br-1 disappeared while its migrations ran", err.Error())
	require.Len(t, f.calls, 2)
}

// A failed replay is normal on a branch, and Supabase's status says so in
// alarming words. When the wait ends on MIGRATIONS_FAILED the client says once
// what it means, so the user is not left to read the word alone.
func TestWaitMigrationsDoneExplainsMigrationsFailedOnce(t *testing.T) {
	f := &migrationsAPI{replies: [][]Branch{
		{migrationBranch("br-1", "RUNNING_MIGRATIONS")},
		{migrationBranch("br-1", "MIGRATIONS_FAILED")},
	}}
	srv := f.serve()
	defer srv.Close()
	c := f.client(srv)
	var lines []string
	c.progress = func(line string) { lines = append(lines, line) }

	require.NoError(t, c.WaitMigrationsDone(context.Background(), "br-1"))

	var explained []string
	for _, line := range lines {
		if strings.Contains(line, "MIGRATIONS_FAILED") && strings.Contains(line, "expected") {
			explained = append(explained, line)
		}
	}
	require.Len(t, explained, 1, "exactly one explanation line: %q", lines)
	// The exact sentence, so the line can never drift into naming the branch
	// or the project. Checking for the bare ref "proj" would match "project's".
	require.Equal(t, "Supabase lists this branch as MIGRATIONS_FAILED. That is expected: it replays your project's migrations on a new branch and the replay fails, then Antifailure empties the branch and fills it from the golden. Nothing here needs fixing.", explained[0])
}

func TestWaitMigrationsDoneDoesNotExplainMigrationsPassed(t *testing.T) {
	f := &migrationsAPI{replies: [][]Branch{{migrationBranch("br-1", "MIGRATIONS_PASSED")}}}
	srv := f.serve()
	defer srv.Close()
	c := f.client(srv)
	var lines []string
	c.progress = func(line string) { lines = append(lines, line) }

	require.NoError(t, c.WaitMigrationsDone(context.Background(), "br-1"))
	require.Empty(t, lines, "a passing replay needs no explanation")
}

func TestWaitMigrationsDoneWithoutReporterDoesNotPanicOnFailure(t *testing.T) {
	f := &migrationsAPI{replies: [][]Branch{{migrationBranch("br-1", "MIGRATIONS_FAILED")}}}
	srv := f.serve()
	defer srv.Close()
	c := f.client(srv)
	c.progress = nil

	require.NotPanics(t, func() {
		require.NoError(t, c.WaitMigrationsDone(context.Background(), "br-1"))
	})
}
