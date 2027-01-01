package masking

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// What production leaves outside the rows of a table.
//
// Masking rewrites the rows of tables. A copy of a database holds production's
// values in more places than that: the rows of a materialized view, large
// objects, and the statistics the planner keeps about a column. It also holds
// ways back to production, such as a foreign server with its password. A copy with
// one could read production with production's own password, and was published as
// verified.
//
// Each is emptied, built again or removed here, by the same call that masks the
// tables. What cannot be cleaned stops the run and is named.

// Leftovers is what was cleaned outside the rows of the tables.
type Leftovers struct {
	// Removed are the ways to another server, and everything that was defined on
	// top of one, by name.
	Removed []string
	// LargeObjects is how many large objects were emptied.
	LargeObjects int
}

// waysOut lists every way this database reaches another server, and the statement
// that removes it.
//
// A foreign server or a subscription is reached from the database's own process,
// which no egress rule of an environment watches. A copy with one could read
// production, and write to it, with production's own password. dblink takes a
// connection string as an argument, so the extension is the way. A subscription
// is disabled and separated from its slot first: dropping it otherwise connects to
// the server it follows and drops the slot there. Postgres does the same for each
// table whose first copy is not finished, slot or no slot, so those are forgotten too.
// Its number is asked for only then: before Postgres 14 no role but a superuser may
// read that column, and this list is made for every role.
const waysOut = `
SELECT 1, 'the subscription ' || s.subname,
       format('ALTER SUBSCRIPTION %1$I DISABLE; ALTER SUBSCRIPTION %1$I SET (slot_name = NONE); DO $do$ BEGIN
         IF EXISTS (SELECT 1 FROM pg_catalog.pg_subscription_rel r JOIN pg_catalog.pg_subscription s ON s.oid = r.srsubid WHERE s.subname = %1$L AND s.subdbid = %2$s AND r.srsubstate <> ''r'') THEN
           DELETE FROM pg_catalog.pg_subscription_rel r USING pg_catalog.pg_subscription s WHERE s.oid = r.srsubid AND s.subname = %1$L AND s.subdbid = %2$s;
         END IF;
       END $do$; DROP SUBSCRIPTION %1$I', s.subname, s.subdbid)
FROM pg_subscription s WHERE s.subdbid = (SELECT oid FROM pg_database WHERE datname = current_database())
UNION ALL
SELECT 2, 'the foreign server ' || s.srvname, format('DROP SERVER %I CASCADE', s.srvname) FROM pg_foreign_server s
UNION ALL
SELECT 3, 'the extension ' || e.extname, format('DROP EXTENSION %I CASCADE', e.extname) FROM pg_extension e WHERE e.extname = 'dblink'
UNION ALL
SELECT 4, 'the option ' || o.option_name || ' of the wrapper ' || w.fdwname,
       format('ALTER FOREIGN DATA WRAPPER %I OPTIONS (DROP %I)', w.fdwname, o.option_name)
FROM pg_foreign_data_wrapper w, pg_options_to_table(w.fdwoptions) o
ORDER BY 1, 2`

// definedObjects lists what a removal can take along: relations and functions.
const definedObjects = `
SELECT CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'table' WHEN 'f' THEN 'foreign table'
                      WHEN 'm' THEN 'materialized view' ELSE 'view' END || ' ' || n.nspname || '.' || c.relname
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'f', 'm', 'v') AND n.nspname NOT IN ('pg_catalog', 'information_schema')
UNION
SELECT 'function ' || n.nspname || '.' || p.proname
FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')`

// CutOff removes every way to another server and names what it removed. It comes before
// anything else is written to a copy: a partition can stand on another server, and a
// trigger can write to one, so an ordinary UPDATE here could change production.
//
// A run does this by itself. A caller that writes before the run calls it first, and
// gives the run what it returned (ExecutorOptions.CutOff).
func CutOff(ctx context.Context, conn *pgx.Conn) ([]string, error) {
	removed, err := cutOff(ctx, conn)
	if err != nil {
		return nil, interruption(ctx, err, "nothing yet", 0, false)
	}
	return removed, nil
}

