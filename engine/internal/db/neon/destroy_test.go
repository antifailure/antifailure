package neon_test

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
	"github.com/antifailure/antifailure/engine/internal/db/neon"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The engine records a branch's Neon id only once Branch has returned it. A
// create that failed after Neon made the branch, an af up stopped between the
// two, or state from a build that kept no reference all leave a branch at Neon
// that af down knows only by its environment, and Destroy used to answer nil
// for that without asking Neon anything.

const destroyGolden = "gv_20260101000000_abcd1234"

// recordedAt is when af up wrote that it was about to make the branch, and a branch
// in these fakes is made three seconds later unless a test says otherwise.
var recordedAt = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// branchStore is a small stateful Neon project: it lists branches with their
// annotations, creates one on POST and reports the create's operation with the
// status it is told to, and deletes on DELETE.
type branchStore struct {
	mu       sync.Mutex
	branches map[string]storedBranch
	// createStatus is what the create's operation reports. "failed" is a
	// create Neon accepted and then did not finish, which leaves the branch.
	// createRefused refuses the create outright, which leaves nothing.
	createStatus  string
	createRefused bool
	// listStatus and deleteStatus, when not zero, are what every listing
	// and every delete answer.
	madeAt       time.Time // when every branch says it was made
	listStatus   int
	deleteStatus int
	lists        int
	deleted      []string
}

type storedBranch struct {
	name, parent string
	annotation   map[string]string
}

func newBranchStore(t *testing.T) (*neon.Provider, *branchStore) {
	t.Helper()
	bs := &branchStore{
		createStatus: "finished", madeAt: recordedAt.Add(3 * time.Second),
		branches: map[string]storedBranch{
			"br-gold": {name: "af-gv-gv-20260101000000-abcd1234", parent: "br-main", annotation: map[string]string{
				neon.AnnVersion: destroyGolden,
			}},
			"br-main": {name: "main"},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(bs.serve))
	t.Cleanup(srv.Close)
	p, err := neon.New(neon.Options{
		APIKey: secrets.New("secret-key-value"), ProjectID: "proj", BaseURL: srv.URL,
		Clock:        clock.NewFake(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)),
		PollInterval: time.Millisecond, PollTimeout: 5 * time.Second,
	})
	require.NoError(t, err)
	return p, bs
}

func (bs *branchStore) add(id, name, envID string) {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	bs.branches[id] = storedBranch{name: name, parent: "br-gold", annotation: map[string]string{
		neon.AnnEnvID: envID, neon.AnnFrom: destroyGolden,
	}}
}

func (bs *branchStore) ids() []string {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	out := make([]string, 0, len(bs.branches))
	for id := range bs.branches {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (bs *branchStore) serve(w http.ResponseWriter, r *http.Request) {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	const collection = "/projects/proj/branches"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == collection:
		bs.lists++
		if bs.listStatus != 0 {
			w.WriteHeader(bs.listStatus)
			_, _ = w.Write([]byte(`{"code":"forbidden","message":"the key may not list branches"}`))
			return
		}
		branches := []map[string]any{}
		annotations := map[string]any{}
		for id, b := range bs.branches {
			branches = append(branches, map[string]any{"id": id, "name": b.name, "parent_id": b.parent, "created_at": bs.madeAt})
			annotations[id] = map[string]any{"value": b.annotation}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"branches": branches, "annotations": annotations})
	case r.Method == http.MethodPost && r.URL.Path == collection:
		if bs.createRefused {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"code":"invalid_request","message":"the parent branch is not ready"}`))
			return
		}
		var body struct {
			Branch struct {
				Name     string `json:"name"`
				ParentID string `json:"parent_id"`
			} `json:"branch"`
			Annotation map[string]string `json:"annotation_value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id := "br-made-" + body.Branch.Name
		bs.branches[id] = storedBranch{name: body.Branch.Name, parent: body.Branch.ParentID, annotation: body.Annotation}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"branch":     map[string]any{"id": id, "name": body.Branch.Name, "created_at": bs.madeAt},
			"operations": []map[string]any{{"id": "op-1", "action": "create_branch", "status": bs.createStatus}},
		})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, collection+"/"):
		id := strings.TrimPrefix(r.URL.Path, collection+"/")
		if bs.deleteStatus != 0 {
			w.WriteHeader(bs.deleteStatus)
			_, _ = w.Write([]byte(`{"code":"branch_has_children","message":"the branch has children"}`))
			return
		}
		if _, ok := bs.branches[id]; !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"branches_not_found","message":"branch not found"}`))
			return
		}
		delete(bs.branches, id)
		bs.deleted = append(bs.deleted, id)
		_ = json.NewEncoder(w).Encode(map[string]any{"operations": []any{}})
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"no such route in this fake"}`))
	}
}

