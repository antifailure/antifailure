package neon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/db/neon"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const productionPassword = "AF_FAKE_PRODUCTION"

type fakeBranch struct {
	id, name, parent, password string
	annotation                 map[string]string
}

// fakeNeon is a Neon project that keeps a password per branch. A new branch
// takes its parent's, as Neon documents for a parent that is not protected.
type fakeNeon struct {
	t       *testing.T
	url     string
	mu      sync.Mutex
	order   []string
	all     map[string]*fakeBranch
	created []string
	deleted []string
	// resets holds the branch each password reset was sent to.
	resets []string

	// What Neon might answer that a provider must not believe.
	createAnswers string
	resetAnswers  string
	resetIsANoop  bool
	resetFails    bool
	restoreTakes  bool
}

func newFakeNeon(t *testing.T) *fakeNeon {
	f := &fakeNeon{t: t, all: map[string]*fakeBranch{}}
	f.branch("br-main", "main", "", productionPassword)
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fakeNeon) branch(id, name, parent, password string) {
	f.order = append(f.order, id)
	f.all[id] = &fakeBranch{id: id, name: name, parent: parent, password: password, annotation: map[string]string{}}
}

func (f *fakeNeon) annotate(id, key, value string) { f.all[id].annotation[key] = value }

func (f *fakeNeon) provider() *neon.Provider { return testProvider(f.t, f.url) }

func (f *fakeNeon) password(p *neon.Provider, id string) (string, error) {
	conn, err := p.ConnString(context.Background(), provider.Branch{EnvID: "e", ProviderRef: id}, provider.ConnDirect)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(conn.Reveal())
	require.NoError(f.t, err)
	password, _ := u.User.Password()
	return password, nil
}

func (b *fakeBranch) json() map[string]any {
	return map[string]any{"id": b.id, "name": b.name, "parent_id": b.parent, "default": b.id == "br-main"}
}

