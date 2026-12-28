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
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const productionPassword = "AF_FAKE_PRODUCTION"

type fakeBranch struct {
	id, name, parent, password string
	confirmed                  string
	annotation                 map[string]string
}

// fakeNeon is a Neon project that keeps a password per branch. A new branch
// takes its parent's, as Neon documents for a parent that is not protected.
type fakeNeon struct {
	staleRoot bool
	t         *testing.T
	url       string
	mu        sync.Mutex
	order     []string
	all       map[string]*fakeBranch
	created   []string
	deleted   []string
	// resets holds the branch each password reset was sent to.
	resets []string

	// What Neon might answer that a provider must not believe.
	createAnswers string
	resetAnswers  string
	resetIsANoop  bool
	resetFails    bool
	restoreTakes  bool
	pooledParent  bool
	poolURI       string
	directURI     string
	noURI         bool
	hidesPassword bool
	readParent    string
	defaultRoles  []string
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

func (f *fakeNeon) provider() *neon.Provider {
	p := testProvider(f.t, f.url)
	neon.UseLoginFixture(p, func(_ context.Context, _ secrets.Value, key string, uri secrets.Value, save bool) (bool, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		b := f.all[strings.TrimPrefix(key, "neon/")]
		u, err := url.Parse(uri.Reveal())
		if err != nil || b == nil {
			return false, fmt.Errorf("missing copy")
		}
		pw, _ := u.User.Password()
		if pw != b.password {
			return false, fmt.Errorf("copy refused login")
		}
		if save {
			b.confirmed = pw
		}
		return b.confirmed == pw, nil
	})
	return p
}

func (f *fakeNeon) password(p *neon.Provider, id string) (string, error) {
	f.mu.Lock()
	env := strings.TrimPrefix(f.all[id].name, neon.PrefixEnv)
	f.mu.Unlock()
	conn, err := p.ConnString(context.Background(), provider.Branch{EnvID: env, ProviderRef: id}, provider.ConnDirect)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(conn.Reveal())
	require.True(f.t, err == nil)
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
	if parts[0] == "endpoints" {
		var endpoints []map[string]string
		for id := range f.all {
			endpoints = append(endpoints, map[string]string{"branch_id": id, "host": id + ".example.test", "type": "read_write"})
		}
		writeJSON(w, map[string]any{"endpoints": endpoints})
		return
	}
	if parts[0] == "connection_uri" {
		if f.noURI {
			writeJSON(w, map[string]string{})
			return
		}
		if f.staleRoot && r.URL.Query().Get("branch_id") == "br-main" {
			writeJSON(w, map[string]string{"uri": "postgresql://neondb_owner:stale@br-main.example.test/neondb"})
			return
		}
		if f.directURI != "" && r.URL.Query().Get("branch_id") == "br-env" && r.URL.Query().Get("pooled") == "false" {
			writeJSON(w, map[string]string{"uri": f.directURI})
			return
		}
		if f.poolURI != "" && r.URL.Query().Get("pooled") == "true" {
			writeJSON(w, map[string]string{"uri": f.poolURI})
			return
		}
		if f.defaultRoles != nil && r.URL.Query().Get("branch_id") == "br-main" {
			missing()
			return
		}
		if f.pooledParent && r.URL.Query().Get("pooled") == "true" {
			writeJSON(w, map[string]string{"uri": "postgresql://neondb_owner:" + productionPassword + "@br-main.example.test/neondb"})
			return
		}
		b, ok := f.all[r.URL.Query().Get("branch_id")]
		if !ok {
			missing()
			return
		}
		writeJSON(w, map[string]string{"uri": "postgresql://" + url.UserPassword("neondb_owner", b.password).String() + "@" + b.id + ".example.test/neondb"})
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
		if f.all[f.createAnswers] != nil {
			id = f.createAnswers
		}
		answer := f.all[id].json()
		if f.createAnswers != "" {
			answer["id"] = f.createAnswers
		}
		writeJSON(w, map[string]any{"branch": answer})
	case f.all[parts[1]] == nil:
		missing()
	case len(parts) == 3 && parts[1] == "br-main" && parts[2] == "roles":
		var roles []map[string]string
		for _, name := range f.defaultRoles {
			roles = append(roles, map[string]string{"name": name})
		}
		writeJSON(w, map[string]any{"roles": roles})
	case len(parts) == 2 && r.Method == http.MethodGet:
		answer := f.all[parts[1]].json()
		if f.readParent != "" {
			answer["parent_id"] = f.readParent
		}
		writeJSON(w, map[string]any{"branch": answer})
	case len(parts) == 2 && r.Method == http.MethodDelete:
		f.deleted = append(f.deleted, parts[1])
		delete(f.all, parts[1])
	case len(parts) == 3 && parts[2] == "restore":
		if f.restoreTakes {
			f.all[parts[1]].password = f.all[f.all[parts[1]].parent].password
		}
		writeJSON(w, map[string]any{})
	case len(parts) == 5 && parts[4] == "reveal_password" && f.hidesPassword:
		missing()
	case len(parts) == 5 && parts[4] == "reveal_password" && parts[3] == "neondb_owner" && r.Method == http.MethodGet:
		writeJSON(w, map[string]string{"password": f.all[parts[1]].password})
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
	require.True(t, got == "AF_FAKE_RESET_1")
	require.Equal(t, []string{b.ProviderRef}, f.resets, "a password was changed on another branch than the copy")
	require.True(t, productionPassword == f.all["br-main"].password)
}

func TestAGoldenCandidateGetsItsOwnPasswordBeforeAnythingConnects(t *testing.T) {
	f := newFakeNeon(t)
	// The refresh runs into its wait for a compute that is not there.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := f.provider().RefreshGolden(ctx, provider.GoldenSpec{Version: 17, RulesHash: "abcd1234"})
	require.Error(t, err, "no database answers here")
	require.Equal(t, []string{"br-new-1"}, f.resets)
	require.True(t, productionPassword == f.all["br-main"].password)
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
		require.ErrorContains(t, err, "requested role and branch")
		require.NotContains(t, err.Error(), "br-main")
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
	require.True(t, got != productionPassword)
}

func TestACopyComparesItselfWithTheBranchItCameFromAndNotOnlyTheDefault(t *testing.T) {
	// The project's default branch was changed after the golden was made.
	f := newFakeNeon(t)
	f.branch("br-old", "production", "br-main", "of the old default")
	f.branch("br-gold", "af-gv-g", "br-old", "of the old default")
	f.branch("br-env", "af-env-env-1", "br-gold", "of the old default")
	_, err := f.password(f.provider(), "br-env")
	require.ErrorContains(t, err, "af up")
	// Even when the golden itself has since changed its password.
	f.mu.Lock()
	f.all["br-gold"].password = "golden only"
	f.mu.Unlock()
	_, err = f.password(f.provider(), "br-env")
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
	// Even when the golden itself has since changed its password.
	f.mu.Lock()
	f.all["br-gold"].password = "golden only"
	f.mu.Unlock()
	_, err = f.password(f.provider(), "br-env")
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
	require.True(t, got != productionPassword)
}

func TestCopyLoginBoundaries(t *testing.T) {
	ctx := context.Background()
	t.Run("unchanged golden password", func(t *testing.T) {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-main", "distinct")
		f.resetIsANoop = true
		_, err := f.provider().Branch(ctx, "g", "env-1")
		require.ErrorContains(t, err, "reset did not change")
	})
	t.Run("password changed after read", func(t *testing.T) {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-main", "golden")
		f.branch("br-env", "af-env-e", "br-gold", "distinct")
		f.all["br-env"].confirmed = "distinct"
		p := f.provider()
		_, err := f.password(p, "br-env")
		require.NoError(t, err)
		f.mu.Lock()
		f.all["br-env"].password = productionPassword
		f.mu.Unlock()
		_, err = f.password(p, "br-env")
		require.Error(t, err)
	})
	t.Run("missing ancestor", func(t *testing.T) {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-missing", "golden")
		f.branch("br-env", "af-env-e", "br-gold", "distinct")
		f.all["br-env"].confirmed = "distinct"
		_, err := f.password(f.provider(), "br-env")
		require.Error(t, err)
	})
	t.Run("another copy returned by create", func(t *testing.T) {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-main", "distinct")
		f.createAnswers = "br-gold"
		b, err := f.provider().Branch(ctx, "g", "env-1")
		require.Error(t, err)
		require.Empty(t, b.ProviderRef)
		require.Empty(t, f.resets)
	})
	t.Run("another copy returned for candidate", func(t *testing.T) {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-main", "distinct")
		f.createAnswers = "br-gold"
		f.resetFails = true
		_, err := f.provider().RefreshGolden(ctx, provider.GoldenSpec{Version: 17, RulesHash: "abcd1234"})
		require.Error(t, err)
		require.Empty(t, f.deleted)
		require.Empty(t, f.resets)
	})
	t.Run("pooled response", func(t *testing.T) {
		f := newFakeNeon(t)
		f.branch("br-gold", "af-gv-g", "br-main", "golden")
		f.branch("br-env", "af-env-e", "br-gold", "distinct")
		f.all["br-env"].confirmed = "distinct"
		f.pooledParent = true
		_, err := f.provider().ConnString(ctx, provider.Branch{EnvID: "e", ProviderRef: "br-env"}, provider.ConnPooled)
		require.Error(t, err)
	})
}

func TestEnvironmentCannotAskForGolden(t *testing.T) {
	f := newFakeNeon(t)
	f.branch("br-gold", "af-gv-g", "br-main", "distinct")
	_, err := f.provider().ConnString(context.Background(), provider.Branch{EnvID: "e", ProviderRef: "br-gold"}, provider.ConnDirect)
	require.Error(t, err)
}

func TestNewDefaultWithoutTheRole(t *testing.T) {
	for _, tt := range []struct {
		name  string
		roles []string
		allow bool
	}{
		{"absent", []string{"different_owner"}, true},
		{"present", []string{"neondb_owner"}, false},
		{"unknown", []string{}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeNeon(t)
			f.branch("br-old", "old", "", productionPassword)
			f.branch("br-gold", "af-gv-g", "br-old", "golden")
			f.branch("br-env", "af-env-e", "br-gold", "distinct")
			f.all["br-env"].confirmed = "distinct"
			f.defaultRoles = tt.roles
			_, err := f.password(f.provider(), "br-env")
			if tt.allow {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestRetryRequiresRequestedGolden(t *testing.T) {
	for _, version := range []string{"missing", "g"} {
		t.Run(version, func(t *testing.T) {
			f := newFakeNeon(t)
			f.branch("br-gold", "af-gv-g", "br-main", "golden")
			f.branch("br-env", "af-env-e", "br-main", productionPassword)
			f.annotate("br-env", neon.AnnEnvID, "e")
			_, readErr := f.password(f.provider(), "br-env")
			require.ErrorContains(t, readErr, "requested golden")
			b, err := f.provider().Branch(context.Background(), version, "e")
			require.Error(t, err)
			if version == "g" {
				require.ErrorContains(t, err, "wrong parent")
			}
			require.Empty(t, b.ProviderRef)
			require.Empty(t, f.resets)
		})
	}
}

func TestAddressBelongsToCopy(t *testing.T) {
	for _, tc := range []struct {
		name, host, query string
		allow             bool
	}{
		{"valid", "br-env-pooler.example.test", "", true},
		{"sibling", "br-other-pooler.example.test", "", false},
		{"override", "br-env-pooler.example.test", "?hostaddr=192.0.2.1", false},
		{"password", "br-env-pooler.example.test", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeNeon(t)
			f.branch("br-gold", "af-gv-g", "br-main", "golden")
			f.branch("br-env", "af-env-e", "br-gold", "distinct")
			f.all["br-env"].confirmed = "distinct"
			f.branch("br-other", "af-env-other", "br-gold", "other")
			pw := "distinct"
			if tc.name == "password" {
				pw = "other"
			}
			f.poolURI = "postgresql://neondb_owner:" + pw + "@" + tc.host + "/neondb" + tc.query
			_, err := f.provider().ConnString(context.Background(), provider.Branch{EnvID: "e", From: "g", ProviderRef: "br-env"}, provider.ConnPooled)
			if tc.allow {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestDirectAddressMatchesRole(t *testing.T) {
	for _, tc := range []struct{ name, user, host, version string }{
		{"different password", "neondb_owner:other", "br-env", "g"},
		{"different role", "other:distinct", "br-env", "g"},
		{"different host", "neondb_owner:distinct", "br-other", "g"},
		{"different golden", "neondb_owner:distinct", "br-env", "second"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeNeon(t)
			f.branch("br-gold", "af-gv-g", "br-main", "golden")
			f.branch("br-second", "af-gv-second", "br-main", "second")
			f.branch("br-env", "af-env-e", "br-gold", "distinct")
			f.all["br-env"].confirmed = "distinct"
			f.directURI = "postgresql://" + tc.user + "@" + tc.host + ".example.test/neondb"
			_, err := f.provider().ConnString(context.Background(), provider.Branch{EnvID: "e", From: tc.version, ProviderRef: "br-env"}, provider.ConnDirect)
			require.Error(t, err)
		})
	}
}

func TestRunningCopySurvivesRefresh(t *testing.T) {
	ctx := context.Background()
	f := newFakeNeon(t)
	f.branch("br-first", "af-gv-first-version", "br-main", "first")
	f.annotate("br-first", neon.AnnVersion, "first_version")
	p := f.provider()
	first, err := p.Branch(ctx, "first_version", "e")
	require.NoError(t, err)
	before, err := p.ConnString(ctx, first, provider.ConnDirect)
	require.NoError(t, err)
	f.mu.Lock()
	f.branch("br-next", "af-gv-next", "br-main", "next")
	f.annotate(first.ProviderRef, neon.AnnFrom, "stale")
	f.order = []string{"br-main", "br-next", "br-first", first.ProviderRef}
	f.mu.Unlock()
	after, err := p.ConnString(ctx, first, provider.ConnDirect)
	require.NoError(t, err)
	require.True(t, before.Equal(after))
	for _, requested := range []string{"next", "missing"} {
		again, err := p.Branch(ctx, requested, "e")
		require.NoError(t, err)
		require.Equal(t, first.ProviderRef, again.ProviderRef)
		require.Equal(t, "first_version", again.From)
		conn, err := p.ConnString(ctx, again, provider.ConnDirect)
		require.NoError(t, err)
		require.True(t, before.Equal(conn))
	}
	require.Len(t, f.resets, 1)
	fresh, err := p.Branch(ctx, "next", "new")
	require.NoError(t, err)
	require.Equal(t, "br-next", f.all[fresh.ProviderRef].parent)
}

func TestRunningCopyNeedsPublishedParent(t *testing.T) {
	for _, kind := range []string{"removed", "candidate", "production", "environment", "empty", "root", "unknown", "changed"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			f := newFakeNeon(t)
			f.branch("br-first", "af-gv-first", "br-main", "first")
			f.branch("br-next", "af-gv-next", "br-main", "next")
			p := f.provider()
			b, err := p.Branch(ctx, "first", "e")
			require.NoError(t, err)
			f.mu.Lock()
			switch kind {
			case "unknown":
				f.all[b.ProviderRef].parent = ""
			case "changed":
				f.readParent = "br-main"
			case "empty":
				f.all["br-first"].name = "af-gv-"
			case "root":
				f.all["br-first"].parent = ""
			case "removed":
				delete(f.all, "br-first")
			case "candidate":
				f.all["br-first"].name = "af-cand-first"
			case "production":
				f.all[b.ProviderRef].parent = "br-main"
			case "environment":
				f.all["br-first"].name = "af-env-other"
			}
			f.mu.Unlock()
			if kind != "changed" {
				b.From = ""
				_, err = p.ConnString(ctx, b, provider.ConnDirect)
				require.ErrorContains(t, err, "af down and then af up")
			}
			bad, err := p.Branch(ctx, "next", "e")
			require.ErrorContains(t, err, "af down and then af up")
			require.Empty(t, bad.ProviderRef)
			require.Len(t, f.resets, 1)
		})
	}
}

func TestRootIsNotAGolden(t *testing.T) {
	f := newFakeNeon(t)
	f.all["br-main"].name = "af-gv-g"
	p := f.provider()
	_, err := p.Branch(t.Context(), "g", "e")
	require.Error(t, err)
	require.Empty(t, f.created)
	goldens, err := p.ListGoldens(t.Context())
	require.NoError(t, err)
	require.Empty(t, goldens)
	require.NoError(t, p.DestroyGolden(t.Context(), "g"))
	require.Empty(t, f.deleted)
	f.all["br-main"].name = "af-cand-old"
	neon.SweepCandidates(t.Context(), p)
	require.Empty(t, f.deleted)
}

func TestStaleProductionURI(t *testing.T) {
	f := newFakeNeon(t)
	f.branch("br-gold", "af-gv-g", "br-main", "golden")
	f.branch("br-env", "af-env-e", "br-gold", productionPassword)
	f.staleRoot = true
	_, err := f.password(f.provider(), "br-env")
	require.Error(t, err)
}

// Every call, with a refusal, an answer that is not JSON, one of the wrong
// shape and a redirect to an address of the server's choice.
func TestVendorFailureIsPrivate(t *testing.T) {
	for kind, answer := range map[string]func(http.ResponseWriter){
		"500": func(w http.ResponseWriter) {
			w.WriteHeader(500)
			writeJSON(w, map[string]string{"code": "private-marker", "message": "private-marker"})
		},
		"HTTP 200: the answer could not be read": func(w http.ResponseWriter) { _, _ = w.Write([]byte("private-marker")) },
		"HTTP 200":                               func(w http.ResponseWriter) { writeJSON(w, "private-marker") },
		"the request got no answer that could be read": func(w http.ResponseWriter) {
			w.Header().Set("Location", "private-marker://x")
			w.WriteHeader(http.StatusFound)
		},
	} {
		t.Run(kind, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answer(w) }))
			defer srv.Close()
			c, ctx := testClient(srv.URL), t.Context()
			for call, err := range map[string]error{
				"list":      second(c.ListBranches(ctx)),
				"get":       second(c.GetBranch(ctx, "b")),
				"default":   second(c.DefaultBranch(ctx)),
				"delete":    c.DeleteBranch(ctx, "b"),
				"restore":   c.RestoreBranch(ctx, "b", "g"),
				"endpoints": second(c.ListEndpoints(ctx)),
				"address":   second(c.ConnectionURI(ctx, "b", "d", "r", false)),
				"reset":     c.ResetPassword(ctx, "b", "r"),
				"databases": second(c.ListDatabases(ctx, "b")),
				"roles":     second(c.ListRoles(ctx, "b")),
			} {
				require.ErrorContains(t, err, kind, call)
				require.NotContains(t, err.Error(), "private-marker", call)
			}
			_, _, err := c.CreateBranch(ctx, neon.CreateBranchRequest{})
			require.ErrorContains(t, err, kind)
			require.NotContains(t, err.Error(), "private-marker")
		})
	}
}

func second[T any](_ T, err error) error { return err }

// An answer that cannot be read will not become readable, so it is asked for
// once. A server that failed is asked again.
func TestAnUnreadableAnswerIsNotAskedForAgain(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	_, err := testClient(srv.URL).ListBranches(t.Context())
	require.Error(t, err)
	require.Equal(t, 1, asked)
}

func TestAnEditedVersionIsNotShown(t *testing.T) {
	const link = "g` [click](https://example.org)"
	f := newFakeNeon(t)
	f.branch("br-first", "af-gv-first-version", "br-main", "first")
	f.annotate("br-first", neon.AnnVersion, "first_version")
	f.branch("br-odd", "af-gv-"+link, "br-main", "odd")
	p := f.provider()
	_, err := p.Branch(t.Context(), "first_version", "e")
	require.NoError(t, err)
	f.annotate("br-first", neon.AnnVersion, link)
	b, err := p.Branch(t.Context(), "next", "e")
	require.ErrorContains(t, err, "could not read which golden")
	require.NotContains(t, err.Error(), "click")
	require.Empty(t, b.ProviderRef)
	goldens, err := p.ListGoldens(t.Context())
	require.NoError(t, err)
	require.Len(t, goldens, 1)
	require.Equal(t, "first-version", goldens[0].ID)
}

func TestLoginErrorsNameNoBranch(t *testing.T) {
	for name, fault := range map[string]func(*fakeNeon){
		"no such copy":    func(f *fakeNeon) { f.createAnswers = "br-lost" },
		"another branch":  func(f *fakeNeon) { f.createAnswers = "br-main" },
		"wrong parent":    func(f *fakeNeon) { f.readParent = "br-other" },
		"refused reset":   func(f *fakeNeon) { f.resetFails = true },
		"no reset":        func(f *fakeNeon) { f.resetIsANoop = true },
		"no password":     func(f *fakeNeon) { f.all["br-main"].password, f.all["br-gold"].password = "", "" },
		"no address":      func(f *fakeNeon) { f.noURI = true },
		"hidden password": func(f *fakeNeon) { f.hidesPassword = true },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeNeon(t)
			f.branch("br-gold", "af-gv-g", "br-main", "golden")
			fault(f)
			_, err := f.provider().RefreshGolden(t.Context(), provider.GoldenSpec{Version: 17, RulesHash: "abcd1234"})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "br-")
			_, err = f.provider().Branch(t.Context(), "g", "e")
			require.Error(t, err)
			require.NotContains(t, err.Error(), "br-")
		})
	}
	for name, fault := range map[string]func(*fakeNeon){
		"unknown":        func(f *fakeNeon) { delete(f.all, "br-env") },
		"other name":     func(f *fakeNeon) { f.all["br-env"].name = "af-env-other" },
		"other golden":   func(f *fakeNeon) { f.all["br-env"].parent = "br-main" },
		"no ancestor":    func(f *fakeNeon) { f.all["br-gold"].parent = "br-lost" },
		"no root login":  func(f *fakeNeon) { f.defaultRoles = []string{"neondb_owner"} },
		"root password":  func(f *fakeNeon) { f.all["br-main"].password = "" },
		"no login":       func(f *fakeNeon) { f.directURI = "postgresql://br-env.example.test/neondb" },
		"not an address": func(f *fakeNeon) { f.directURI = "postgresql://%zz" },
		"no address":     func(f *fakeNeon) { f.all["br-env"].password = "" },
		"other host":     func(f *fakeNeon) { f.directURI = "postgresql://neondb_owner:distinct@other.example.test/neondb" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeNeon(t)
			f.branch("br-gold", "af-gv-g", "br-main", "golden")
			f.branch("br-env", "af-env-e", "br-gold", "distinct")
			f.all["br-env"].confirmed = "distinct"
			fault(f)
			_, err := f.provider().ConnString(t.Context(), provider.Branch{EnvID: "e", ProviderRef: "br-env"}, provider.ConnDirect)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "br-")
		})
	}
}