func TestDestroyWithNoReferenceRemovesTheEnvironmentsOwnBranch(t *testing.T) {
	p, bs := newBranchStore(t)
	bs.add("br-env-1", "af-env-env-1", "env-1")
	bs.add("br-env-2", "af-env-env-2", "env-2")
	ctx := context.Background()

	require.NoError(t, p.Destroy(ctx, provider.Branch{EnvID: "env-1", CreatedAt: recordedAt}))
	require.Equal(t, []string{"br-env-1"}, bs.deleted,
		"af down had no reference for env-1 and its branch at Neon is still billed")

	// Again, which is what a retried teardown does: the branch is gone, so
	// there is nothing to remove and that is success.
	require.NoError(t, p.Destroy(ctx, provider.Branch{EnvID: "env-1", CreatedAt: recordedAt}))
	require.Equal(t, []string{"br-env-1"}, bs.deleted)
	require.Equal(t, []string{"br-env-2", "br-gold", "br-main"}, bs.ids())
}

func TestDestroyWithNoReferenceGoesByTheAnnotationNotTheFoldedName(t *testing.T) {
	// env_1 folds to the same branch name as env-1. The annotation holds the
	// identifier exactly, and it is what Branch matches a retry on, so the
	// other environment's database is not the one removed.
	p, bs := newBranchStore(t)
	bs.add("br-env-1", "af-env-env-1", "env-1")
	// And a branch somebody made by hand is not ours, whatever it carries.
	bs.add("br-by-hand", "env-1-debugging", "env-1")

	require.NoError(t, p.Destroy(context.Background(), provider.Branch{EnvID: "env_1", CreatedAt: recordedAt}))
	require.Empty(t, bs.deleted)
	require.NoError(t, p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt}))
	require.Equal(t, []string{"br-env-1"}, bs.deleted)
}

func TestABranchWhoseCreateFailedHalfWayIsHandedBackWithTheError(t *testing.T) {
	// The engine records the reference a failed Branch hands back, and a
	// failed Branch handed back none, so nothing recorded the branch Neon had
	// already made and af down had nothing to remove it by.
	p, bs := newBranchStore(t)
	bs.createStatus = "failed"
	ctx := context.Background()

	b, err := p.Branch(ctx, destroyGolden, "env-3")
	require.Error(t, err)
	require.Contains(t, bs.ids(), "br-made-af-env-env-3", "Neon kept the branch the create made")
	require.Equal(t, provider.Branch{EnvID: "env-3", From: destroyGolden, ProviderRef: "br-made-af-env-env-3",
		CreatedAt: recordedAt.Add(3 * time.Second), New: true}, b)

	require.NoError(t, p.Destroy(ctx, b))
	require.Equal(t, []string{"br-made-af-env-env-3"}, bs.deleted)
}

func TestABranchWhoseCreateFailedHalfWayIsRemovedWhenNothingRecordedIt(t *testing.T) {
	// A process killed between the create and the journal records nothing,
	// so teardown has the environment and nothing else.
	p, bs := newBranchStore(t)
	bs.createStatus = "failed"
	ctx := context.Background()

	_, err := p.Branch(ctx, destroyGolden, "env-3")
	require.Error(t, err)

	require.NoError(t, p.Destroy(ctx, provider.Branch{EnvID: "env-3", CreatedAt: recordedAt}))
	require.Equal(t, []string{"br-made-af-env-env-3"}, bs.deleted)
}

func TestABranchNeonNeverMadeHandsBackNothing(t *testing.T) {
	p, bs := newBranchStore(t)
	bs.createRefused = true

	b, err := p.Branch(context.Background(), destroyGolden, "env-4")
	require.Error(t, err)
	require.Equal(t, provider.Branch{}, b, "a reference to nothing would be recorded and destroyed for ever")
}