func cutOff(ctx context.Context, conn *pgx.Conn) ([]string, error) {
	type way struct{ name, remove string }
	rows, err := conn.Query(ctx, waysOut)
	if err != nil {
		return nil, fmt.Errorf("masking: looking for ways to another server: %s", sqlState(err))
	}
	ways, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (way, error) {
		var w way
		var order int
		err := row.Scan(&order, &w.name, &w.remove)
		return w, err
	})
	if err != nil {
		return nil, fmt.Errorf("masking: looking for ways to another server: %s", sqlState(err))
	}
	if len(ways) == 0 {
		return nil, nil
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("masking: removing the ways to another server: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	before, err := nameSet(ctx, tx)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, w := range ways {
		for _, statement := range strings.Split(w.remove, "; ") {
			if _, err := tx.Exec(ctx, statement); err != nil {
				return nil, fmt.Errorf("masking: %s can reach another server from the copy, and it could not be removed (%s); nothing was written",
					w.name, sqlState(err))
			}
		}
		removed = append(removed, w.name)
	}
	after, err := nameSet(ctx, tx)
	if err != nil {
		return nil, err
	}
	var along []string
	for name := range before {
		if after[name] {
			continue
		}
		if strings.HasPrefix(name, "table ") {
			return nil, fmt.Errorf("masking: %s stands on a foreign server, and removing the server would drop it; nothing was written", name)
		}
		along = append(along, name)
	}
	sort.Strings(along)
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("masking: removing the ways to another server: %w", err)
	}
	return append(removed, along...), nil
}

func nameSet(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, definedObjects)
	if err != nil {
		return nil, fmt.Errorf("masking: listing what is defined: %s", sqlState(err))
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("masking: listing what is defined: %s", sqlState(err))
	}
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set, nil
}

// clearLeftovers cleans every place outside the tables, once they are masked.
//
// Large objects go first, because a view can read one. The old statistics go while
// the materialized views are empty: a view can read them too, and autovacuum could
// take those of a view that still has its rows again.
//
// A refresh runs the view's whole query, so on a large view it is where a control C
// lands once the tables are done. That is an InterruptedError, as it is inside a
// table: reported as a view that could not be refreshed, it would tell the person to
// change roles or rules when all they did was stop the run.
func (e *Executor) clearLeftovers(ctx context.Context, conn *pgx.Conn, plan Plan, res *Result) error {
	failed := func(err error, at string) error {
		if err := interruption(ctx, err, at, res.Rows, false); ctx.Err() != nil {
			return err
		}
		return &AfterRewriteError{Cause: err}
	}
	var err error
	if res.Left.LargeObjects, err = emptyLargeObjects(ctx, conn); err != nil {
		return failed(err, "the large objects")
	}
	var old oldStatistics
	removed := append(slices.Clone(e.cutOff), res.Left.Removed...)
	// A view can also show a large object, or what stood behind a way to another server.
	if len(rewrittenColumns(plan)) == 0 && res.Left.LargeObjects == 0 && len(removed) == 0 && !e.emptied {
		if old, err = forgetStatistics(ctx, conn); err != nil {
			return failed(err, "the statistics")
		}
	} else {
		fromViews := func(err error, at string) error {
			if len(removed) > 0 {
				err = fmt.Errorf("%w. This run removed %s, and a view that reads through it by a function cannot be "+
					"filled in a copy: drop that view on the source, or leave it without rows there (REFRESH MATERIALIZED VIEW ... WITH NO DATA)",
					err, strings.Join(removed, ", "))
			}
			return failed(err, at)
		}
		if err := refreshMaterializedViews(ctx, conn, func(views []matView) (err error) {
			if old, err = forgetStatistics(ctx, conn); err == nil && !old.forgotten && len(views) > 0 {
				// Asked again, because autovacuum may have analyzed a view since the start.
				if err = refuseViewsOfOldStatistics(ctx, conn, views); err == nil {
					err = analyzeAgain(ctx, conn, old, false)
				}
			}
			if err != nil {
				return failed(err, "the statistics")
			}
			return nil
		}, fromViews); err != nil {
			return err
		}
	}
	if err := analyzeAgain(ctx, conn, old, true); err != nil {
		return failed(err, "the statistics")
	}
	return nil
}