func (f *fakeNeon) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/projects/proj")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	missing := func() {
		w.WriteHeader(http.StatusNotFound)
		writeJSON(w, map[string]string{"code": "not_found", "message": "not found"})
	}
	if parts[0] == "connection_uri" {
		b, ok := f.all[r.URL.Query().Get("branch_id")]
		if !ok {
			missing()
			return
		}
		writeJSON(w, map[string]string{"uri": "postgresql://neondb_owner:" + url.QueryEscape(b.password) + "@" + b.id + ".example.test/neondb"})
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		var list []map[string]any
		annotations := map[string]any{}
		for _, id := range f.order {
			if b, ok := f.all[id]; ok {
				list = append(list, b.json())
				annotations[id] = map[string]any{"value": b.annotation}
			}
		}
		writeJSON(w, map[string]any{"branches": list, "annotations": annotations})
	case len(parts) == 1 && r.Method == http.MethodPost:
		var body struct {
			Branch struct {
				Name     string `json:"name"`
				ParentID string `json:"parent_id"`
			} `json:"branch"`
			Annotation map[string]string `json:"annotation_value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id := fmt.Sprintf("br-new-%d", len(f.created)+1)
		f.created = append(f.created, id)
		f.branch(id, body.Branch.Name, body.Branch.ParentID, f.all[body.Branch.ParentID].password)
		f.all[id].annotation = body.Annotation
		if f.createAnswers != "" {
			id = f.createAnswers
		}
		writeJSON(w, map[string]any{"branch": f.all[id].json()})
	case f.all[parts[1]] == nil:
		missing()
	case len(parts) == 2 && r.Method == http.MethodGet:
		writeJSON(w, map[string]any{"branch": f.all[parts[1]].json()})
	case len(parts) == 2 && r.Method == http.MethodDelete:
		f.deleted = append(f.deleted, parts[1])
		delete(f.all, parts[1])
	case len(parts) == 3 && parts[2] == "restore":
		if f.restoreTakes {
			f.all[parts[1]].password = f.all[f.all[parts[1]].parent].password
		}
		writeJSON(w, map[string]any{})
	case len(parts) == 5 && parts[4] == "reset_password" && r.Method == http.MethodPost:
		f.resets = append(f.resets, parts[1])
		if f.resetFails {
			w.WriteHeader(http.StatusLocked)
			writeJSON(w, map[string]string{"code": "locked", "message": "another operation is running"})
			return
		}
		if !f.resetIsANoop {
			f.all[parts[1]].password = fmt.Sprintf("AF_FAKE_RESET_%d", len(f.resets))
		}
		answer := parts[1]
		if f.resetAnswers != "" {
			answer = f.resetAnswers
		}
		writeJSON(w, map[string]any{"role": map[string]string{"branch_id": answer, "name": parts[3]}})
	default:
		missing()
	}
}

func TestACopyOpensWithAPasswordProductionDoesNotHave(t *testing.T) {
	f := newFakeNeon(t)
	f.branch("br-gold", "af-gv-g", "br-main", productionPassword) // As an earlier version left it.
	p := f.provider()
	b, err := p.Branch(context.Background(), "g", "env-1")
	require.NoError(t, err)
	got, err := f.password(p, b.ProviderRef)
	require.NoError(t, err)
	require.Equal(t, "AF_FAKE_RESET_1", got)
	require.Equal(t, []string{b.ProviderRef}, f.resets, "a password was changed on another branch than the copy")
	require.Equal(t, productionPassword, f.all["br-main"].password)
}

func TestAGoldenCandidateGetsItsOwnPasswordBeforeAnythingConnects(t *testing.T) {
	f := newFakeNeon(t)
	// The refresh runs into its wait for a compute that is not there.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := f.provider().RefreshGolden(ctx, provider.GoldenSpec{Version: 17, RulesHash: "abcd1234"})
	require.Error(t, err, "no database answers here")
	require.Equal(t, []string{"br-new-1"}, f.resets)
	require.Equal(t, productionPassword, f.all["br-main"].password)
	require.Equal(t, []string{"br-new-1"}, f.deleted)
}

func TestAnAnswerThatNamesTheWrongBranchChangesNothingThere(t *testing.T) {
	// The create call answers with production's identifier. Everything after it
	// would then act on production: the new password, and the removal of a copy
	// that failed.
	t.Run("on create, for an environment", func(t *testing.T) {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-main", "of the golden")
		f.createAnswers = "br-main"
		_, err := f.provider().Branch(context.Background(), "g", "env-1")
		require.ErrorContains(t, err, "not a copy")
		require.Empty(t, f.resets)
		require.Empty(t, f.deleted)
	})
	t.Run("on create, for a golden", func(t *testing.T) {
		f := newFakeNeon(t)
		f.createAnswers = "br-main"
		_, err := f.provider().RefreshGolden(context.Background(), provider.GoldenSpec{Version: 17, RulesHash: "abcd1234"})
		require.ErrorContains(t, err, "not a copy")
		require.Empty(t, f.resets)
		require.Empty(t, f.deleted, "production was deleted as a failed candidate")
	})
	t.Run("on reset", func(t *testing.T) {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-main", "of the golden")
		f.resetAnswers = "br-main"
		_, err := f.provider().Branch(context.Background(), "g", "env-1")
		require.ErrorContains(t, err, "br-main")
	})
}

func TestNoAddressIsHandedOutForACopyThatOpensProduction(t *testing.T) {
	f := newFakeNeon(t)
	f.branch("br-gold", "af-gv-g", "br-main", productionPassword)
	f.branch("br-env", "af-env-env-1", "br-gold", productionPassword)
	f.annotate("br-env", "antifailure-env", "env-1")
	p := f.provider()

	_, err := f.password(p, "br-env")
	require.ErrorContains(t, err, "af up")
	require.NotContains(t, err.Error(), productionPassword)
	require.Empty(t, f.resets, "a password an application may be connected with was changed by a read")

	// Bringing the environment up again is what repairs it.
	_, err = p.Branch(context.Background(), "g", "env-1")
	require.NoError(t, err)
	got, err := f.password(p, "br-env")
	require.NoError(t, err)
	require.NotEqual(t, productionPassword, got)
}

func TestACopyComparesItselfWithTheBranchItCameFromAndNotOnlyTheDefault(t *testing.T) {
	// The project's default branch was changed after the golden was made.
	f := newFakeNeon(t)
	f.branch("br-old", "production", "br-main", "of the old default")
	f.branch("br-gold", "af-gv-g", "br-old", "of the old default")
	f.branch("br-env", "af-env-env-1", "br-gold", "of the old default")
	_, err := f.password(f.provider(), "br-env")
	require.ErrorContains(t, err, "af up")
}

func TestACopyComparesItselfWithTheDefaultBranchItDoesNotDescendFrom(t *testing.T) {
	// The branch it came from got a new password since, and production did not.
	f := newFakeNeon(t)
	f.branch("br-old", "production", "", "changed since")
	f.branch("br-gold", "af-gv-g", "br-old", productionPassword)
	f.branch("br-env", "af-env-env-1", "br-gold", productionPassword)
	_, err := f.password(f.provider(), "br-env")
	require.ErrorContains(t, err, "af up")
}

func TestAResetThatDidNotHappenIsAFailure(t *testing.T) {
	for name, set := range map[string]func(*fakeNeon){
		"Neon refused it":               func(f *fakeNeon) { f.resetFails = true },
		"Neon said yes and did nothing": func(f *fakeNeon) { f.resetIsANoop = true },
	} {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-main", productionPassword)
		set(f)
		p := f.provider()
		b, err := p.Branch(context.Background(), "g", "env-1")
		require.Error(t, err, name)
		require.Equal(t, "br-new-1", b.ProviderRef, "teardown would not know what to remove: %s", name)
		_, err = f.password(p, b.ProviderRef)
		require.Error(t, err, name)
	}
}

func TestARestoreThatBringsThePasswordBackIsRepaired(t *testing.T) {
	f := newFakeNeon(t)
	f.branch("br-gold", "af-gv-g", "br-main", productionPassword)
	f.restoreTakes = true
	p := f.provider()
	b, err := p.Branch(context.Background(), "g", "env-1")
	require.NoError(t, err)
	_, err = f.password(p, b.ProviderRef)
	require.NoError(t, err)
	require.NoError(t, p.Reset(context.Background(), b))
	got, err := f.password(p, b.ProviderRef)
	require.NoError(t, err)
	require.NotEqual(t, productionPassword, got)
}
