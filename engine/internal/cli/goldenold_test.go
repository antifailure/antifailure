package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// oldCopies is a database provider that holds three copies: one from now, one that
// version 2 of the built in decisions made for this project, and somebody else's.
type oldCopies struct {
	*fakes.InMemoryDatabase
	mine    string
	removed []string
}

func (d *oldCopies) Name() string { return "test-old-copies" }

func (d *oldCopies) Open(context.Context, extension.DatabaseConfig) (provider.Database, error) {
	return d, nil
}

func (d *oldCopies) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	return []provider.GoldenVersion{
		{ID: "gv_new", Verified: true, CreatedAt: at.AddDate(0, 0, -2), Provenance: d.mine},
		{ID: "gv_theirs", Verified: true, CreatedAt: at.AddDate(0, 0, 1), Provenance: "gp1-somebody"},
		{ID: "gv_old", Verified: true, CreatedAt: at, Provenance: "gp1-842400e5a329971e5ecb"},
	}, nil
}

// oldEvents is a datastore with the same three, and one that belongs to another store.
type oldEvents struct {
	provider.Datastore
	of *oldCopies
}

// deafEvents is a datastore whose server does not answer.
type deafEvents struct{ oldEvents }

func (deafEvents) Name() string { return "test-deaf-events" }
func (d deafEvents) Open(context.Context, extension.DatastoreConfig) (provider.Datastore, error) {
	return nil, errors.New("connection refused")
}

func (oldEvents) Name() string   { return "test-old-events" }
func (oldEvents) Engine() string { return "clickhouse" }
func (oldEvents) Close() error   { return nil }
func (d oldEvents) Open(context.Context, extension.DatastoreConfig) (provider.Datastore, error) {
	return d, nil
}

func (d oldEvents) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	list, err := d.of.ListGoldens(ctx)
	for i := range list {
		list[i].Provenance += ":events"
	}
	return append(list, provider.GoldenVersion{ID: "gv_visits", Verified: true, Provenance: d.of.mine + ":visits"}), err
}

func (d oldEvents) DestroyGolden(_ context.Context, version string) error {
	d.of.removed = append(d.of.removed, "in the datastore: "+version)
	return nil
}

func (d *oldCopies) DestroyGolden(_ context.Context, version string) error {
	d.removed = append(d.removed, version)
	return nil
}

func TestGolden_ACopyFromAnOlderAfIsThisProjectsToListAndToRemove(t *testing.T) {
	d := &oldCopies{InMemoryDatabase: fakes.NewInMemoryDatabase()}
	shipped := extension.Default
	extension.Default = extension.NewRegistry()
	t.Cleanup(func() { extension.Default = shipped })
	extension.Default.AddDatabaseProvider(d)
	extension.Default.AddDatastoreProvider(oldEvents{of: d})
	extension.Default.AddDatastoreProvider(deafEvents{})
	dir := t.TempDir()
	manifest := "version: 1\nname: shop\nservices:\n  - name: web\n    kind: web\n    port: 80\n    build:\n      strategy: image\n      image: nginx\ndatabase:\n  provider: test-old-copies\n  version: 17\ndatastores:\n  - name: events\n    engine: clickhouse\n    provider: test-old-events\n    stance: golden\n"
	write(t, dir, "antifailure.yaml", manifest)
	d.mine = identityOf(t, dir)
	run := func(args ...string) string {
		var out, errs bytes.Buffer
		code := Execute(t.Context(), args, Options{Stdout: &out, Stderr: &errs, Clock: clock.New(), WorkDir: dir, Getenv: func(string) string { return "" }})
		require.Zero(t, code, out.String()+errs.String())
		return out.String()
	}
	listed := run("golden", "list")
	// A narrow terminal shortens the last column, so it is read by its first letters.
	rows := map[string]string{}
	for _, line := range strings.Split(listed, "\n") {
		if f := strings.Fields(line); len(f) > 3 {
			rows[f[0]] = strings.Join(f[len(f)-2:], " ")
		}
	}
	require.Contains(t, rows["gv_old"], "this")
	require.NotContains(t, rows["gv_theirs"], "this")
	require.Equal(t, 1, strings.Count(run("golden", "list", "--output", "json"), `"made_by_an_older_af": true`))
	planned := run("golden", "gc")
	require.Contains(t, planned, "would remove events.gv_old")
	require.NotContains(t, planned, "gv_visits")
	require.Empty(t, d.removed)
	// The old one is the newest of all, and still the one that goes.
	removed := run("golden", "gc", "--yes")
	require.Equal(t, []string{"gv_old", "in the datastore: gv_old"}, d.removed)
	require.Contains(t, removed, "removed gv_old:")
	require.Contains(t, removed, "removed events.gv_old:")

	// One datastore that does not answer, declared before the other, stops nothing. It is
	// named, and the command does not end as if all was done.
	d.removed = nil
	write(t, dir, "antifailure.yaml", strings.Replace(manifest, "datastores:\n", "datastores:\n  - name: visits\n    engine: clickhouse\n    provider: test-deaf-events\n    stance: golden\n", 1))
	var out, errs bytes.Buffer
	code := Execute(t.Context(), []string{"golden", "gc", "--yes"}, Options{Stdout: &out, Stderr: &errs, Clock: clock.New(), WorkDir: dir, Getenv: func(string) string { return "" }})
	require.Equal(t, []string{"gv_old", "in the datastore: gv_old"}, d.removed)
	require.NotZero(t, code)
	require.Contains(t, out.String(), "not looked at: visits: connection refused")
	require.Contains(t, strings.Join(strings.Fields(errs.String()), " "), "could not be looked at: visits.")
}