// emptyLargeObjects cuts every large object to nothing and keeps its number, so
// that a column that points at one still points at something. No rule can say
// what is in one: it has no table, no column and no type.
func emptyLargeObjects(ctx context.Context, conn *pgx.Conn) (int, error) {
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_largeobject_metadata").Scan(&n); err != nil {
		return 0, fmt.Errorf("masking: counting the large objects: %s", sqlState(err))
	}
	if n == 0 {
		return 0, nil
	}
	if _, err := conn.Exec(ctx, `DO $$
DECLARE o record; fd int;
BEGIN
  FOR o IN SELECT oid FROM pg_catalog.pg_largeobject_metadata LOOP
    fd := pg_catalog.lo_open(o.oid, 131072);
    PERFORM pg_catalog.lo_truncate64(fd, 0);
    PERFORM pg_catalog.lo_close(fd);
  END LOOP;
END $$`); err != nil {
		return 0, fmt.Errorf("masking: %d large objects still hold production's content, because they could not be emptied (%s)", n, sqlState(err))
	}
	return n, nil
}

// forgetStatistics removes everything the planner noted about production's rows:
// pg_stats shows the most common values of a column as they are. ANALYZE alone is
// not enough, because it says nothing about a table without rows and leaves what
// stood there.
//
// Only a superuser may do it. For any other role analyzeAgain looks at what is left.
func forgetStatistics(ctx context.Context, conn *pgx.Conn) (oldStatistics, error) {
	// The row of extended statistics stays and is emptied: before Postgres 15 every
	// later ANALYZE of the table fails without it. Its columns differ by version.
	var empty string
	if err := conn.QueryRow(ctx, `SELECT string_agg(attname || ' = NULL', ', ') FROM pg_attribute
WHERE attrelid = 'pg_catalog.pg_statistic_ext_data'::regclass AND attname IN ('stxdndistinct', 'stxddependencies', 'stxdmcv', 'stxdexpr')`).Scan(&empty); err != nil {
		return oldStatistics{}, fmt.Errorf("masking: reading which statistics there are: %s", sqlState(err))
	}
	may, err := mayForgetStatistics(ctx, conn)
	if err != nil {
		return oldStatistics{}, err
	}
	if may {
		// An ANALYZE that began before the rows were masked would write its values
		// after this, and a view could store them. Each table is locked against it, and
		// let go before the next one, so that nobody can wait for this run in a circle.
		// The views need none, because emptying them has waited already.
		if _, err := conn.Exec(ctx, `DO $$
DECLARE t regclass;
BEGIN
  FOR t IN SELECT c.oid FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
    WHERE c.relkind IN ('r', 'p') AND c.relpersistence <> 't' AND n.nspname NOT IN ('pg_catalog', 'information_schema') LOOP
    EXECUTE pg_catalog.format('LOCK TABLE ONLY %s IN SHARE UPDATE EXCLUSIVE MODE', t);
    COMMIT;
  END LOOP;
END $$`); err != nil {
			return oldStatistics{}, fmt.Errorf("masking: a running ANALYZE can still write values from production into the statistics, "+
				"because waiting for it failed (%s)", sqlState(err))
		}
	}
	_, err = conn.Exec(ctx, "WITH more AS (UPDATE pg_statistic_ext_data SET "+empty+") DELETE FROM pg_statistic")
	var refused *pgconn.PgError
	switch {
	case err == nil:
		return oldStatistics{forgotten: true}, nil
	case !errors.As(err, &refused) || refused.Code != "42501":
		return oldStatistics{}, fmt.Errorf("masking: the statistics still hold values from production, because they could not be removed (%s)", sqlState(err))
	}
	// Asked before any ANALYZE, because that leaves this trace itself. The count of
	// rows is -1 until the first ANALYZE, and again after a TRUNCATE, which gives the
	// table another file. Before Postgres 14 it is 0 from the start, and every table counts.
	old := oldStatistics{perhaps: []uint32{}}
	if err := conn.QueryRow(ctx, `SELECT coalesce(array_agg(oid), '{}') FROM pg_class
		WHERE relkind IN ('r', 'p', 'm') AND NOT (reltuples = -1 AND relfilenode IN (0, oid))`).Scan(&old.perhaps); err != nil {
		return oldStatistics{}, fmt.Errorf("masking: reading which tables have statistics: %s", sqlState(err))
	}
	return old, nil
}

// oldStatistics is what became of the statistics taken from production's rows.
type oldStatistics struct {
	// forgotten says that they are removed.
	forgotten bool
	// perhaps are the tables that may have some, when they are not.
	perhaps []uint32
}