func TestDestroyThatCannotLookSaysSoAndNamesTheBranchToRemove(t *testing.T) {
	p, bs := newBranchStore(t)
	bs.add("br-env-1", "af-env-env-1", "env-1")
	bs.listStatus = http.StatusForbidden

	err := p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt})
	require.Error(t, err, "af down would print removed for a branch nobody looked for")
	require.Contains(t, err.Error(), "env-1")
	require.Contains(t, err.Error(), "delete the branch af-env-env-1 of Neon project proj",
		"the person reading this has to know what to delete, and where")
	require.Contains(t, err.Error(), "HTTP 403", "Neon's answer was lost")
	require.NotContains(t, err.Error(), "the key may not list branches", "the service's own text can hold a secret")
	require.NotContains(t, err.Error(), "secret-key-value")
	require.Empty(t, bs.deleted)
}

func TestDestroyWithNoReferenceRemovesEveryBranchMadeForTheEnvironment(t *testing.T) {
	// Branch lists and then creates, so two af up runs that raced can each
	// have made one. Removing the first and stopping would leave the other
	// billed with nothing left that records it.
	p, bs := newBranchStore(t)
	bs.add("br-env-1", "af-env-env-1", "env-1")
	bs.add("br-env-1-raced", "af-env-env-1", "env-1")

	require.NoError(t, p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt}))
	sort.Strings(bs.deleted)
	require.Equal(t, []string{"br-env-1", "br-env-1-raced"}, bs.deleted)
}

func TestDestroyWhoseDeleteIsRefusedSaysWhichBranchAndWhy(t *testing.T) {
	p, bs := newBranchStore(t)
	bs.add("br-env-1", "af-env-env-1", "env-1")
	bs.deleteStatus = http.StatusUnprocessableEntity

	err := p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt})
	require.Error(t, err)
	require.Contains(t, err.Error(), "br-env-1")
	require.Contains(t, err.Error(), "HTTP 422")
	require.NotContains(t, err.Error(), "the branch has children", "the service's own text can hold a secret")
}

func TestDestroyWithNeitherReferenceNorEnvironmentIsRefused(t *testing.T) {
	p, bs := newBranchStore(t)
	bs.add("br-env-1", "af-env-env-1", "env-1")

	require.Error(t, p.Destroy(context.Background(), provider.Branch{}))
	require.Empty(t, bs.deleted)
	require.Zero(t, bs.lists)
}

func TestDestroyByReferenceRemovesThatBranchWithoutListing(t *testing.T) {
	p, bs := newBranchStore(t)
	bs.add("br-env-1", "af-env-env-1", "env-1")
	bs.add("br-env-2", "af-env-env-2", "env-2")

	require.NoError(t, p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", ProviderRef: "br-env-2"}))
	require.Equal(t, []string{"br-env-2"}, bs.deleted, "a recorded reference is the branch to remove")
	require.Zero(t, bs.lists)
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
			p, bs := newBranchStore(t)
			bs.add("br-env-1", "af-env-env-1", "env-1")
			bs.madeAt = at
			err := p.Destroy(context.Background(), provider.Branch{EnvID: "env-1", CreatedAt: recordedAt})
			var left *provider.LeftAloneError
			require.ErrorAs(t, err, &left)
			require.Equal(t, []string{"af-env-env-1"}, left.Names)
			require.Empty(t, bs.deleted, "another run's live database was deleted")
		})
	}
}

// When the branches cannot be listed the create is never sent, and the caller is told
// so; when the create is sent and refused, it is not.
func TestBranchSaysWhenTheServiceWasNeverAsked(t *testing.T) {
	p, bs := newBranchStore(t)
	var notAsked *provider.NotAskedError
	bs.listStatus = http.StatusForbidden
	_, err := p.Branch(context.Background(), destroyGolden, "env-1")
	require.ErrorAs(t, err, &notAsked)
	bs.listStatus = 0
	bs.createStatus = "failed"
	_, err = p.Branch(context.Background(), destroyGolden, "env-1")
	require.Error(t, err)
	require.False(t, errors.As(err, &notAsked), "the create was sent: %v", err)
}
