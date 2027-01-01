package xata

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The engine records a branch's Xata id only once Branch has returned it. A
// create Xata accepted whose wait for ready then failed, an af up stopped
// between the two, or state from a build that kept no reference all leave a
// branch at Xata that af down knows only by its environment, and Destroy used
// to answer nil for that without asking Xata anything.
//
// These drive the API shapes over httptest and need no Postgres, unlike the
// suite over fakexata, because nothing here connects to a branch.

const unrecordedGolden = "gv_20260101000000_abcd1234"

// recordedAt is when af up wrote that it was about to make the branch, and a branch
// in these fakes is made three seconds later unless a test says otherwise.
var recordedAt = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// unrecordedProject is a small stateful Xata project: it lists branches,
// creates one on POST, answers a branch's status read with the status it is
// told to, and deletes on DELETE.
type unrecordedProject struct {
	mu       sync.Mutex
	branches map[string]string // id to name
	named    bool              // a read of one branch answers as the listing does
	// statusCode, when not zero, is what a read of one branch answers, which
	// is the wait for ready that follows a create.
	statusCode int
	// listCode and deleteCode, when not zero, are what every listing and
	// every delete answer.
	madeAt     time.Time // when every branch says it was made
	listCode   int
	deleteCode int
	lists      int
	deleted    []string
}

func newUnrecordedProject(t *testing.T) (*Provider, *unrecordedProject) {
	t.Helper()
	up := &unrecordedProject{madeAt: recordedAt.Add(3 * time.Second), branches: map[string]string{
		"br-root": "main",
		"br-gold": PrefixGolden + branchSafe(unrecordedGolden),
	}}
	srv := httptest.NewServer(http.HandlerFunc(up.serve))
	t.Cleanup(srv.Close)
	p, err := New(Options{
		APIKey: secrets.New("xau_secret_key_value"), OrgID: "org", ProjectID: "proj",
		BaseURL:      srv.URL,
		Clock:        clock.NewFake(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)),
		PollInterval: time.Millisecond, PollTimeout: 5 * time.Second,
	})
	require.NoError(t, err)
	return p, up
}

func (up *unrecordedProject) ids() []string {
	up.mu.Lock()
	defer up.mu.Unlock()
	out := make([]string, 0, len(up.branches))
	for id := range up.branches {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (up *unrecordedProject) serve(w http.ResponseWriter, r *http.Request) {
	up.mu.Lock()
	defer up.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	const collection = "/organizations/org/projects/proj/branches"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == collection:
		up.lists++
		if up.listCode != 0 {
			w.WriteHeader(up.listCode)
			_, _ = w.Write([]byte(`{"id":"x","message":"the key may not list branches"}`))
			return
		}
		branches := []map[string]any{}
		for id, name := range up.branches {
			b := map[string]any{"id": id, "name": name, "createdAt": up.madeAt}
			switch id {
			case "br-root":
			case "br-gold":
				b["parentID"] = "br-root"
			default:
				b["parentID"] = "br-gold"
			}
			branches = append(branches, b)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"branches": branches})
	case r.Method == http.MethodPost && r.URL.Path == collection:
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id := "br-made-" + body.Name
		up.branches[id] = body.Name
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "name": body.Name, "createdAt": up.madeAt})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, collection+"/"):
		if up.statusCode != 0 {
			w.WriteHeader(up.statusCode)
			_, _ = w.Write([]byte(`{"id":"x","message":"the status could not be read"}`))
			return
		}
		if id := strings.TrimPrefix(r.URL.Path, collection+"/"); up.named {
			name, there := up.branches[id]
			if !there {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			parent := map[bool]string{true: "br-gold"}[id != "br-root"]
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "name": name, "parentID": parent})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": strings.TrimPrefix(r.URL.Path, collection+"/"),
			"status": map[string]any{"statusType": "HEALTHY", "lifecycle": map[string]any{"state": "ready"}}})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, collection+"/"):
		id := strings.TrimPrefix(r.URL.Path, collection+"/")
		if up.deleteCode != 0 {
			w.WriteHeader(up.deleteCode)
			_, _ = w.Write([]byte(`{"id":"x","message":"the branch has children"}`))
			return
		}
		if _, ok := up.branches[id]; !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"id":"x","message":"no such branch"}`))
			return
		}
		delete(up.branches, id)
		up.deleted = append(up.deleted, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"id":"x","message":"no such route in this fake"}`))
	}
}

