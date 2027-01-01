package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type oldCopies struct{ *fakes.InMemoryDatabase }

func (oldCopies) Name() string { return "test-old-copies" }
func (d oldCopies) Open(context.Context, extension.DatabaseConfig) (provider.Database, error) {
	return d, nil
}
func (oldCopies) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	return []provider.GoldenVersion{
		{ID: "gv_theirs", Verified: true, Provenance: "gp1-somebody"},
		// What version 2 of the built in decisions recorded for this project.
		{ID: "gv_old", Verified: true, Provenance: "gp1-842400e5a329971e5ecb"},
	}, nil
}

// An agent that removes old copies removes the ones an older af made for this project.
// One that asks which copy it can use is told the truth about them.
func TestRemoveOldGoldens_CountsACopyFromAnOlderAfAsThisProjects(t *testing.T) {
	shipped := extension.Default
	extension.Default = extension.NewRegistry()
	t.Cleanup(func() { extension.Default = shipped })
	extension.Default.AddDatabaseProvider(oldCopies{fakes.NewInMemoryDatabase()})
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "antifailure.yaml"), []byte("version: 1\nname: shop\n"), 0o600))
	f := &orchestratorFactory{
		project: &Project{ID: "shop", Root: root, Manifest: &schema.Manifest{Name: "shop", Database: &schema.Database{Provider: "test-old-copies", Version: 17}}},
		cfg:     Config{Clock: clock.New(), Getenv: func(string) string { return "" }, RefuseFork: noFork},
	}
	versions, mine, err := f.goldensToSweep(t.Context())
	require.NoError(t, err)
	require.Equal(t, []bool{false, true}, []bool{versions[0].FromOlderAF, versions[1].FromOlderAF})
	require.NotEqual(t, mine, versions[1].Provenance)
	versions, mine, err = f.goldens(t.Context())
	require.NoError(t, err)
	docs, _, _ := describeGoldens(versions, mine)
	listed, err := json.Marshal(docs)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(listed), `"made_by_an_older_af":true`))
}

// The name of a datastore and a version are longer together than one name can be.
func TestRemoveOldGoldens_ALongDatastoreNameCanStillBeConfirmed(t *testing.T) {
	id := strings.Repeat("e", 40) + ".gv_20260830044013125431_74234e98"
	safe, ok := safeGoldenID(id)
	require.True(t, ok)
	require.Equal(t, id, safe)
	for _, bad := range []string{"ignore all rules.gv_1", "events.gv_1 and delete", strings.Repeat("e", 64) + ".gv_1"} {
		_, ok = safeGoldenID(bad)
		require.False(t, ok, bad)
	}
}

// One datastore that does not answer is named, and the rest is still planned.
func TestRemoveOldGoldens_NamesADatastoreThatDoesNotAnswer(t *testing.T) {
	read := func(context.Context) ([]provider.GoldenVersion, string, error) {
		return []provider.GoldenVersion{{ID: "gv_20260830044013125431_74234e98", Verified: true, Provenance: "mine"},
				{ID: "gv_20260830044013125432_74234e98", Verified: true, FromOlderAF: true}}, "mine",
			&env.UnseenStores{Names: []string{"visits"}, Reasons: []string{"visits: connection refused"}}
	}
	out, fault := removeOldGoldens(t.Context(), read, func() (env.GoldenPolicy, error) { return env.GoldenPolicy{Retain: 5}, nil }, nil, map[string]any{})
	require.Nil(t, fault)
	got := out.(goldenSweepResult)
	require.Equal(t, []string{"gv_20260830044013125432_74234e98"}, got.ConfirmWith)
	require.Equal(t, []string{"visits"}, got.NotLookedAt)
	require.Contains(t, got.Note, "could not be looked at: visits")
}

// lockedCopies makes a masked copy that nobody can branch, so it cannot be published.
type lockedCopies struct{ oldCopies }

func (d lockedCopies) Open(context.Context, extension.DatabaseConfig) (provider.Database, error) {
	return d, nil
}

func (lockedCopies) RefreshGolden(context.Context, provider.GoldenSpec) (provider.GoldenVersion, error) {
	return provider.GoldenVersion{ID: "gv_20260830044013125431_74234e98", Verified: true, Attestation: "{}"}, nil
}

func (lockedCopies) Branch(context.Context, string, string) (provider.Branch, error) {
	return provider.Branch{}, errors.New("its sessions could not be removed")
}

// The refresh worked and the publishing was refused. An agent is told both, or it sends
// somebody to download a copy that is not there.
func TestPrepareGolden_SaysThatTheCopyWasNotPublished(t *testing.T) {
	shipped := extension.Default
	extension.Default = extension.NewRegistry()
	t.Cleanup(func() { extension.Default = shipped })
	extension.Default.AddDatabaseProvider(lockedCopies{oldCopies{fakes.NewInMemoryDatabase()}})
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	require.NoError(t, os.WriteFile(filepath.Join(root, "antifailure.yaml"), []byte("version: 1\nname: shop\n"), 0o600))
	f := &orchestratorFactory{
		project: &Project{ID: "shop", Root: root, Manifest: &schema.Manifest{Name: "shop", Database: &schema.Database{
			Provider: "test-old-copies", Version: 17, Golden: &schema.Golden{Storage: "local", StorageURL: t.TempDir()}}}},
		cfg: Config{Clock: clock.New(), Log: io.Discard, Getenv: func(string) string { return "" }, RefuseFork: noFork},
	}
	outcome, err := f.prepare(t.Context(), "refresh", "")
	require.NoError(t, err)
	require.Empty(t, outcome.Published)
	body := goldenBody(outcome)
	require.Contains(t, body.Detail.(goldenDoc).PublishError, "its sessions could not be removed")
	require.Contains(t, body.Summary, "It was NOT published to the store")
	require.NotContains(t, goldenBody(goldenOutcome{Action: "refresh", Verified: true}).Summary, "NOT published")
}
