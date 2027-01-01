package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// af up --only, on the shape a design partner needed it for: two services
// worth bringing up out of a manifest of many that could never pass a health
// check.
func onlyManifest() *schema.Manifest {
	return &schema.Manifest{
		Services: []schema.Service{
			{Name: "web", DependsOn: []string{"api"}},
			{Name: "api", DependsOn: []string{"inngest"}},
			{Name: "agent-1"},
			{Name: "inngest"},
			{Name: "indexer"},
		},
		Datastores: []schema.Datastore{
			{Rebuild: &schema.DatastoreRebuild{Service: "indexer", Command: "index"}},
		},
	}
}

func TestOnlyServices_FollowsDependsOnAllTheWayDownInManifestOrder(t *testing.T) {
	t.Parallel()
	m := onlyManifest()
	narrowed, kept, err := onlyServices(m, []string{"web"})
	require.NoError(t, err)
	// indexer comes too, because af up runs the datastore rebuild in it.
	require.Equal(t, []string{"web", "api", "inngest", "indexer"}, kept)
	require.Len(t, narrowed.Services, 4)
	require.Len(t, m.Services, 5, "the loaded manifest is not modified")
}

func TestOnlyServices_LeavesOutWhatNothingNamed(t *testing.T) {
	t.Parallel()
	_, kept, err := onlyServices(onlyManifest(), []string{" inngest ", ""})
	require.NoError(t, err)
	require.Equal(t, []string{"inngest", "indexer"}, kept)
}

func TestOnlyServices_RefusesANameTheManifestDoesNotHave(t *testing.T) {
	t.Parallel()
	_, _, err := onlyServices(onlyManifest(), []string{"admin"})
	require.ErrorContains(t, err, `"admin"`)
	require.ErrorContains(t, err, "web, api, agent-1, inngest, indexer")

	_, _, err = onlyServices(onlyManifest(), []string{" "})
	require.ErrorContains(t, err, "no service names")
}

// af up --only web dropped the platform crons, which nothing depends on, so the
// environment forgot it had any: the web service got the developer's own
// CRON_SECRET and af cron run, which derives the environment's, was answered
// 401 by a correct route (fourth Posthouse proof).
func TestOnlyServices_KeepsTheScheduledRoutesOfWhatItKeeps(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{
		Services: []schema.Service{
			{Name: "web", Kind: schema.ServiceWeb},
			{Name: "admin", Kind: schema.ServiceWeb},
			{Name: "tick", Kind: schema.ServiceCron, HealthPath: "/api/cron/tick", DependsOn: []string{"web"}},
			{Name: "other", Kind: schema.ServiceCron, HealthPath: "/api/other", DependsOn: []string{"admin"}},
			{Name: "sweep", Kind: schema.ServiceCron, Command: "node sweep.js"},
		},
	}
	narrowed, kept, err := onlyServices(m, []string{"web"})
	require.NoError(t, err)
	require.Equal(t, []string{"web", "tick"}, kept,
		"the cron that calls web stays; the one that calls admin and the worker cron do not")
	require.Len(t, narrowed.Services, 2)
}

// The first ever `af up --only web`: no installation key exists yet, and the
// environment's cron secret has to be made by that very run and reach the web
// service, the same value `af cron run` derives afterwards. Before the scheduled
// routes were kept, the narrowed manifest had no cron, so nothing was injected.
func TestOnlyServices_AFirstEverUpOnlyInjectsTheDerivedCronSecret(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{
			{Name: "web", Kind: schema.ServiceWeb},
			{Name: "tick", Kind: schema.ServiceCron, HealthPath: "/api/cron/tick", DependsOn: []string{"web"}},
		},
	}
	root := t.TempDir()
	narrowed, _, err := onlyServices(m, []string{"web"})
	require.NoError(t, err)

	sources := env.CronSources(narrowed, root, "env-first")
	require.Len(t, sources, 1, "the narrowed manifest still has the cron, so it still has the source")
	v, found, err := sources[0].Lookup(context.Background(), env.CronSecretEnv)
	require.NoError(t, err)
	require.True(t, found)
	first := v.Reveal()
	require.True(t, strings.HasPrefix(first, "afcron_"))

	// The key made by that first run is the one af cron run reads back.
	again, err := env.CronSecretFor(root, "env-first")
	require.NoError(t, err)
	require.Equal(t, first, again)

	// Without the scheduled route in the narrowed manifest, nothing is derived.
	bare := *narrowed
	bare.Services = narrowed.Services[:1]
	require.Empty(t, env.CronSources(&bare, root, "env-first"))
}

func TestOnlyServicesIncludesAddressedStore(t *testing.T) {
	m := onlyManifest()
	m.Services[0].Env = []schema.EnvVar{{Name: "MONGO_URL", Value: "mongodb://agent-1:27017/db"}, {Name: "OTHER", Value: "http://outside.test"}}
	_, kept, err := onlyServices(m, []string{"web"})
	require.NoError(t, err)
	require.Equal(t, []string{"web", "api", "agent-1", "inngest", "indexer"}, kept)
}
