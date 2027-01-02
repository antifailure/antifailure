package env

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A branch can outlive the containers of its environment. It is then the only
// thing that says whose rows it holds, on a real server of each engine.
func TestLive_ABranchOnItsOwnSaysWhoseItIs(t *testing.T) {
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set and this needs a real server")
	}
	docker := os.Getenv("DOCKER_HOST")
	for _, engine := range provider.BuiltInDatastoreEngines() {
		t.Run(engine, func(t *testing.T) {
			isolatedOwners(t)
			// The stores here are real, so they need the real Docker and not the one that holds nothing.
			t.Setenv("DOCKER_HOST", docker)
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
			defer cancel()
			name := fmt.Sprintf("branchowner%d", time.Now().UnixNano()%1e9)
			checkout := func() *Orchestrator {
				o := checkoutAt(t, t.TempDir())
				o.opts.Manifest = &schema.Manifest{Name: name, Datastores: []schema.Datastore{
					{Name: "events", Engine: engine, Stance: schema.StanceGolden}}}
				o.envID = name + "-main-0"
				require.NoError(t, os.MkdirAll(filepath.Join(o.opts.Root, StateDir), 0o755))
				return o
			}
			ours, stranger := checkout(), checkout()
			require.NoError(t, ours.recordEnvOwner(ctx))
			h, err := ours.newDatastoreProvider(ctx, ours.opts.Manifest.Datastores[0], false)
			if err != nil && os.Getenv("AF_REQUIRE_DOCKER") == "" {
				t.Skipf("skipped: no %s could be started: %v", engine, err)
			}
			require.NoError(t, err)
			t.Cleanup(func() { _ = h.prov.Close() })
			// A start that is not refused in time makes more than this test does: a
			// golden of each store under the identity of its project, a branch and containers. So
			// this takes away all of it, and goes on when one part fails. The servers
			// are shared, so everything here is by this test's own environment or by
			// goldensToRemove.
			last := checkout()
			last.opts.TakeOver = true
			t.Cleanup(func() {
				// Take over reaches only what no checkout claims any more.
				assert.NoError(t, os.RemoveAll(ours.opts.Root))
				assert.NoError(t, os.RemoveAll(stranger.opts.Root))
				td, err := last.Down(context.Background())
				assert.NoError(t, err)
				if td != nil {
					assert.Empty(t, td.Pending)
				}
				assert.NoError(t, h.prov.Destroy(dockerutil.TakeOver(context.Background()), provider.Branch{EnvID: ours.envID}))
				identity, identityErr := last.GoldenIdentity()
				assert.NoError(t, identityErr)
				if identityErr != nil {
					identity = ""
				}
				type pool interface {
					ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error)
					DestroyGolden(ctx context.Context, version string) error
				}
				pools := []pool{h.prov}
				s, openErr := last.open(context.Background(), removalCommand)
				if assert.NoError(t, openErr) {
					defer s.close()
					if assert.NotNil(t, s.dbProv) {
						pools = append(pools, s.dbProv)
					}
				}
				for _, from := range pools {
					goldens, listErr := from.ListGoldens(context.Background())
					assert.NoError(t, listErr)
					for _, id := range goldensToRemove(goldens, name, identity, "events") {
						assert.NoError(t, from.DestroyGolden(context.Background(), id))
					}
				}
			})
			golden, err := h.prov.RefreshGolden(ctx, provider.GoldenSpec{RulesHash: "r", Provenance: name,
				Verify: func(context.Context, secrets.Value) (string, error) { return "made up", nil }})
			require.NoError(t, err)
			branch := func() {
				_, err := h.prov.Branch(ctx, golden.ID, ours.envID)
				require.NoError(t, err)
			}
			there := func() bool {
				found, _ := h.prov.(branchOwner).CheckBranch(ctx, ours.envID)
				return found
			}
			refused := func(code aferrors.Code) {
				t.Helper()
				sink := events.NewMemorySink(64)
				stranger.sinks = []events.Sink{sink}
				_, err := stranger.Up(ctx)
				require.ErrorIs(t, err, aferrors.Coded(code))
				require.Empty(t, sink.OfType(events.EnvCreating), "another checkout's environment is not reported")
				records, err := stranger.journaled(ctx)
				require.NoError(t, err)
				require.Empty(t, records)
				cli, err := dockerutil.Client()
				require.NoError(t, err)
				defer func() { _ = cli.Close() }()
				left, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true,
					Filters: make(client.Filters).Add("label", dockerutil.LabelEnv+"="+ours.envID)})
				require.NoError(t, err)
				require.Empty(t, left.Items, "a refused start makes nothing that keeps the owner out")
				td, err := stranger.Down(ctx)
				require.NoError(t, err)
				require.Len(t, td.Pending, 1)
				require.Equal(t, "datastore/events", td.Pending[0].Kind)
				require.True(t, there())
			}

			branch()
			refused(aferrors.AFRUN057)
			td, err := ours.Down(ctx)
			require.NoError(t, err)
			require.Empty(t, td.Pending, "the log of this checkout has no record of the branch and needs none")
			require.False(t, there())

			branch()
			require.NoError(t, os.RemoveAll(ours.opts.Root))
			refused(aferrors.AFRUN058)
			stranger.opts.TakeOver = true
			td, err = stranger.Down(ctx)
			require.NoError(t, err)
			require.Empty(t, td.Pending)
			require.False(t, there())
		})
	}
}

// goldensToRemove picks the goldens that this test made on a server that others
// use as well: those marked with its own name, and those that af up made for the
// database and the store of its project. An empty name or identity picks nothing.
func goldensToRemove(goldens []provider.GoldenVersion, name, identity, store string) []string {
	var ids []string
	for _, g := range goldens {
		if name != "" && g.Provenance == name ||
			identity != "" && (g.Provenance == identity || g.Provenance == identity+":"+store) {
			ids = append(ids, g.ID)
		}
	}
	return ids
}

func TestGoldensToRemove_LeavesWhatOthersMade(t *testing.T) {
	identityOf := func(project string) string {
		o := checkoutAt(t, t.TempDir())
		o.opts.Manifest = &schema.Manifest{Name: project}
		identity, err := o.GoldenIdentity()
		require.NoError(t, err)
		require.NotEmpty(t, identity)
		return identity
	}
	ours, longer, foreign := identityOf("branchowner1"), identityOf("branchowner12"), identityOf("shop")
	var goldens []provider.GoldenVersion
	for id, provenance := range map[string]string{
		"by name": "branchowner1", "by identity": ours + ":events", "the database": ours,
		"name begins like ours": "branchowner12", "project begins like ours": longer + ":events",
		"identity begins like ours": ours + "0:events", "database of a longer name": longer, "database of another": foreign, "another store": ours + ":events2",
		"another project": foreign + ":events", "an owner test": "owner-1-",
		"no provenance": "", "only a store": ":events",
	} {
		goldens = append(goldens, provider.GoldenVersion{ID: id, Provenance: provenance})
	}
	require.ElementsMatch(t, []string{"by name", "by identity", "the database"}, goldensToRemove(goldens, "branchowner1", ours, "events"))
	require.Equal(t, []string{"by name"}, goldensToRemove(goldens, "branchowner1", "", "events"))
	require.ElementsMatch(t, []string{"by identity", "the database"}, goldensToRemove(goldens, "", ours, "events"))
	require.Empty(t, goldensToRemove(goldens, "", "", "events"))
}