// keptStatistics lists the statistics that ANALYZE, as this role, did not take again:
// the table, the part of it, and why. No value is read, only whether an entry
// exists. It asks for every table and not only for those this run wrote, because the
// rows of any of them can have been deleted long ago. An entry that this role is not
// shown counts as there, unless its table was never analyzed: $1 are the others.
// Materialized views are left out unless $2, because they are asked about once filled. $3
// are the only tables asked about, or null for all.
// The columns matter to an owner as well: a cluster made before 14.12, 15.7 or 16.3
// keeps the view that hides extended statistics over a column its reader may not see.
//
// ANALYZE replaces an entry when it may read the table, finds a row for it, and its
// target is not 0. An entry over a tree of tables needs a table below and a row in
// one of them. Everything else stays as production left it.
const keptStatistics = `WITH RECURSIVE tables AS (
  SELECT c.oid, n.nspname, c.relname, c.relkind,
         c.relkind <> 'p' AND c.relispopulated AND c.reltuples > 0 AS rows, ` + mayAnalyze + ` AS may, pg_has_role(c.relowner, 'USAGE') AS owns, row_security_active(c.oid) AS filtered
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p', 'm') AND c.relpersistence <> 't' AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_toast'
), below AS (
  SELECT inhparent AS top, inhrelid AS member FROM pg_inherits
  UNION
  SELECT below.top, i.inhrelid FROM below JOIN pg_inherits i ON i.inhparent = below.member
), renewed AS (
  SELECT t.*, t.rows AS alone, EXISTS (SELECT 1 FROM below JOIN tables m ON m.oid IN (below.member, t.oid) WHERE below.top = t.oid AND m.rows AND m.may) AS together
  FROM tables t
), extended AS (
  SELECT e.oid, e.stxrelid, n.nspname, e.stxname,
         coalesce(to_jsonb(e) ->> 'stxstattarget', '-1') = '0'
         OR EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = e.stxrelid AND a.attnum = ANY (e.stxkeys::int2[]) AND a.attstattarget = 0) AS off
  FROM pg_statistic_ext e JOIN pg_namespace n ON n.oid = e.stxnamespace
), entries AS (
  SELECT t.oid, a.attname::text AS part, a.attstattarget = 0 AS off, s.inherited, true AS found
  FROM renewed t JOIN pg_stats s ON s.schemaname = t.nspname AND s.tablename = t.relname
  JOIN pg_attribute a ON a.attrelid = t.oid AND a.attname = s.attname
  WHERE ` + holdsValues + `
  UNION
  SELECT t.oid, 'the index ' || x.relname, a.attstattarget = 0, false, x.reltuples > 0
  FROM renewed t JOIN pg_index i ON i.indrelid = t.oid JOIN pg_class x ON x.oid = i.indexrelid JOIN pg_namespace n ON n.oid = x.relnamespace
  JOIN pg_stats s ON s.schemaname = n.nspname AND s.tablename = x.relname
  JOIN pg_attribute a ON a.attrelid = x.oid AND a.attname = s.attname
  WHERE ` + holdsValues + `
  UNION
  SELECT t.oid, 'the statistics ' || e.stxname, e.off, coalesce((to_jsonb(s) ->> 'inherited')::boolean, t.relkind = 'p'), true
  FROM renewed t JOIN extended e ON e.stxrelid = t.oid
  JOIN %s s ON s.statistics_schemaname = e.nspname AND s.statistics_name = e.stxname AND s.held
  UNION
  SELECT t.oid, hidden.part, hidden.off, t.relkind = 'p', true
  FROM renewed t, LATERAL (
    SELECT a.attname::text AS part, a.attstattarget = 0 AS off FROM pg_attribute a
    WHERE a.attrelid = t.oid AND a.attnum > 0 AND NOT a.attisdropped AND (t.filtered OR NOT has_column_privilege(t.oid, a.attnum, 'SELECT'))
    UNION ALL
    SELECT 'the index ' || x.relname, a.attstattarget = 0 FROM pg_index i JOIN pg_class x ON x.oid = i.indexrelid JOIN pg_attribute a ON a.attrelid = x.oid
    WHERE i.indrelid = t.oid AND i.indexprs IS NOT NULL AND NOT has_column_privilege(x.oid, a.attnum, 'SELECT')
    UNION ALL
    SELECT 'the statistics ' || e.stxname, e.off FROM extended e
    WHERE e.stxrelid = t.oid AND (NOT t.owns OR t.filtered OR EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = t.oid AND a.attnum > 0 AND NOT a.attisdropped AND NOT has_column_privilege(t.oid, a.attnum, 'SELECT')))
      AND NOT EXISTS (SELECT 1 FROM pg_stats_ext s WHERE s.statistics_schemaname = e.nspname AND s.statistics_name = e.stxname)) hidden
  WHERE t.oid = ANY ($1)
), judged AS (
  SELECT t.nspname || '.' || t.relname AS name, e.part,
         CASE WHEN NOT t.may THEN 'role' WHEN e.off THEN 'target'
              WHEN NOT (e.found AND CASE WHEN e.inherited THEN t.together ELSE t.alone END) THEN CASE WHEN t.relkind = 'm' THEN 'view' ELSE 'rows' END END AS why
  FROM entries e JOIN renewed t USING (oid) WHERE ($2 OR t.relkind <> 'm') AND ($3::oid[] IS NULL OR t.oid = ANY ($3))
)
SELECT name, string_agg(DISTINCT part, ', ' ORDER BY part), why FROM judged WHERE why IS NOT NULL GROUP BY name, why ORDER BY why, name`

