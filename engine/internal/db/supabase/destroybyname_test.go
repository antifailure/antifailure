package supabase

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// branchServer is a small stateful Supabase: it lists branches, answers a
// branch's detail, accepts the persistence PATCH and deletes on DELETE.
type branchServer struct {
	mu       sync.Mutex
	branches map[string]Branch
	deleted  []string
}

func (b *branchServer) serve() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/projects/proj/branches":
			out := []map[string]any{}
			for _, br := range b.branches {
				out = append(out, map[string]any{
					"id": br.ID, "name": br.Name, "project_ref": br.ProjectRef,
					"parent_project_ref": "proj", "is_default": false,
					"persistent": true, "status": "MIGRATIONS_PASSED",
				})
			}
			_ = json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(r.URL.Path, "/branches/"):
			id := strings.TrimPrefix(r.URL.Path, "/branches/")
			br, ok := b.branches[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"Not Found"}`))
				return
			}
			if r.Method == http.MethodDelete {
				delete(b.branches, id)
				b.deleted = append(b.deleted, id)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ref": br.ProjectRef})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func newBranchProvider(t *testing.T, names ...string) (*Provider, *branchServer) {
	t.Helper()
	bs := &branchServer{branches: map[string]Branch{}}
	for i, n := range names {
		id := "id-" + string(rune('a'+i))
		bs.branches[id] = Branch{ID: id, Name: n, ProjectRef: "ref-" + id}
	}
	srv := bs.serve()
	t.Cleanup(srv.Close)
	p, err := New(Options{Token: secrets.New("sbp_test"), ProjectRef: "proj", BaseURL: srv.URL})
	require.NoError(t, err)
	return p, bs
}

// af down said "removed the database branch" and the paid branch stayed,
// because Destroy returned at once for a branch with no provider reference
// (P4-11). The branch is named after the environment, so it is found by name.
func TestDestroyFindsTheBranchByTheEnvironmentNameWhenThereIsNoReference(t *testing.T) {
	p, bs := newBranchProvider(t, PrefixEnv+branchSafe("posthouse-master-6a489c"), PrefixEnv+branchSafe("someone-else"))
	ctx := context.Background()
	b := provider.Branch{EnvID: "posthouse-master-6a489c"}

	exists, err := p.BranchExists(ctx, b)
	require.NoError(t, err)
	require.True(t, exists)

	require.NoError(t, p.Destroy(ctx, b))
	require.Equal(t, []string{"id-a"}, bs.deleted, "only the environment's own branch")
	exists, err = p.BranchExists(ctx, b)
	require.NoError(t, err)
	require.False(t, exists)

	// Destroying again is success, as the conformance suite requires.
	require.NoError(t, p.Destroy(ctx, b))
	require.Equal(t, []string{"id-a"}, bs.deleted)
}

func TestDestroyByReferenceStillDeletesThatBranchAndBranchExistsAgrees(t *testing.T) {
	p, bs := newBranchProvider(t, PrefixEnv+"one")
	ctx := context.Background()
	b := provider.Branch{EnvID: "ignored", ProviderRef: "id-a"}
	exists, err := p.BranchExists(ctx, b)
	require.NoError(t, err)
	require.True(t, exists)
	require.NoError(t, p.Destroy(ctx, b))
	require.Equal(t, []string{"id-a"}, bs.deleted)
	exists, _ = p.BranchExists(ctx, b)
	require.False(t, exists)
}

func TestDestroyWithNeitherReferenceNorEnvironmentDoesNothing(t *testing.T) {
	p, bs := newBranchProvider(t, PrefixEnv+"one")
	require.NoError(t, p.Destroy(context.Background(), provider.Branch{}))
	require.Empty(t, bs.deleted)
}
