package xata

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func passwordOf(t *testing.T, conn secrets.Value) string {
	t.Helper()
	u, err := url.Parse(conn.Reveal())
	require.True(t, err == nil)
	password, _ := u.User.Password()
	return password
}

func TestACopyOpensWithAPasswordNoBranchAboveItHas(t *testing.T) {
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	ctx := context.Background()
	root, err := p.parentBranch(ctx)
	require.NoError(t, err)
	gv, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "login001"})
	require.NoError(t, err)
	b, err := p.Branch(ctx, gv.ID, "env_login")
	require.NoError(t, err)

	seen := map[string]string{}
	for name, id := range map[string]string{"production": root.ID, "golden": gv.ProviderRef, "copy": b.ProviderRef} {
		conn, err := p.client.ConnectionString(ctx, id)
		require.NoError(t, err)
		require.True(t, pgcopy.Ping(ctx, conn) == nil, "%s does not open with the password it reports", name)
		if name != "production" {
			db, openErr := sql.Open("pgx", conn.Reveal())
			require.NoError(t, openErr)
			var privileged bool
			queryErr := db.QueryRow("SELECT rolsuper FROM pg_roles WHERE rolname=current_user").Scan(&privileged)
			_ = db.Close()
			require.NoError(t, queryErr)
			require.False(t, privileged)
		}
		password := passwordOf(t, conn)
		require.Empty(t, seen[password], "%s and %s open with one password", name, seen[password])
		seen[password] = name
	}
	require.True(t, passwordOf(t, secrets.New(admin)) == passwordOf(t, mustConn(t, p, root.ID)), "production's password was changed")
	for _, path := range f.PathsSeen() {
		require.False(t, strings.HasPrefix(path, "POST ") && strings.Contains(path, root.ID), "a write was sent to production: %s", path)
	}
}

func mustConn(t *testing.T, p *Provider, id string) secrets.Value {
	t.Helper()
	conn, err := p.client.ConnectionString(context.Background(), id)
	require.NoError(t, err)
	return conn
}

func TestAKeyThatMayNotRotateIsToldWhichScopeIsMissing(t *testing.T) {
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	f.FailOnce(http.MethodPost, "/credentials/rotate", http.StatusForbidden, "missing scope")
	_, err := p.RefreshGolden(context.Background(), provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "login002"})
	require.ErrorContains(t, err, "credentials:write")
	branches, err := p.client.ListBranches(context.Background())
	require.NoError(t, err)
	require.Len(t, branches, 1, "the candidate that opens with production's password was left behind")
}

func TestOnlyACopyThisProviderMadeIsGivenAPassword(t *testing.T) {
	f := newFakeXata(t, requirePostgres(t))
	p := providerOver(t, f)
	ctx := context.Background()
	root, err := p.parentBranch(ctx)
	require.NoError(t, err)
	require.ErrorContains(t, p.ownLogin(ctx, root.ID), "not a copy")
	p.discard(ctx, root.ID, root.Name, root.Parent())
	_, err = p.client.GetBranch(ctx, root.ID)
	require.NoError(t, err, "production was deleted as a failed candidate")
}

func TestNoAddressIsHandedOutForACopyThatOpensProduction(t *testing.T) {
	f := newFakeXata(t, requirePostgres(t))
	p := providerOver(t, f)
	ctx := context.Background()
	root, err := p.parentBranch(ctx)
	require.NoError(t, err)
	// As an earlier version made it: created, and nothing more.
	old, err := p.client.CreateBranch(ctx, CreateBranchRequest{Name: PrefixEnv + "old", ParentID: root.ID, Description: "gv"})
	require.NoError(t, err)
	b := provider.Branch{EnvID: "old", ProviderRef: old.ID}
	_, err = p.ConnString(ctx, b, provider.ConnDirect)
	require.ErrorContains(t, err, "af up")
	require.ErrorContains(t, err, "requested golden")
	for _, version := range []string{"gv", "g"} {
		if version == "g" {
			_, err = p.client.CreateBranch(ctx, CreateBranchRequest{Name: PrefixGolden + "g", ParentID: root.ID, Description: "g"})
			require.NoError(t, err)
		}
		bad, err := p.Branch(ctx, version, "old")
		require.Error(t, err)
		if version == "g" {
			require.ErrorContains(t, err, "wrong parent")
		}
		require.Empty(t, bad.ProviderRef)
	}
	for _, path := range f.PathsSeen() {
		require.False(t, strings.Contains(path, "/credentials/rotate"))
	}
}

