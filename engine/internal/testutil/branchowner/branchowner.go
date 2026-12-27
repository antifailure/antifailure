// Package branchowner checks that a built in datastore gives a branch only to the
// checkout that made it, against a real server.
package branchowner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Store is a datastore that keeps the owner in the branch's own record.
type Store interface {
	provider.Datastore
	CheckBranch(ctx context.Context, envID string) (bool, error)
}

// Engine is what the check needs from one engine.
type Engine struct {
	// Server is the address of the admin, without encryption, because the check
	// reads the statements on their way to the server.
	Server secrets.Value
	// Open returns a new provider that works for an owner through an address.
	Open func(owner *dockerutil.Owner, address secrets.Value) Store
	// Admin runs a statement as the admin.
	Admin func(statement string)
	// Table is the statement that makes a table, and Has reports whether it is there.
	Table func(database, table string) string
	Has   func(database, table string) bool
	// Run runs a statement as the application of a branch.
	Run func(branch secrets.Value, statement string) error
	// Tamper are statements that an application must not be able to run, because
	// they read or change the record of a database. %s is the name of its own.
	Tamper []string
	// The start of the statement that Branch and Destroy send right after they
	// asked for the owner, and that Branch sends before it makes the database and
	// before it makes the first table in it. LetIn is the last one that Branch
	// sends before it makes the user and reads the record again, in either order.
	Listing, BeforeDrop, BeforeCreate, BeforeFill, LetIn string
	// LetInNew says which statement with LetIn that is for a new branch.
	LetInNew int
}

