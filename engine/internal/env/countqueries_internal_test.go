package env

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestCountQueries_TheWorkflowsRunOnceWhateverHappens(t *testing.T) {
	broken := errors.New("no extension")
	for name, answers := range map[string][]error{
		"all read": {nil, nil}, "first not read": {broken, nil}, "second not read": {nil, broken},
	} {
		t.Run(name, func(t *testing.T) {
			var order []string
			work, err := countQueries(func() (insights.Counts, error) {
				order = append(order, "read")
				answer := answers[0]
				answers = answers[1:]
				return insights.Counts{At: time.Unix(int64(len(order)*len(order)), 0)}, answer
			}, func() { order = append(order, "workflows") })
			if name == "all read" {
				require.NoError(t, err)
				require.Equal(t, 8*time.Second, work.Took)
				require.Equal(t, []string{"read", "workflows", "read"}, order)
				return
			}
			require.ErrorIs(t, err, broken)
			require.Contains(t, order, "workflows")
		})
	}
	drove := 0
	o := orchestrator(t, nil, nil)
	_, err := o.CountQueries(t.Context(), func() { drove++ })
	require.Error(t, err)
	off := false
	o = orchestrator(t, &schema.Database{}, nil)
	o.opts.Manifest.Insights = &schema.Insights{QueryRegression: &off}
	_, err = o.CountQueries(t.Context(), func() { drove++ })
	require.ErrorContains(t, err, "does not compare queries")
	require.Equal(t, 2, drove)
}

// The exploration and the access probe are not in the count.
func TestDriveBaseline_CountsOnlyTheWorkflows(t *testing.T) {
	d := &fakeDriver{}
	count := func(drive func()) {
		d.ran = append(d.ran, "count begins")
		drive()
		d.ran = append(d.ran, "count ends")
	}
	results, err := driveBaseline(t.Context(), d, driven(), "", count)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, []string{"explore", "access", "count begins", "test", "count ends"}, d.ran)

	_, err = driveBaseline(t.Context(), &fakeDriver{fail: "test"}, driven(), "", count)
	require.Error(t, err)
}

// The whole way to a real database of a copy.
func TestCountQueries_ReadsTheDatabaseOfTheCopy(t *testing.T) {
	ctx := t.Context()
	o := orchestrator(t, &schema.Database{Provider: schema.DBPgURL}, map[string]string{"PGURL_ADMIN_URL": pgurlTestServer(t)})
	p, err := o.newDatabaseProvider(ctx)
	require.NoError(t, err)
	defer func() { _ = p.Close() }()
	g, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: p.Capabilities().SupportedVersions[0], RulesHash: "abcdef01",
		Verify: func(context.Context, secrets.Value) (string, error) { return "test", nil }})
	require.NoError(t, err)
	defer func() { require.NoError(t, p.DestroyGolden(context.Background(), g.ID)) }()
	o.envID = "test-" + rand.Text()[:12]
	b, err := p.Branch(ctx, g.ID, o.envID)
	require.NoError(t, err)
	defer func() { require.NoError(t, p.Destroy(context.Background(), b)) }()

	// The login of such a copy may not add the extension. Where somebody did that
	// once, the counts are read, and what that somebody asked stays hidden.
	direct, err := p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	login, err := pgx.ParseConfig(direct.Reveal())
	require.NoError(t, err)
	cfg, err := pgx.ParseConfig(pgurlTestServer(t))
	require.NoError(t, err)
	cfg.Database = login.Database
	admin, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer func() { _ = admin.Close(context.Background()) }()
	_, err = admin.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements")
	require.NoError(t, err)

	drive := func() {
		s, err := o.openReading(ctx)
		require.NoError(t, err)
		defer s.close()
		conn, err := connectSession(ctx, o, s)
		require.NoError(t, err)
		defer func() { _ = conn.Close(context.Background()) }()
		_, err = conn.Exec(ctx, "CREATE TABLE IF NOT EXISTS carts (id int)")
		require.NoError(t, err)
		for i := range 12 {
			_, err = conn.Exec(ctx, "SELECT * FROM carts WHERE id = $1", i)
			require.NoError(t, err)
		}
	}
	work, err := o.CountQueries(ctx, drive)
	for again := 0; again < 5 && err != nil && strings.Contains(err.Error(), "dropped some"); again++ {
		// Other packages use this server too, and one of them reset the counts.
		work, err = o.CountQueries(ctx, drive)
	}
	if err != nil {
		require.ErrorContains(t, err, "must be loaded")
		t.Skipf("skipped: %v", err)
	}
	started := time.Now()
	idle, err := o.IdleQueries(ctx)
	for again := 0; again < 5 && err != nil && strings.Contains(err.Error(), "dropped some"); again++ {
		started = time.Now()
		idle, err = o.IdleQueries(ctx)
	}
	require.NoError(t, err)
	require.GreaterOrEqual(t, idle.Took, idleWindow)
	require.Less(t, time.Since(started), 3*idleWindow)
	require.NotContains(t, idle.Statements, "SELECT * FROM carts WHERE id = ?", "nobody asks that now")
	require.Equal(t, int64(12), work.Statements["SELECT * FROM carts WHERE id = ?"].Calls)
}