// holdsValues says whether the entry s, about the column a, can hold a value of a row. One
// taken from a single row has only counts, and the session tables are left with such ones.
// The view does not show everything it knows of a range or of a type with an analysis of
// its own, so an entry about one of those always counts.
const holdsValues = `(s.most_common_vals IS NOT NULL OR s.histogram_bounds IS NOT NULL OR s.most_common_elems IS NOT NULL
    OR NOT EXISTS (SELECT 1 FROM pg_type y WHERE y.oid = a.atttypid
      AND y.typanalyze::oid IN (0, 'pg_catalog.array_typanalyze'::regproc::oid, 'pg_catalog.ts_typanalyze'::regproc::oid)))`

// mayAnalyze says whether ANALYZE does anything for this role on the table c: it
// passes over any other with a warning.
const mayAnalyze = `(pg_has_role(c.relowner, 'USAGE') OR (SELECT pg_has_role(datdba, 'USAGE') FROM pg_database WHERE datname = current_database())
  OR CASE WHEN current_setting('server_version_num')::int >= 170000 THEN has_table_privilege(c.oid, 'MAINTAIN') ELSE false END)`

// extendedStatistics are both views of extended statistics, with whether an entry
// holds anything. The one for expressions came with Postgres 14.
const extendedStatistics = `(SELECT statistics_schemaname, statistics_name, %s most_common_vals IS NOT NULL AS held FROM pg_stats_ext%s)`

// keptAdvice says for each reason why an entry stayed and what to do about it.
var keptAdvice = map[string]string{
	"role":   "because this role may not run ANALYZE there; run masking as the owner of the table or as a superuser",
	"target": "because ANALYZE passes over a statistics target of 0; raise it on the source (ALTER TABLE, INDEX or STATISTICS ... SET STATISTICS 100), or run masking as a superuser",
	"rows": "because ANALYZE keeps the old ones where it finds no row; on the source, set each column they are about to the type it already has " +
		"(ALTER TABLE ... ALTER COLUMN ... TYPE ...), which drops them, or create the table anew if it is empty, or run masking as a superuser",
	"view": "because ANALYZE keeps the old ones where it finds no row; run masking as a superuser, or, in a database that you can change, " +
		"drop the materialized view and create it again from the masked tables, which drops them",
}

// analyzeAgain takes the statistics from the masked rows. Where the old ones could
// not be removed first, it stops for each that ANALYZE did not take again. views says
// whether the materialized views are filled and count as well.
func analyzeAgain(ctx context.Context, conn *pgx.Conn, old oldStatistics, views bool) error {
	if _, err := conn.Exec(ctx, "ANALYZE"); err != nil {
		if old.forgotten && ctx.Err() == nil {
			return nil // No statistics are left, and a slower plan leaks nothing.
		}
		return fmt.Errorf("masking: the statistics still hold values from production, because ANALYZE did not finish (%s)", sqlState(err))
	}
	if old.forgotten {
		return nil
	}
	kept, err := keptOf(ctx, conn, old.perhaps, views, nil)
	if err != nil {
		return fmt.Errorf("masking: %w", err)
	}
	var says []string
	for _, why := range []string{"role", "target", "rows", "view"} {
		if len(kept[why]) > 0 {
			says = append(says, "the statistics of "+strings.Join(kept[why], ", ")+" can still hold values from production, "+keptAdvice[why])
		}
	}
	if len(says) > 0 {
		return fmt.Errorf("masking: %s", strings.Join(says, "; and "))
	}
	return nil
}

