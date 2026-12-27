package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
)

// What a refresh does, from the copy to the masked result, leaves no real address in
// a table, in a materialized view, or in what the planner knows of either.
func TestMasking_ACopyWithSavedViewsKeepsNoRealValueAnywhere(t *testing.T) {
	const (
		inRows  = `SELECT (SELECT count(*) FROM customers WHERE email LIKE '%realcorp%') + (SELECT count(*) FROM directory WHERE email LIKE '%realcorp%') + (SELECT count(*) FROM noted WHERE bounds LIKE '%realcorp%')`
		inStats = `SELECT count(*) FROM pg_stats WHERE schemaname = 'public' AND (histogram_bounds::text LIKE '%realcorp%' OR most_common_vals::text LIKE '%realcorp%')`
		inMore  = `SELECT count(*) FROM pg_statistic_ext_data d, pg_mcv_list_items(d.stxdmcv) m WHERE m.values::text LIKE '%realcorp%'`
		ofViews = `SELECT count(*) FROM pg_stats WHERE tablename IN ('one_domain', 'directory', 'noted')`
	)
	source := maskEventsDatabase(t, `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE STATISTICS together (mcv) ON id, email FROM customers;
CREATE MATERIALIZED VIEW one_domain AS SELECT email FROM customers WHERE email LIKE '%@realcorp.com';
CREATE MATERIALIZED VIEW directory AS SELECT email FROM customers;
ANALYZE;
CREATE MATERIALIZED VIEW noted AS SELECT tablename::text, histogram_bounds::text AS bounds FROM pg_stats WHERE schemaname = 'public';`)
	target := maskEventsDatabase(t, "SELECT 1")
	require.NoError(t, pgcopy.Copy(t.Context(), source, target))
	require.GreaterOrEqual(t, askDB[int](t, target, inRows), 40, "the case itself")
	require.NotZero(t, askDB[int](t, target, inStats), "masking plans with the statistics of the table")
	require.NotZero(t, askDB[int](t, target, inMore))
	require.Zero(t, askDB[int](t, target, ofViews), "a view analyzed before masking keeps real values that not every role can remove")

	mask(t, target)
	require.Zero(t, askDB[int](t, target, inRows))
	require.Zero(t, askDB[int](t, target, inStats))
	require.Zero(t, askDB[int](t, target, inMore))
	require.Equal(t, 20, askDB[int](t, target, "SELECT count(*) FROM directory"))
	require.NotZero(t, askDB[int](t, target, "SELECT count(*) FROM pg_stats WHERE tablename = 'directory'"), "the planner knows nothing about a view")
}