func TestDestroyWithNoReferenceRemovesTheBranchNamedForTheEnvironment(t *testing.T) {
	p, up := newUnrecordedProject(t)
	up.branches["br-env-1"] = PrefixEnv + "env-1"
	up.branches["br-env-2"] = PrefixEnv + "env-2"
	ctx := context.Background()

	require.NoError(t, p.Destroy(ctx, provider.Branch{EnvID: "env-1", CreatedAt: recordedAt}))
	require.Equal(t, []string{"br-env-1"}, up.deleted,
		"af down had no reference for env-1 and its branch at Xata is still billed")

	// Again, which is what a retried teardown does: the branch is gone, so
	// there is nothing to remove and that is success.
	require.NoError(t, p.Destroy(ctx, provider.Branch{EnvID: "env-1", CreatedAt: recordedAt}))
	require.Equal(t, []string{"br-env-1"}, up.deleted)
	require.Equal(t, []string{"br-env-2", "br-gold", "br-root"}, up.ids())
}

func TestABranchWhoseWaitForReadyFailedIsHandedBackWithTheError(t *testing.T) {
	// The engine records the reference a failed Branch hands back, and a
	// failed Branch handed back none, so nothing recorded the branch Xata had
	// already made and af down had nothing to remove it by.
	p, up := newUnrecordedProject(t)
	up.statusCode = http.StatusBadGateway
	ctx := context.Background()

	b, err := p.Branch(ctx, unrecordedGolden, "env-3")
	require.Error(t, err)
	require.Contains(t, up.ids(), "br-made-af-env-env-3", "Xata kept the branch the create made")
	require.Equal(t, provider.Branch{EnvID: "env-3", From: unrecordedGolden, ProviderRef: "br-made-af-env-env-3",
		CreatedAt: recordedAt.Add(3 * time.Second), New: true}, b)

	require.NoError(t, p.Destroy(ctx, b))
	require.Equal(t, []string{"br-made-af-env-env-3"}, up.deleted)
}

func TestABranchWhoseWaitForReadyFailedIsRemovedWhenNothingRecordedIt(t *testing.T) {
	// A process killed between the create and the journal records nothing,
	// so teardown has the environment and nothing else.
	p, up := newUnrecordedProject(t)
	up.statusCode = http.StatusBadGateway
	ctx := context.Background()

	_, err := p.Branch(ctx, unrecordedGolden, "env-3")
	require.Error(t, err)

	require.NoError(t, p.Destroy(ctx, provider.Branch{EnvID: "env-3", CreatedAt: recordedAt}))
	require.Equal(t, []string{"br-made-af-env-env-3"}, up.deleted)
}

func TestDestroyThatCannotLookSaysSoAndNamesTheBranchToRemove(t *testing.T) {
	p, up := newUnrecordedProject(t)
	up.branches["br-env-1"] = PrefixEnv + "env-1"
	up.listCode = http.StatusForbidden

	err := p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt})
	require.Error(t, err, "af down would print removed for a branch nobody looked for")
	require.Contains(t, err.Error(), "env-1")
	require.Contains(t, err.Error(), "delete the branch af-env-env-1 of Xata project org/proj",
		"the person reading this has to know what to delete, and where")
	require.Contains(t, err.Error(), "HTTP 403", "Xata's answer was lost")
	require.NotContains(t, err.Error(), "the key may not list branches", "the service's own text can hold a secret")
	require.NotContains(t, err.Error(), "xau_secret_key_value")
	require.Empty(t, up.deleted)
}

