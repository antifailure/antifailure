package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestJourneyDownstreamScope(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{{Name: "mailer", DependsOn: []string{"orders"}}, {Name: "orders", DependsOn: []string{"gateway"}}},
		Checks:   []schema.Check{{Name: "other"}, {Name: "receipt", Service: "mailer"}, {Name: "checkout", Inputs: []string{"*.tfvars.json"}}},
	}
	for _, file := range []string{"edge.auto.tfvars.json", "edge.tf.json"} {
		require.Equal(t, change.SurfaceInfrastructure, change.SurfaceOf(file, nil))
	}
	p := &change.Profile{Facts: []change.Fact{{Path: "edge.auto.tfvars.json", Surface: change.SurfaceInfrastructure}, {Path: "api/main.go", Surface: change.SurfaceService, Subject: "gateway"}}}
	require.Equal(t, []string{"receipt", "checkout"}, affectedJourneys(p, m, ""))
	p.Facts = []change.Fact{{Path: "apps/shop/edge.auto.tfvars.json"}, {Path: "apps/other/receipt.yaml"}}
	require.Equal(t, []string{"checkout"}, affectedJourneys(p, m, "apps/shop/"))
	p.Truncated = true
	require.Empty(t, affectedJourneys(p, m, ""))
}

func TestJourneyDependenciesOfConsumers(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{
			{Name: "checkout", DependsOn: []string{"gateway", "inventory"}},
			{Name: "inventory", DependsOn: []string{"store"}},
			{Name: "billing", DependsOn: []string{"store"}},
		},
		Checks: []schema.Check{
			{Name: "unrelated", Service: "billing"},
			{Name: "records", Service: "store"},
			{Name: "receipt", Service: "checkout"},
		},
	}
	p := &change.Profile{Facts: []change.Fact{{Surface: change.SurfaceService, Subject: "gateway"}}}
	require.Equal(t, []string{"records", "receipt"}, affectedJourneys(p, m, ""))
}

func TestHeadlessDownstreamChecks(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{
			{Name: "queue", Path: "workers/queue", Kind: schema.ServiceWorker},
			{Name: "sender", Path: "workers/sender", Kind: schema.ServiceWorker, DependsOn: []string{"queue"}},
			{Name: "audit", Path: "audit", DependsOn: []string{"sender"}},
			{Name: "other", Path: "other"},
		},
		Checks: []schema.Check{
			{Name: "unrelated", Service: "other"},
			{Name: "log", Service: "audit"},
			{Name: "publish", Service: "queue", Inputs: []string{"infra/**", "config/**", "migrations/**"}},
			{Name: "deliver", Service: "sender"},
		},
	}
	for _, file := range []string{"infra/main.tf", "config/limits.yaml", "migrations/001.sql", "workers/queue/main.go", "workers/queue/scale.tf"} {
		for _, prefix := range []string{"", "apps/mail/"} {
			p := change.Analyze(change.Options{Manifest: m, Files: []change.File{{Path: prefix + file}}})
			require.Equal(t, []string{"log", "publish", "deliver"}, affectedJourneys(p, m, prefix), prefix+file)
		}
	}
	p := change.Analyze(change.Options{Manifest: m, Files: []change.File{{Path: "workers/queue/main.go"}}})
	require.Empty(t, affectedJourneys(p, m, "apps/mail/"))
}

func affectedJourneys(profile *change.Profile, m *schema.Manifest, prefix string) []string {
	priority, _ := checkImpact(profile, m, prefix)
	return priority
}

func TestHeadlessCommandChange(t *testing.T) {
	f := newFakeCopy("infra/broker.tf")
	f.m = &schema.Manifest{
		Services: []schema.Service{
			{Name: "queue", Path: "queue", Kind: schema.ServiceWorker},
			{Name: "sender", Path: "sender", Kind: schema.ServiceWorker, DependsOn: []string{"queue"}},
		},
		Checks: []schema.Check{
			{Name: "unrelated", Command: "true", Inputs: []string{"other/**"}},
			{Name: "publish", Service: "queue", Command: "true", Inputs: []string{"infra/**"}},
			{Name: "deliver", Service: "sender", Command: "true", Inputs: []string{"sender/**"}},
		},
	}
	tree := runTree{manifest: f.m, run: &report.Run{}}
	_, err := tree.executeChecks(t.Context(), f, t.TempDir(), env.ChangeOptions{}, true, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"check unrelated", "check publish", "check deliver"}, f.calls)
	require.Equal(t, "Run without saved passes: publish, deliver", tree.run.Decisions[0].Action)
	for _, p := range []*change.Profile{nil, {Truncated: true}, change.Analyze(change.Options{Files: []change.File{{Path: "migrations/001.sql"}}})} {
		_, fresh := checkImpact(p, f.m, "")
		require.Equal(t, map[string]bool{"unrelated": true, "publish": true, "deliver": true}, fresh)
	}
}

func TestRootServiceCannotOwnSharedMigration(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{{Name: "web", Path: "."}, {Name: "worker", Path: "worker"}},
		Checks:   []schema.Check{{Name: "send", Service: "worker", Inputs: []string{"worker/**"}}},
	}
	for _, file := range []string{"migrations/001.sql", "config/settings.yaml"} {
		p := change.Analyze(change.Options{Manifest: m, Files: []change.File{{Path: file}}})
		_, fresh := checkImpact(p, m, "")
		require.True(t, fresh["send"], file)
	}
}

func TestManifestInputCannotNarrowRefresh(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{{Name: "api", Path: "api"}, {Name: "worker", Path: "worker"}},
		Checks:   []schema.Check{{Name: "lint", Service: "api", Inputs: []string{"antifailure.yaml"}}, {Name: "send", Service: "worker", Inputs: []string{"worker/**"}}},
	}
	p := change.Analyze(change.Options{Manifest: m, Files: []change.File{{Path: "antifailure.yaml"}}})
	_, fresh := checkImpact(p, m, "")
	require.True(t, fresh["send"])
}