// Run checks one engine.
func Run(t *testing.T, e Engine) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	run := fmt.Sprintf("owner-%d-", time.Now().UnixNano())
	folders := map[string]string{"here": "/work/here"}
	owner := func(hash string) *dockerutil.Owner {
		return &dockerutil.Owner{Hash: hash, Folder: func(h string) string { return folders[h] }}
	}
	here, stranger, older := e.Open(owner("here"), e.Server), e.Open(owner("stranger"), e.Server), e.Open(nil, e.Server)

	golden, err := here.RefreshGolden(ctx, provider.GoldenSpec{RulesHash: "r", Provenance: run,
		Mask: func(_ context.Context, candidate secrets.Value) error {
			e.Admin(e.Table(databaseOf(candidate), "seed"))
			return nil
		},
		Verify: func(context.Context, secrets.Value) (string, error) { return "made up", nil }})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, older.DestroyGolden(context.Background(), golden.ID)) })

	branch := func(t *testing.T, by Store, env string) string {
		t.Helper()
		there, err := by.CheckBranch(ctx, run+env)
		require.NoError(t, err)
		b, err := by.Branch(ctx, golden.ID, run+env)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, older.Destroy(context.Background(), b)) })
		again, err := by.Branch(ctx, golden.ID, run+env)
		require.NoError(t, err)
		require.Equal(t, !there, b.New, "only a branch that was not there is new")
		require.False(t, again.New, "it was only found")
		return b.ProviderRef
	}
	write := func(database string) { e.Admin(e.Table(database, "written")) }
	written := func(database string) bool { return e.Has(database, "written") }
	// whole proves that a branch is its owner's, has its tables, and lets its application in.
	whole := func(t *testing.T, by Store, env string) {
		t.Helper()
		there, err := by.CheckBranch(ctx, run+env)
		require.NoError(t, err)
		require.True(t, there)
		b := provider.Branch{EnvID: run + env}
		url, err := by.ConnString(ctx, b)
		require.NoError(t, err)
		require.True(t, e.Has(databaseOf(url), "seed"))
		require.NoError(t, e.Run(url, "SELECT 1"), "the user of the branch is gone")
	}
	// refused proves that by cannot use the branch, and cannot remove it with ctx.
	refused := func(t *testing.T, ctx context.Context, by Store, env string, code aferrors.Code) {
		t.Helper()
		_, err := by.Branch(context.Background(), golden.ID, run+env)
		require.Error(t, err)
		require.ErrorIs(t, by.Destroy(ctx, provider.Branch{EnvID: run + env}), aferrors.Coded(code))
		there, err := by.CheckBranch(ctx, run+env)
		require.True(t, there)
		require.ErrorIs(t, err, aferrors.Coded(code))
	}

	t.Run("the same checkout", func(t *testing.T) {
		there, err := here.CheckBranch(ctx, run+"same")
		require.NoError(t, err)
		require.False(t, there)
		write(branch(t, here, "same"))
		// A later CI job is another process in another clone, with the same owner.
		later := e.Open(owner("here"), e.Server)
		require.True(t, written(branch(t, later, "same")), "a second start keeps its own rows")
		require.NoError(t, later.Destroy(ctx, provider.Branch{EnvID: run + "same"}))
		there, err = here.CheckBranch(ctx, run+"same")
		require.NoError(t, err)
		require.False(t, there)
		require.NoError(t, later.Destroy(ctx, provider.Branch{EnvID: run + "same"}), "twice is no error")
	})
	t.Run("a stranger", func(t *testing.T) {
		database := branch(t, here, "stranger")
		write(database)
		_, err := stranger.Branch(ctx, golden.ID, run+"stranger")
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN057))
		require.Contains(t, err.Error(), "/work/here")
		refused(t, ctx, stranger, "stranger", aferrors.AFRUN057)
		refused(t, dockerutil.TakeOver(ctx), stranger, "stranger", aferrors.AFRUN057)

		delete(folders, "here")
		defer func() { folders["here"] = "/work/here" }()
		_, err = stranger.Branch(ctx, golden.ID, run+"stranger")
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
		refused(t, ctx, stranger, "stranger", aferrors.AFRUN058)
		require.True(t, written(database), "a refusal changes nothing")

		require.NoError(t, stranger.Destroy(dockerutil.TakeOver(ctx), provider.Branch{EnvID: run + "stranger"}))
		require.False(t, written(branch(t, stranger, "stranger")), "the new branch has none of the old rows")
		require.ErrorIs(t, here.Destroy(ctx, provider.Branch{EnvID: run + "stranger"}), aferrors.Coded(aferrors.AFRUN058),
			"the new branch is the stranger's")
	})
	t.Run("a sweep of the whole machine", func(t *testing.T) {
		branch(t, here, "sweep")
		require.NoError(t, stranger.Destroy(dockerutil.AnyOwner(ctx), provider.Branch{EnvID: run + "sweep"}))
		there, err := here.CheckBranch(ctx, run+"sweep")
		require.NoError(t, err)
		require.False(t, there)
	})
	t.Run("an older af", func(t *testing.T) {
		write(branch(t, older, "older"))
		_, err := here.Branch(ctx, golden.ID, run+"older")
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
		require.Contains(t, err.Error(), "older af")
		refused(t, ctx, here, "older", aferrors.AFRUN058)
		require.NoError(t, here.Destroy(dockerutil.TakeOver(ctx), provider.Branch{EnvID: run + "older"}))
		require.False(t, written(branch(t, here, "older")))
	})
	t.Run("a database without a record", func(t *testing.T) {
		b, err := here.Branch(ctx, golden.ID, run+"bare")
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, older.Destroy(context.Background(), b)) })
		require.NoError(t, here.Destroy(ctx, b))
		e.Admin("CREATE DATABASE " + b.ProviderRef)
		_, err = here.Branch(ctx, golden.ID, run+"bare")
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
		refused(t, ctx, here, "bare", aferrors.AFRUN058)
		require.NoError(t, here.Destroy(dockerutil.TakeOver(ctx), b))
	})
	t.Run("an application and the record", func(t *testing.T) {
		database := branch(t, here, "app")
		url, err := here.ConnString(ctx, provider.Branch{EnvID: run + "app"})
		require.NoError(t, err)
		require.NoError(t, e.Run(url, "SELECT 1"))
		for _, statement := range e.Tamper {
			if strings.Contains(statement, "%s") {
				statement = fmt.Sprintf(statement, database)
			}
			require.Error(t, e.Run(url, statement), statement)
		}
		whole(t, here, "app")
	})

	// between is the first checkout, and does something right before it sends the
	// first statement that contains text.
	betweenNth := func(t *testing.T, text string, nth int, do func()) Store {
		done := false
		address := Before(t, e.Server, text, nth, func() { done = true; do() })
		t.Cleanup(func() { require.True(t, done, "no statement contains "+text+", so this proved nothing") })
		return e.Open(owner("here"), address)
	}
	between := func(t *testing.T, text string, do func()) Store { return betweenNth(t, text, 1, do) }
	replace := func(t *testing.T, env string) {
		require.NoError(t, older.Destroy(ctx, provider.Branch{EnvID: run + env}))
		branch(t, stranger, env)
	}
	t.Run("made between the question and the use", func(t *testing.T) {
		_, err := between(t, e.Listing, func() { branch(t, stranger, "use") }).Branch(ctx, golden.ID, run+"use")
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
		whole(t, stranger, "use")
	})
	t.Run("made between the question and the user", func(t *testing.T) {
		branch(t, here, "user")
		_, err := between(t, e.LetIn, func() { replace(t, "user") }).Branch(ctx, golden.ID, run+"user")
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
		whole(t, stranger, "user")
	})
	t.Run("made again by the same checkout before the user", func(t *testing.T) {
		branch(t, here, "again")
		_, err := between(t, e.LetIn, func() {
			require.NoError(t, older.Destroy(ctx, provider.Branch{EnvID: run + "again"}))
			branch(t, here, "again")
		}).Branch(ctx, golden.ID, run+"again")
		require.ErrorContains(t, err, "run the command again")
		whole(t, here, "again")
	})
	t.Run("removed before the user", func(t *testing.T) {
		branch(t, here, "removed")
		_, err := between(t, e.LetIn, func() {
			require.NoError(t, older.Destroy(ctx, provider.Branch{EnvID: run + "removed"}))
		}).Branch(ctx, golden.ID, run+"removed")
		require.ErrorContains(t, err, "run the command again")
	})
	t.Run("made between the fill and the user", func(t *testing.T) {
		_, err := betweenNth(t, e.LetIn, e.LetInNew, func() { replace(t, "new") }).Branch(ctx, golden.ID, run+"new")
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
		whole(t, stranger, "new")
	})
	t.Run("made between the question and the drop", func(t *testing.T) {
		branch(t, here, "drop")
		err := between(t, e.BeforeDrop, func() { replace(t, "drop") }).Destroy(ctx, provider.Branch{EnvID: run + "drop"})
		require.Error(t, err)
		whole(t, stranger, "drop")
	})
	t.Run("made while nothing was there to drop", func(t *testing.T) {
		_ = between(t, e.BeforeDrop, func() { branch(t, stranger, "none") }).Destroy(ctx, provider.Branch{EnvID: run + "none"})
		whole(t, stranger, "none")
	})
	t.Run("made between the question and the create", func(t *testing.T) {
		_, err := between(t, e.BeforeCreate, func() { branch(t, stranger, "create") }).Branch(ctx, golden.ID, run+"create")
		require.Error(t, err)
		whole(t, stranger, "create")
	})
	t.Run("made while the branch is filled", func(t *testing.T) {
		_, err := between(t, e.BeforeFill, func() { replace(t, "fill") }).Branch(ctx, golden.ID, run+"fill")
		require.Error(t, err)
		whole(t, stranger, "fill")
	})
	t.Run("a fill that fails leaves nothing", func(t *testing.T) {
		via := between(t, e.BeforeFill, func() {
			b, err := here.Branch(ctx, golden.ID, run+"half")
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, older.Destroy(context.Background(), b)) })
			e.Admin(e.Table(b.ProviderRef, "seed"))
		})
		_, err := via.Branch(ctx, golden.ID, run+"half")
		require.Error(t, err)
		there, err := here.CheckBranch(ctx, run+"half")
		require.NoError(t, err)
		require.False(t, there)
	})
	t.Run("two at the same time", func(t *testing.T) {
		for round := range 15 {
			env := fmt.Sprintf("%sboth-%d", run, round)
			t.Cleanup(func() {
				require.NoError(t, older.Destroy(context.Background(), provider.Branch{EnvID: env}))
			})
			stores, errs := []Store{here, stranger}, make([]error, 2)
			var wg sync.WaitGroup
			for i, s := range stores {
				wg.Go(func() { _, errs[i] = s.Branch(ctx, golden.ID, env) })
			}
			wg.Wait()
			won := 0
			if errs[0] != nil {
				won = 1
			}
			require.NoError(t, errs[won])
			require.Error(t, errs[1-won], "one name was given to two checkouts")
			there, err := stores[won].CheckBranch(ctx, env)
			require.NoError(t, err, "the branch does not name the checkout that made it")
			require.True(t, there)
		}
	})
}

func databaseOf(address secrets.Value) string {
	u, err := url.Parse(address.Reveal())
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Path, "/")
}

// Before is an address of the same server. The nth time that a client sends text
// through it, do runs first.
func Before(t *testing.T, server secrets.Value, text string, nth int, do func()) secrets.Value {
	u, err := url.Parse(server.Reveal())
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	var seen atomic.Int64
	target := u.Host
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			up, err := airgap.Dial("the branch owner check", "tcp", target, 10*time.Second)
			if err != nil {
				_ = client.Close()
				return
			}
			go func() { _, _ = io.Copy(client, up); _ = client.Close() }()
			go func() {
				defer func() { _ = up.Close() }()
				buf := make([]byte, 64<<10)
				for {
					n, err := client.Read(buf)
					if bytes.Contains(buf[:n], []byte(text)) && seen.Add(1) == int64(nth) {
						do()
					}
					if _, werr := up.Write(buf[:n]); err != nil || werr != nil {
						return
					}
				}
			}()
		}
	}()
	u.Host = listener.Addr().String()
	return secrets.New(u.String())
}