func TestDestroyWithNoReferenceLeavesABranchWithAnotherName(t *testing.T) {
	// Only the exact name Branch gives the environment. A branch that merely
	// starts with it, and one somebody made by hand, are left alone.
	p, up := newUnrecordedProject(t)
	up.branches["br-env-10"] = PrefixEnv + "env-10"
	up.branches["br-by-hand"] = "env-1"

	require.NoError(t, p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt}))
	require.Empty(t, up.deleted)
}

func TestDestroyWithNoReferenceRemovesEveryBranchMadeForTheEnvironment(t *testing.T) {
	// Branch lists and then creates, so two af up runs that raced can each
	// have made one. Removing the first and stopping would leave the other
	// billed with nothing left that records it.
	p, up := newUnrecordedProject(t)
	up.branches["br-env-1"] = PrefixEnv + "env-1"
	up.branches["br-env-1-raced"] = PrefixEnv + "env-1"

	require.NoError(t, p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt}))
	sort.Strings(up.deleted)
	require.Equal(t, []string{"br-env-1", "br-env-1-raced"}, up.deleted)
}

func TestDestroyWhoseDeleteIsRefusedSaysWhichBranchAndWhy(t *testing.T) {
	p, up := newUnrecordedProject(t)
	up.branches["br-env-1"] = PrefixEnv + "env-1"
	up.deleteCode = http.StatusConflict

	err := p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt})
	require.Error(t, err)
	require.Contains(t, err.Error(), "br-env-1")
	require.Contains(t, err.Error(), "HTTP 409")
	require.NotContains(t, err.Error(), "the branch has children", "the service's own text can hold a secret")
}

func TestDestroyWithNeitherReferenceNorEnvironmentIsRefused(t *testing.T) {
	p, up := newUnrecordedProject(t)
	up.branches["br-env-1"] = PrefixEnv + "env-1"

	require.Error(t, p.Destroy(context.Background(), provider.Branch{}))
	require.Empty(t, up.deleted)
	require.Zero(t, up.lists)
}

func TestDestroyByReferenceRemovesThatBranchWithoutListing(t *testing.T) {
	p, up := newUnrecordedProject(t)
	up.branches["br-env-1"] = PrefixEnv + "env-1"
	up.branches["br-env-2"] = PrefixEnv + "env-2"

	require.NoError(t, p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", ProviderRef: "br-env-2"}))
	require.Equal(t, []string{"br-env-2"}, up.deleted, "a recorded reference is the branch to remove")
	require.Zero(t, up.lists)
}

// Two runs of one pull request share the environment's name. A branch that was there
// before this checkout's record, that came long after it, or whose time is unknown is
// another run's: it is named and left.
func TestDestroyWithNoReferenceLeavesABranchThisCheckoutDidNotBegin(t *testing.T) {
	for name, at := range map[string]time.Time{
		"made before the record": recordedAt.Add(-10 * time.Second),
		"made long after it":     recordedAt.Add(time.Hour),
		"made nobody knows when": {},
	} {
		t.Run(name, func(t *testing.T) {
			p, up := newUnrecordedProject(t)
			up.branches["br-env-1"] = PrefixEnv + "env-1"
			up.madeAt = at
			err := p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt})
			var left *provider.LeftAloneError
			require.ErrorAs(t, err, &left)
			require.Equal(t, []string{"af-env-env-1"}, left.Names)
			require.Empty(t, up.deleted, "another run's live database was deleted")
		})
	}
}

// When the branches cannot be listed the create is never sent, and the caller is told
// so; when the create is sent and refused, it is not.
func TestBranchSaysWhenTheServiceWasNeverAsked(t *testing.T) {
	p, up := newUnrecordedProject(t)
	var notAsked *provider.NotAskedError
	up.listCode = http.StatusForbidden
	_, err := p.Branch(context.Background(), unrecordedGolden, "env-1")
	require.ErrorAs(t, err, &notAsked)
	up.listCode = 0
	up.statusCode = http.StatusForbidden
	_, err = p.Branch(context.Background(), unrecordedGolden, "env-1")
	require.Error(t, err)
	require.False(t, errors.As(err, &notAsked), "the create was sent: %v", err)
}
