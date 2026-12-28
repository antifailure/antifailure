package env

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// committedStore is a project whose repository holds a store with one record.
func committedStore(t *testing.T, envID string) *Orchestrator {
	t.Helper()
	ctx, root := context.Background(), t.TempDir()
	db, err := state.Open(ctx, filepath.Join(root, StateDir))
	require.NoError(t, err)
	_, err = journal.New(db, clock.New(), nil).Intent(ctx, envID, "local", journal.KindVolume, "u17-of-another", nil)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	for _, a := range [][]string{{"init", "-q"}, {"add", "-Af"}} {
		out, err := exec.Command("git", append([]string{"-C", root}, a...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	return &Orchestrator{envID: envID, progress: func(string) {}, opts: Options{Root: root, Clock: clock.New(),
		Redactor: redact.New(), Manifest: &schema.Manifest{Name: "shop"}, Getenv: func(string) string { return "" }}}
}

func TestARefusedStoreIsNotReadByAnyCommandButRemovalGoesOn(t *testing.T) {
	ctx := context.Background()
	o := committedStore(t, "shop-main-abc123")
	for _, command := range []string{"af up", "af insights", "af env reap"} {
		_, err := o.openLocking(ctx, command, o.envID)
		var coded *aferrors.Error
		require.ErrorAs(t, err, &coded, command)
		require.Equal(t, aferrors.AFRUN056, coded.Entry.Code)
	}
	for _, open := range []func(context.Context) (*session, error){o.openReading, o.openForKey} {
		_, err := open(ctx)
		require.ErrorContains(t, err, "AF-RUN-056")
	}
	locks, err := filepath.Glob(filepath.Join(o.opts.Root, StateDir, "*.lock"))
	require.NoError(t, err)
	require.Empty(t, locks, "nothing is written into a refused folder")

	if _, err := dockerutil.Client(); err != nil {
		t.Skip("the session needs a Docker client: " + err.Error())
	}
	s, err := o.open(ctx, removalCommand)
	require.NoError(t, err, "what is up still has to come down")
	records, err := s.journal.Pending(ctx, "")
	require.NoError(t, err)
	require.Empty(t, records, "the removal does not read the refused log")
	require.Error(t, s.refused)
	temporary := s.temporary
	require.DirExists(t, temporary)

	td := &Teardown{EnvID: o.envID}
	o.sayWhatTheStoreWasNotAskedFor(s, td)
	require.Empty(t, td.Pending, "a local database is found by its name")
	s.close()
	require.NoDirExists(t, temporary)
	_, err = os.Stat(filepath.Join(o.opts.Root, StateDir, state.FileName))
	require.NoError(t, err, "the file is never deleted")
}

// Every environment on a machine carries the label that says af made it. A
// removal takes only what names its own environment.
func TestAReplayRemovesOnlyWhatNamesThisEnvironment(t *testing.T) {
	const mine = "shop-main-abc123"
	for name, tc := range map[string]struct {
		labels string
		gone   bool
	}{
		"its own":             {`{"dev.antifailure.managed":"true","dev.antifailure.env":"` + mine + `"}`, true},
		"another environment": {`{"dev.antifailure.managed":"true","dev.antifailure.env":"other-main-ffffff"}`, false},
		"no environment":      {`{"dev.antifailure.managed":"true"}`, false},
		"a stranger's":        {`{"dev.antifailure.env":"` + mine + `"}`, false},
	} {
		for _, kind := range []journal.Kind{journal.KindContainer, journal.KindNetwork, journal.KindVolume} {
			t.Run(name+"/"+string(kind), func(t *testing.T) {
				ctx, root := context.Background(), t.TempDir()
				o := &Orchestrator{opts: Options{Root: root, Clock: clock.New()}}
				// The checkout is right everywhere, so that only the environment decides.
				labels := strings.Replace(tc.labels, "{", `{"dev.antifailure.owner":"`+o.Owner().Hash+`",`, 1)
				var deleted atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodDelete {
						deleted.Add(1)
						w.WriteHeader(http.StatusNoContent)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"Id":"x","Name":"x","Labels":`+labels+`,"Config":{"Labels":`+labels+`}}`)
				}))
				defer srv.Close()
				cli, err := client.New(client.WithHost("tcp://"+srv.Listener.Addr().String()), client.WithAPIVersion("1.47"))
				require.NoError(t, err)
				defer func() { _ = cli.Close() }()

				db, err := state.Open(ctx, root)
				require.NoError(t, err)
				defer func() { _ = db.Close() }()
				j := journal.New(db, clock.New(), nil)
				_, err = j.Intent(ctx, mine, "local", kind, "x", nil)
				require.NoError(t, err)
				reg, err := o.deleters(&session{db: db}, cli, nil)
				require.NoError(t, err)

				result, err := j.Replay(ctx, mine, reg)
				require.NoError(t, err)
				require.Equal(t, tc.gone, deleted.Load() == 1)
				require.Equal(t, tc.gone, result.Clean())
				if !tc.gone {
					require.ErrorIs(t, result.Errors[0], dockerutil.ErrNotOurs)
				}
			})
		}
	}
}

// Each reader and writer of af's own files, with a file that is af's own and
// then with the same file as part of the repository.
func TestEveryConsumerOfOurStateRefusesTheRepositorys(t *testing.T) {
	ctx := context.Background()
	noEnv := func(string) string { return "" }
	cfg := model.Config{Provider: model.Provider{Name: "p"}, Fingerprint: "f"}
	nothing := errors.New("it answered nothing")
	record := func(root string) error { return model.WriteRecord(root, cfg, time.Unix(1, 0)) }
	generate := func(root string) error { return secrets.WriteGenerated(root, "MADE", "v") }
	cronKey := func(root string) error { _, err := cronInstallKey(root); return err }
	for name, tc := range map[string]struct {
		file      string
		make, use func(root string) error
		silent    bool
	}{
		"model record read": {"model-verified.json", record, func(root string) error {
			if model.ReadRecord(root, "f") == nil {
				return nothing
			}
			return nil
		}, true},
		"model record written": {"model-verified.json", record, record, false},
		"model record removed": {"model-verified.json", record, func(root string) error {
			if err := model.ForgetRecord(root); err != nil {
				return err
			}
			return record(root)
		}, false},
		"generated value looked up": {"generated.env", generate, func(root string) error {
			chain := secrets.LocalChain(root, noEnv, extension.NewRegistry(), nil)
			_, _, found, err := chain.Lookup(ctx, "MADE")
			if err != nil || found {
				return err
			}
			return errors.New(strings.Join(chain.Unavailable(ctx), " "))
		}, false},
		"generated names": {"generated.env", generate, func(root string) error {
			_, err := secrets.GeneratedNames(root)
			return err
		}, false},
		"generated value written": {"generated.env", generate, func(root string) error {
			return secrets.WriteGenerated(root, "MADE_"+strconv.FormatInt(time.Now().UnixNano(), 10), "v")
		}, false},
		"cron key": {"cron.key", cronKey, cronKey, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			git := func(args ...string) {
				out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
				require.NoError(t, err, string(out))
			}
			git("init", "-q")
			require.NoError(t, tc.make(root))
			require.NoError(t, tc.use(root), "its own file is used")
			file := filepath.Join(root, StateDir, tc.file)
			before, err := os.ReadFile(file)
			require.NoError(t, err)
			git("add", "-f", "--", StateDir+"/"+tc.file)

			err = tc.use(root)
			if tc.silent {
				require.ErrorIs(t, err, nothing)
			} else {
				require.ErrorContains(t, err, "AF-RUN-056")
			}
			after, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, string(before), string(after), "a refused file is not changed")
		})
	}
}

// On a machine with no git, one command can still use the log it just made.
func TestWithoutGitACommandUsesTheLogItMade(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), 0o750))
	t.Setenv("PATH", t.TempDir())
	for range 2 {
		db, err := state.Open(context.Background(), filepath.Join(root, StateDir))
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
}

func TestARemovalWithoutTheLogSaysAHostedDatabaseMayBeLeft(t *testing.T) {
	o := &Orchestrator{progress: func(string) {}}
	td := &Teardown{EnvID: "shop-main-abc123"}
	o.sayWhatTheStoreWasNotAskedFor(&session{dbProv: fakes.NewInMemoryDatabase()}, td)
	require.Empty(t, td.Pending, "the log was used")

	var said []string
	o.progress = func(line string) { said = append(said, line) }
	refused := aferrors.Coded(aferrors.AFRUN056, "path", "p", "why", "it is a link", "next", "Move it.")
	o.sayWhatTheStoreWasNotAskedFor(&session{dbProv: fakes.NewInMemoryDatabase(), refused: refused}, td)
	require.Len(t, td.Pending, 1)
	require.Equal(t, "database", td.Pending[0].Kind)
	require.Contains(t, said, "Move it.")

	td = &Teardown{EnvID: "shop-main-abc123"}
	o.sayWhatTheStoreWasNotAskedFor(&session{dbProv: onDocker{fakes.NewInMemoryDatabase()}, refused: refused}, td)
	require.Empty(t, td.Pending, "a database on the local Docker is found without the log")

	td = &Teardown{EnvID: "shop-main-abc123"}
	o.opts.Manifest = &schema.Manifest{Name: "shop", Datastores: []schema.Datastore{
		{Name: "events", Engine: "clickhouse", Stance: schema.StanceGolden}, {Name: "queue", Engine: "kafka", Stance: "topics_only"}}}
	o.sayWhatTheStoreWasNotAskedFor(&session{dbProv: onDocker{fakes.NewInMemoryDatabase()}, refused: refused}, td)
	require.Empty(t, td.Pending, "a branch in ClickHouse says itself whose it is")

	o.opts.Extensions = extension.NewRegistry()
	o.opts.Extensions.AddDatastoreProvider(hostedStore{})
	o.opts.Manifest.Datastores[0].Provider = "hosted"
	require.NoError(t, o.foreignBranch(context.Background()), "a registered provider is not opened for a question it cannot answer")
	o.sayWhatTheStoreWasNotAskedFor(&session{dbProv: onDocker{fakes.NewInMemoryDatabase()}, refused: refused}, td)
	require.Len(t, td.Pending, 1)
	require.Equal(t, "datastore/events", td.Pending[0].Kind)
}

type hostedStore struct{ extension.DatastoreProvider }

func (hostedStore) Name() string { return "hosted" }

type onDocker struct{ provider.Database }

func (onDocker) Name() string { return "docker" }

func TestSignInCodesThatArePartOfTheRepositoryAreNotShown(t *testing.T) {
	o := &Orchestrator{envID: "shop-main-abc123", opts: Options{Root: t.TempDir()}}
	o.writeMinted([]local.Message{{Code: "123456"}})
	require.Len(t, o.readMinted(), 1)
	for _, a := range [][]string{{"init", "-q"}, {"add", "-Af"}} {
		out, err := exec.Command("git", append([]string{"-C", o.opts.Root}, a...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	require.Empty(t, o.readMinted())
	o.writeMinted(nil)
	body, err := os.ReadFile(o.mintedFile())
	require.NoError(t, err)
	require.Contains(t, string(body), "123456", "a refused file is not changed")
}