func TestCopyCannotReuseGoldenLogin(t *testing.T) {
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	ctx := context.Background()
	gv, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "login003"})
	require.NoError(t, err)
	child, err := p.client.CreateBranch(ctx, CreateBranchRequest{Name: PrefixEnv + "old", ParentID: gv.ProviderRef, Description: gv.ID})
	require.NoError(t, err)
	_, err = p.ConnString(ctx, provider.Branch{EnvID: "old", ProviderRef: child.ID}, provider.ConnDirect)
	require.Error(t, err)
	repaired, err := p.Branch(ctx, gv.ID, "old")
	require.NoError(t, err)
	_, err = p.ConnString(ctx, repaired, provider.ConnDirect)
	require.NoError(t, err)
}

func TestEnvironmentCannotAskForGolden(t *testing.T) {
	admin := requirePostgres(t)
	p := providerOver(t, newFakeXata(t, admin))
	ctx := context.Background()
	gv, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "login004"})
	require.NoError(t, err)
	_, err = p.ConnString(ctx, provider.Branch{EnvID: "old", ProviderRef: gv.ProviderRef}, provider.ConnDirect)
	require.Error(t, err)
}

func TestAddressBelongsToCopy(t *testing.T) {
	for _, tc := range []struct{ name, login, target, version string }{
		{"valid", "owner:distinct", "copy.example/db", "g"},
		{"host", "owner:distinct", "other.example/db", "g"},
		{"port", "owner:distinct", "copy.example:9999/db", "g"},
		{"database", "owner:distinct", "copy.example/wrong", "g"},
		{"override", "owner:distinct", "copy.example/db?host=other.example", "g"},
		{"role", "other:distinct", "copy.example/db", "g"},
		{"password", "owner:wrong", "copy.example/db", "g"},
		{"golden", "owner:distinct", "copy.example/db", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, gold := "root", "gold"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var out any = listBranchesEnvelope{Branches: []Branch{{ID: root, Name: "main"}, {ID: gold, Name: PrefixGolden + "g", ParentID: &root}, {ID: "copy", Name: PrefixEnv + "e", ParentID: &gold}}}
				if strings.HasSuffix(r.URL.Path, "/credentials") {
					out = Credentials{Password: "ancestor"}
					if strings.HasSuffix(r.URL.Path, "/copy/credentials") {
						out = Credentials{Username: "owner", Password: "distinct", Hostname: "copy.example", Port: 5432, DBName: "db", ConnectionString: "postgres://" + tc.login + "@" + tc.target}
					}
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			p := &Provider{proof: fixtureLogin, client: &Client{BaseURL: srv.URL, OrgID: "o", ProjectID: "p", Key: secrets.New("fake")}}
			_, err := p.ConnString(context.Background(), provider.Branch{EnvID: "e", From: tc.version, ProviderRef: "copy"}, provider.ConnDirect)
			if tc.name == "valid" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestRunningCopySurvivesRefresh(t *testing.T) {
	ctx := context.Background()
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	spec := provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "refresh1"}
	first, err := p.RefreshGolden(ctx, spec)
	require.NoError(t, err)
	b, err := p.Branch(ctx, first.ID, "e")
	require.NoError(t, err)
	before, err := p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	spec.RulesHash = "refresh2"
	next, err := p.RefreshGolden(ctx, spec)
	require.NoError(t, err)
	after, err := p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	require.True(t, before.Equal(after))
	require.True(t, pgcopy.Ping(ctx, after) == nil)
	for _, requested := range []string{next.ID, "missing"} {
		// The provider's own text about the golden never becomes its version.
		f.Describe(first.ProviderRef, map[string]string{"missing": "`g` [click](https://example.org)"}[requested])
		again, err := p.Branch(ctx, requested, "e")
		require.NoError(t, err)
		require.Equal(t, b.ProviderRef, again.ProviderRef)
		require.Equal(t, first.ID, again.From)
		conn, err := p.ConnString(ctx, again, provider.ConnDirect)
		require.NoError(t, err)
		require.True(t, before.Equal(conn))
	}
	fresh, err := p.Branch(ctx, next.ID, "new")
	require.NoError(t, err)
	actual, err := p.client.GetBranch(ctx, fresh.ProviderRef)
	require.NoError(t, err)
	require.Equal(t, next.ProviderRef, actual.Parent())
}

func TestRunningCopyParent(t *testing.T) {
	for _, kind := range []string{"removed", "candidate", "production", "environment", "unreadable", "empty", "root", "unknown", "changed"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			root, parent := "root", "old"
			old := Branch{ID: "old", Name: "af-gv-first-version", Description: "first_version", ParentID: &root}
			switch kind {
			case "unknown":
				parent = ""
			case "empty":
				old.Name = PrefixGolden
			case "root":
				old.ParentID = nil
			case "candidate":
				old.Name = "af-cand-first-version"
			case "production":
				parent = root
			case "environment":
				old.Name = "af-env-other"
			}
			child := Branch{ID: "copy", Name: "af-env-e", Description: "stale", ParentID: &parent}
			branches := []Branch{{ID: root, Name: "main"}, child, {ID: "new", Name: "af-gv-next", ParentID: &root}}
			if kind != "removed" {
				branches = append(branches, old)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("unexpected write")
					w.WriteHeader(400)
					return
				}
				var out any = listBranchesEnvelope{Branches: branches}
				if strings.HasSuffix(r.URL.Path, "/copy") {
					reply := child
					if kind == "changed" {
						reply.ParentID = &root
					}
					out = reply
				}
				if strings.HasSuffix(r.URL.Path, "/credentials") {
					out = Credentials{Password: "ancestor"}
					if strings.HasSuffix(r.URL.Path, "/copy/credentials") {
						out = Credentials{Username: "owner", Password: "distinct", Hostname: "copy.example", Port: 5432, DBName: "db", ConnectionString: "postgres://owner:distinct@copy.example/db"}
					}
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			p := &Provider{proof: fixtureLogin, client: &Client{BaseURL: srv.URL, OrgID: "o", ProjectID: "p", Key: secrets.New("fake")}}
			b, err := p.Branch(ctx, "next", "e")
			require.ErrorContains(t, err, "af down and then af up")
			require.Empty(t, b.ProviderRef)
			if kind == "unreadable" {
				require.ErrorContains(t, err, "could not read which golden")
				_, err = p.ConnString(ctx, provider.Branch{ProviderRef: "copy", EnvID: "e", From: "first_version"}, provider.ConnDirect)
				require.NoError(t, err)
				return
			}
			if kind == "changed" {
				return
			}
			_, err = p.ConnString(ctx, provider.Branch{ProviderRef: "copy", EnvID: "e"}, provider.ConnDirect)
			require.ErrorContains(t, err, "af down and then af up")
		})
	}
}

func TestRootIsNotAGolden(t *testing.T) {
	f := newFakeXata(t, requirePostgres(t))
	p := providerOver(t, f)
	root, err := p.parentBranch(t.Context())
	require.NoError(t, err)
	require.NoError(t, p.client.RenameBranch(t.Context(), root.ID, "af-gv-g"))
	_, err = p.Branch(t.Context(), "g", "e")
	require.Error(t, err)
	for _, path := range f.PathsSeen() {
		require.False(t, strings.HasPrefix(path, "POST "))
	}
	goldens, err := p.ListGoldens(t.Context())
	require.NoError(t, err)
	require.Empty(t, goldens)
	require.NoError(t, p.DestroyGolden(t.Context(), "g"))
	require.NoError(t, p.client.RenameBranch(t.Context(), root.ID, PrefixCandidate+"old"))
	p.clock = clock.NewFake(root.CreatedAt.Add(2 * candidateMaxAge))
	p.sweepCandidates(t.Context())
	for _, path := range f.PathsSeen() {
		require.False(t, strings.HasPrefix(path, "DELETE "))
	}
}

func TestEveryVendorFailureIsPrivate(t *testing.T) {
	for kind, answer := range map[string]func(http.ResponseWriter){
		"500": func(w http.ResponseWriter) {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"code":"private-marker","message":"private-marker","detail":"private-marker","hint":"private-marker"}`))
		},
		"HTTP 200: the answer could not be read": func(w http.ResponseWriter) { _, _ = w.Write([]byte(`"private-marker"`)) },
		"the request got no answer that could be read": func(w http.ResponseWriter) {
			w.Header().Set("Location", "private-marker://x")
			w.WriteHeader(http.StatusFound)
		},
	} {
		t.Run(kind, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answer(w) }))
			defer srv.Close()
			c, ctx := &Client{BaseURL: srv.URL, OrgID: "o", ProjectID: "p", Key: secrets.New("fake")}, t.Context()
			errs := map[string]error{
				"list":        second(c.ListBranches(ctx)),
				"get":         second(c.GetBranch(ctx, "b")),
				"wait":        second(c.AwaitReady(ctx, "b")),
				"create":      second(c.CreateBranch(ctx, CreateBranchRequest{})),
				"credentials": second(c.Credentials(ctx, "b")),
				"address":     second(c.ConnectionString(ctx, "b")),
				"rotate":      c.RotateCredentials(ctx, "b", Credentials{}),
			}
			// These two do not read a successful answer.
			if !strings.HasPrefix(kind, "HTTP 200") {
				errs["rename"], errs["delete"] = c.RenameBranch(ctx, "b", "n"), c.DeleteBranch(ctx, "b")
			}
			for call, err := range errs {
				require.ErrorContains(t, err, kind, call)
				require.NotContains(t, err.Error(), "private-marker", call)
			}
		})
	}
}

func second[T any](_ T, err error) error { return err }

func TestVendorFailureIsPrivate(t *testing.T) {
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	f.FailOnce(http.MethodPost, "/credentials/rotate", 500, "private-marker")
	_, err := p.RefreshGolden(t.Context(), provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "private1"})
	require.ErrorContains(t, err, "500")
	require.NotContains(t, err.Error(), "private-marker")
}

// The URL shape tests have only an HTTP server. The tests backed by
// PostgreSQL above use the real proof query.
func fixtureLogin(context.Context, secrets.Value, string, secrets.Value, bool) (bool, error) {
	return true, nil
}

func TestCopyLoginReceipt(t *testing.T) {
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	ctx := t.Context()
	gv, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "receipt1"})
	require.NoError(t, err)
	b, err := p.Branch(ctx, gv.ID, "receipt")
	require.NoError(t, err)
	uri, err := providerOver(t, f).ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	ok, err := pgcopy.LoginProof(ctx, p.client.Key, "xata/other", uri, false)
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = pgcopy.LoginProof(ctx, secrets.New("other"), "xata/"+b.ProviderRef, uri, false)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, pgcopy.Exec(ctx, uri, "UPDATE _antifailure.copy_login SET receipt='bad'"))
	_, err = p.ConnString(ctx, b, provider.ConnDirect)
	require.ErrorContains(t, err, "af down")

	// A receipt that is gone, after an interrupted save or an application that
	// emptied its tables, is repaired by the next af up.
	require.NoError(t, pgcopy.Exec(ctx, uri, "DELETE FROM _antifailure.copy_login"))
	_, err = p.ConnString(ctx, b, provider.ConnDirect)
	require.ErrorIs(t, err, errNoProof)
	b, err = p.Branch(ctx, gv.ID, "receipt")
	require.NoError(t, err)
	repaired, err := p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	require.False(t, uri.Equal(repaired))
}

func TestPublishedDumpExcludesLoginReceipt(t *testing.T) {
	admin := requirePostgres(t)
	p := providerOver(t, newFakeXata(t, admin))
	ctx := t.Context()
	gv, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "receipt2"})
	require.NoError(t, err)
	b, err := p.Branch(ctx, gv.ID, "dump")
	require.NoError(t, err)
	uri, err := p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	var dump bytes.Buffer
	require.NoError(t, pgcopy.DumpTo(ctx, uri, &dump))
	cmd := exec.CommandContext(ctx, "pg_restore", "-l")
	cmd.Stdin = &dump
	toc, err := cmd.Output()
	require.NoError(t, err)
	require.Contains(t, string(toc), "conformance_users")
	require.NotContains(t, string(toc), "copy_login")
}

// Xata answers a rotation before it is done. One that never happens must not
// leave the copy with its parent's password and a receipt that says otherwise.
func TestARotationThatDidNotHappenIsAFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"username": "u", "password": "inherited"})
	}))
	defer srv.Close()
	p := &Provider{proof: fixtureLogin, client: &Client{BaseURL: srv.URL, OrgID: "o", ProjectID: "p", Key: secrets.New("fake"),
		PollInterval: time.Millisecond, PollTimeout: 5 * time.Millisecond}}
	require.ErrorContains(t, p.rotateLogin(t.Context(), "b", false), "still had its old password")
}

func TestAnEditedVersionIsNotShown(t *testing.T) {
	const link = "g` [click](https://example.org)"
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	gv, err := p.RefreshGolden(t.Context(), provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "edited01"})
	require.NoError(t, err)
	_, err = p.Branch(t.Context(), gv.ID, "e")
	require.NoError(t, err)
	require.NoError(t, pgcopy.Exec(t.Context(), mustConn(t, p, gv.ProviderRef), "UPDATE _antifailure.golden SET version = '"+link+"'"))
	b, err := p.Branch(t.Context(), "next", "e")
	require.ErrorContains(t, err, "could not read which golden")
	require.NotContains(t, err.Error(), "click")
	require.Empty(t, b.ProviderRef)
	goldens, err := p.ListGoldens(t.Context())
	require.NoError(t, err)
	require.Len(t, goldens, 1)
	require.Equal(t, branchSafe(gv.ID), goldens[0].ID)
	require.NoError(t, p.client.RenameBranch(t.Context(), gv.ProviderRef, PrefixGolden+link))
	goldens, err = p.ListGoldens(t.Context())
	require.NoError(t, err)
	require.Empty(t, goldens)
}

func TestLoginErrorsNameNoBranch(t *testing.T) {
	const id = "private-marker"
	root, other := "root", "other"
	good := Credentials{Username: "u", Password: "p", Hostname: "h", Port: 5432, DBName: "d", ConnectionString: "postgres://u:p@h/d"}
	for name, fault := range map[string]func(*Branch, *Credentials){
		"unreadable":    func(b *Branch, _ *Credentials) { b.ID = "" },
		"another name":  func(b *Branch, _ *Credentials) { b.Name = "main" },
		"wrong parent":  func(b *Branch, _ *Credentials) { b.ParentID = &other },
		"not ready":     func(b *Branch, _ *Credentials) { b.Status.Lifecycle.State = "creating" },
		"no password":   func(_ *Branch, c *Credentials) { c.Password = "" },
		"no address":    func(_ *Branch, c *Credentials) { c.ConnectionString = "" },
		"two passwords": func(_ *Branch, c *Credentials) { c.Password = "q" },
		"never rotated": func(*Branch, *Credentials) {},
	} {
		t.Run(name, func(t *testing.T) {
			b, creds := Branch{ID: id, Name: PrefixEnv + "e", ParentID: &root}, good
			fault(&b, &creds)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var out any = listBranchesEnvelope{Branches: []Branch{{ID: root, Name: "main"}, b}}
				if strings.HasSuffix(r.URL.Path, "/"+id) {
					if out = b; b.ID == "" {
						w.WriteHeader(http.StatusNotFound)
					}
				} else if strings.Contains(r.URL.Path, "/credentials") {
					out = creds
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			p := &Provider{proof: fixtureLogin, client: &Client{BaseURL: srv.URL, OrgID: "o", ProjectID: "p", Key: secrets.New("fake"),
				PollInterval: time.Millisecond, PollTimeout: 5 * time.Millisecond}}
			ctx, failed := t.Context(), 0
			for _, err := range []error{
				p.checkCopy(ctx, id, PrefixEnv+"e", root),
				p.ownLogin(ctx, id),
				p.rotateLogin(ctx, id, false),
				second(p.client.ConnectionString(ctx, id)),
				second(p.checkedURI(ctx, id, "", "")),
				second(p.checkedURI(ctx, id, PrefixEnv+"e", "g")),
			} {
				if err != nil {
					failed++
					require.NotContains(t, err.Error(), id)
				}
			}
			require.NotZero(t, failed)
		})
	}
}