// branchAdvice is keptAdvice for a branch, whose sessions were removed after the masking.
var branchAdvice = map[string]string{
	"role":   "because this login may not run ANALYZE there. Use the owner of the table",
	"target": "because ANALYZE passes over a statistics target of 0. Raise it on the source (ALTER TABLE, INDEX or STATISTICS ... SET STATISTICS 100)",
	"rows":   nameItThere, "view": nameItThere,
}

const nameItThere = "because ANALYZE keeps the old ones where it finds no row. List every session table in auth.sessions by the name it has in production, " +
	"and make a new masked copy"

// renewStatisticsOf takes the statistics of these tables and views again, and is an error
// where an old value can be left or this login cannot see whether one is. A policy that
// binds the owner hides them, so its force is lifted meanwhile.
func renewStatisticsOf(ctx context.Context, conn *pgx.Conn, relations []uint32) error {
	fail := func(err error) error {
		return fmt.Errorf("the statistics of the planner can still hold real people's sessions, because they could not be taken again (%s)", sqlState(err))
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var names, forced []string
	if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(name), '{}'), coalesce(array_agg(name) FILTER (WHERE forced), '{}') FROM (
		SELECT format('%I.%I', n.nspname, c.relname) AS name, c.relforcerowsecurity AND row_security_active(c.oid) AND pg_has_role(c.relowner, 'USAGE') AS forced
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.oid = ANY ($1) AND c.relkind IN ('r', 'p', 'm') AND c.relpersistence <> 't' ORDER BY c.oid) r`, relations).Scan(&names, &forced); err != nil {
		return fail(err)
	}
	if len(names) == 0 {
		return nil
	}
	alter := func(how string) error {
		for _, name := range forced {
			if _, err := tx.Exec(ctx, "ALTER TABLE "+name+" "+how+" ROW LEVEL SECURITY"); err != nil {
				return fail(err)
			}
		}
		return nil
	}
	if err := alter("NO FORCE"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "ANALYZE "+strings.Join(names, ", ")); err != nil {
		return fail(err)
	}
	kept, err := keptOf(ctx, tx, relations, true, relations)
	if err != nil {
		return fail(err)
	}
	var says []string
	for _, why := range []string{"role", "target", "rows", "view"} {
		if len(kept[why]) > 0 {
			says = append(says, "the statistics of "+strings.Join(kept[why], ", ")+" can still hold real people's sessions, "+branchAdvice[why])
		}
	}
	if len(says) > 0 {
		return errors.New(strings.Join(says, ". And "))
	}
	if err := alter("FORCE"); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return nil
}

// reader is a connection or a transaction.
type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// keptOf runs keptStatistics, and gives for each reason the tables.
func keptOf(ctx context.Context, conn reader, perhaps []uint32, views bool, only []uint32) (map[string][]string, error) {
	var perSide, expressions bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'pg_catalog.pg_stats_ext'::regclass AND attname = 'inherited'),
		to_regclass('pg_catalog.pg_stats_ext_exprs') IS NOT NULL`).Scan(&perSide, &expressions); err != nil {
		return nil, fmt.Errorf("reading the statistics back: %s", sqlState(err))
	}
	inherited, more := "", ""
	if perSide {
		inherited = "inherited,"
	}
	if expressions {
		more = " UNION ALL SELECT statistics_schemaname, statistics_name, " + inherited + " null_frac IS NOT NULL FROM pg_stats_ext_exprs"
	}
	rows, err := conn.Query(ctx, fmt.Sprintf(keptStatistics, fmt.Sprintf(extendedStatistics, inherited, more)), perhaps, views, only)
	if err != nil {
		return nil, fmt.Errorf("reading the statistics back: %s", sqlState(err))
	}
	defer rows.Close()
	kept := map[string][]string{}
	for rows.Next() {
		var table, parts, why string
		if err := rows.Scan(&table, &parts, &why); err != nil {
			return nil, fmt.Errorf("reading the statistics back: %s", sqlState(err))
		}
		kept[why] = append(kept[why], table+" ("+parts+")")
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading the statistics back: %s", sqlState(err))
	}
	return kept, nil
}
