package insights

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// Counts is how often a database had run each statement at one moment.
//
// Two of them, read before and after the same steps, say what those steps made
// the application ask. The totals of a whole run do not. They hold the
// migrations, the masking scan and every minute one copy was up longer than the
// other, and none of that is the change.
type Counts struct {
	At         time.Time
	statements map[string]Query
	// hidden is how many calls came from database users whose statements this one
	// may not read.
	hidden int64
	// reset is when the server last forgot all its counts. It is zero when the
	// server cannot say, as before Postgres 14.
	reset  time.Time
	tables map[string]table
}

// table is what decides how much a statement on it has to read, besides the statement.
type table struct {
	// pages is its size, or less than zero when nobody can say.
	pages int64
	// served is how often it was analyzed or vacuumed. Both change how a query is run.
	served int64
}

// Work is what a database was asked between two Counts.
type Work struct {
	Took       time.Duration
	Statements map[string]Query
	// Idle is what it was asked at another time, while nobody used the application. It is
	// the work of a timer or a worker. It is not in Statements and counts for nothing.
	Idle   map[string]Query
	tables map[string]table
}

const (
	// countDepth is twice what a server remembers by default. A longer list was
	// cut, and a count taken from one that was cut can be anything.
	countDepth = 10000
	// besideMinCalls is how many more calls count as more. A cache or a page that
	// asks again moves a count by a few, and a query for every row of a list moves
	// it by as many rows as a page shows.
	besideMinCalls = 10
	// besideShown is how many statements one report names, as many as a report
	// compared with a saved baseline looks at.
	besideShown = 20
	// besideReads is how many times as much a statement has to read each time, and
	// besideMinBlocks how many blocks more that must be.
	//
	// Both were measured on Postgres 17. The same rows by another plan are 2 times as
	// many blocks, and a table that only one side vacuumed is up to 7. A query for one
	// row that loses its index goes from 3 blocks to 91 in a table of 5,000 rows, and to
	// 375 with 20,000. So 10 times is a lost index, and under 100 blocks more, which is
	// less than a megabyte, nobody waits.
	besideReads     = 10
	besideMinBlocks = 100
	// besideClear is how many more calls are worth a question, as many as a list of a
	// hundred rows makes. besideAsked is how many statements are asked about at once.
	besideClear = 100
	besideAsked = 3
)

// ReadCounts reads how often this database has run each statement so far.
func ReadCounts(ctx context.Context, conn *pgx.Conn, at time.Time) (Counts, error) {
	installErr := installStatementStatistics(ctx, conn)
	rows, err := conn.Query(ctx, `
SELECT query, sum(calls)::bigint, sum(total_exec_time)::float8,
       sum(shared_blks_hit + shared_blks_read)::bigint
FROM pg_stat_statements
WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
  AND strpos(query, '/* af_own_password */') = 0
GROUP BY query
LIMIT $1`, countDepth+1)
	if err != nil {
		return Counts{}, errors.New(statementStatisticsUnavailable(err, installErr))
	}
	recorded, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Query, error) {
		var q Query
		return q, row.Scan(&q.Text, &q.Calls, &q.TotalMs, &q.Blocks)
	})
	if err != nil {
		return Counts{}, errors.New(statementStatisticsUnavailable(err, installErr))
	}
	c, err := countsOf(recorded, at)
	if err != nil {
		return Counts{}, err
	}
	if err := conn.QueryRow(ctx, "SELECT stats_reset FROM pg_stat_statements_info").Scan(&c.reset); err != nil {
		c.reset = time.Time{}
	}
	c.tables, err = readTables(ctx, conn)
	return c, err
}

// readTables is the state of every table by its name. Two of one name count as one. A
// view or a table in parts has no size of its own, so nobody can say what is under it.
func readTables(ctx context.Context, conn *pgx.Conn) (map[string]table, error) {
	rows, err := conn.Query(ctx, `
SELECT lower(c.relname),
       CASE WHEN bool_and(c.relkind IN ('r', 'm')) THEN coalesce(sum(pg_relation_size(c.oid)), 0) / 8192 ELSE -1 END::bigint,
       coalesce(sum(s.analyze_count + s.autoanalyze_count + s.vacuum_count + s.autovacuum_count), 0)::bigint
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_stat_all_tables s ON s.relid = c.oid
WHERE c.relkind IN ('r', 'm', 'p', 'v', 'f') AND n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%'
GROUP BY 1`)
	if err != nil {
		return nil, errors.New("the sizes of the tables could not be read")
	}
	out := map[string]table{}
	var name string
	var t table
	_, err = pgx.ForEachRow(rows, []any{&name, &t.pages, &t.served}, func() error {
		out[name] = t
		return nil
	})
	if err != nil {
		return nil, errors.New("the sizes of the tables could not be read")
	}
	return out, nil
}

func countsOf(recorded []Query, at time.Time) (Counts, error) {
	if len(recorded) > countDepth {
		return Counts{}, fmt.Errorf("the database recorded more than %d statements", countDepth)
	}
	c := Counts{At: at, statements: map[string]Query{}}
	for _, q := range recorded {
		if strings.HasPrefix(q.Text, "<insufficient privilege>") {
			c.hidden += q.Calls
			continue
		}
		q.Text = redact.PostgresStatement(q.Text)
		key := shapeOf(q.Text)
		if !explainable(key) || catalogRead.MatchString(key) {
			continue
		}
		sum, seen := c.statements[key]
		if !seen {
			sum.Text = compactStatement(q.Text)
		}
		sum.Calls += q.Calls
		sum.TotalMs += q.TotalMs
		sum.Blocks += q.Blocks
		c.statements[key] = sum
	}
	return c, nil
}

// Since is what was asked after an earlier reading. Counts only grow, so one that
// went down was reset, or dropped to make room, and then nobody can say.
func (c Counts) Since(earlier Counts) (Work, error) {
	w := Work{Took: c.At.Sub(earlier.At), Statements: map[string]Query{}, tables: map[string]table{}}
	// Whoever made the copy asked something too. Only what was asked meanwhile can
	// be the application's.
	if c.hidden > earlier.hidden {
		return Work{}, errors.New("this database user may not read the queries that another user ran")
	}
	dropped := errors.New("the database dropped some of its query counts while the tasks ran")
	// A new copy has no counts yet that could go down. Only the time tells it.
	if !c.reset.Equal(earlier.reset) {
		return Work{}, dropped
	}
	for key, before := range earlier.statements {
		if c.statements[key].Calls < before.Calls {
			return Work{}, dropped
		}
	}
	for key, q := range c.statements {
		q.Calls -= earlier.statements[key].Calls
		q.TotalMs -= earlier.statements[key].TotalMs
		q.Blocks -= earlier.statements[key].Blocks
		if q.Calls > 0 {
			w.Statements[key] = q
		}
	}
	for name, t := range c.tables {
		if was, there := earlier.tables[name]; !there || !t.like(was) {
			t.pages = -1
		}
		w.tables[name] = t
	}
	return w, nil
}

// like is whether a statement has as much to read in one table as in the other.
func (t table) like(o table) bool {
	small, large := min(t.pages, o.pages), max(t.pages, o.pages)
	return small >= 0 && t.served == o.served && large <= small+small/4+10
}

// likeTables is whether every table that a statement names is alike on both sides. Each
// word counts that is the name of one, so no way to write a list of tables is missed.
func (w Work) likeTables(base Work, statement string) bool {
	found := false
	for _, name := range word.FindAllString(strings.ToLower(statement), -1) {
		now, here := w.tables[name]
		was, there := base.tables[name]
		if !here && !there {
			continue
		}
		if here != there || !now.like(was) {
			return false
		}
		found = true
	}
	return found
}

// readsMore is a statement that reads many times as much of the database each time as
// the one it was on the base. Blocks do not depend on the speed of the machine, and one
// from memory counts like one from disk, so an empty cache changes nothing.
//
// The total has to grow as well. One query for a hundred rows reads more than one for a
// single row, and a change that puts it in the place of a loop made things better.
func (w Work) readsMore(base Work, key, old string) (Change, bool) {
	now, was := w.Statements[key], base.Statements[old]
	if now.Calls == 0 || was.Calls == 0 || now.Blocks < besideReads*was.Blocks {
		return Change{}, false
	}
	c := Change{Text: now.Text, Before: float64(was.Blocks) / float64(was.Calls), After: float64(now.Blocks) / float64(now.Calls)}
	c.Factor = c.After / max(c.Before, 1)
	return c, c.Factor >= besideReads && c.After-c.Before >= besideMinBlocks && w.likeTables(base, old+" "+key)
}

// MoreThan names the statements that ran far more often than on the base.
//
// Only counts are compared, and never times: the two copies shared one machine,
// or ran while it was differently busy. What also ran while nobody used the
// application goes on by itself, so a copy that was up for longer asks it more often.
// A timer can also go off once more in one of them, so that has to more than double.
func (w Work) MoreThan(base Work, factor float64) Diff {
	longer := 1.0
	if base.Took > 0 {
		longer = max(1, float64(w.Took)/float64(base.Took))
	}
	// Adding a column to a query makes it another statement. It is compared with the
	// ones that are gone and did the same to the same tables.
	gone, left, came := map[string]int64{}, map[string][]string{}, map[string]int{}
	for key, q := range base.Statements {
		if about := aboutOf(key); w.Statements[key].Calls+w.Idle[key].Calls == 0 {
			gone[about] += q.Calls
			left[about] = append(left[about], key)
		}
	}
	isNew := func(key string) bool { return base.Statements[key].Calls == 0 }
	for key := range w.Statements {
		if isNew(key) {
			came[aboutOf(key)]++
		}
	}
	// The smallest first, so that a loop does not take what a renamed query needs.
	keys := slices.SortedFunc(maps.Keys(w.Statements), func(a, b string) int {
		return cmp.Or(cmp.Compare(w.Statements[a].Calls, w.Statements[b].Calls), strings.Compare(a, b))
	})
	var diff Diff
	for _, key := range keys {
		q := w.Statements[key]
		// What a statement was before is only known when no other one can be it.
		old, about := key, aboutOf(key)
		if isNew(key) && about != "" && len(left[about]) == 1 && came[about] == 1 {
			old = left[about][0]
		}
		if c, more := w.readsMore(base, key, old); more {
			diff.Heavier = append(diff.Heavier, c)
		}
		calls, before, scale, least := q.Calls, base.Statements[key].Calls, 1.0, factor
		if w.Idle[key].Calls > 0 {
			scale, least = longer, max(factor, 2.01)
		}
		if before == 0 && about != "" {
			before = min(gone[about], calls)
			gone[about] -= before
		}
		after, expected := float64(calls), float64(before)*scale
		if after-expected < besideMinCalls || after < expected*least {
			continue
		}
		if before == 0 {
			diff.NewQueries = append(diff.NewQueries, q)
			continue
		}
		diff.Busier = append(diff.Busier, Change{Text: q.Text, Before: float64(before), After: after, Factor: after / float64(before)})
	}
	slices.SortFunc(diff.NewQueries, func(a, b Query) int {
		if a.Calls != b.Calls {
			return int(b.Calls - a.Calls)
		}
		return strings.Compare(a.Text, b.Text)
	})
	slices.SortFunc(diff.Busier, func(a, b Change) int {
		if more := (b.After - b.Before) - (a.After - a.Before); more != 0 {
			return int(more)
		}
		return strings.Compare(a.Text, b.Text)
	})
	slices.SortFunc(diff.Heavier, func(a, b Change) int {
		return cmp.Or(cmp.Compare(b.After-b.Before, a.After-a.Before), strings.Compare(a.Text, b.Text))
	})
	diff.Heavier = diff.Heavier[:min(len(diff.Heavier), besideShown)]
	diff.Busier = diff.Busier[:min(len(diff.Busier), besideShown)]
	diff.NewQueries = diff.NewQueries[:min(len(diff.NewQueries), besideShown-len(diff.Busier))]
	return diff
}

// Clear parts what is worth a question from the rest: the few that weigh the most, and
// never a statement that ran a little more often.
func (d Diff) Clear() (clear, rest Diff) {
	room := besideAsked
	part := func(all []Change, enough func(Change) bool) (yes, no []Change) {
		for _, c := range all {
			if room > 0 && enough(c) {
				yes, room = append(yes, c), room-1
			} else {
				no = append(no, c)
			}
		}
		return yes, no
	}
	clear.Heavier, rest.Heavier = part(d.Heavier, func(Change) bool { return true })
	clear.Busier, rest.Busier = part(d.Busier, func(c Change) bool { return c.After-c.Before >= besideClear })
	for _, q := range d.NewQueries {
		if room > 0 && q.Calls >= besideClear {
			clear.NewQueries, room = append(clear.NewQueries, q), room-1
		} else {
			rest.NewQueries = append(rest.NewQueries, q)
		}
	}
	return clear, rest
}

var (
	word       = regexp.MustCompile(`\w+`)
	sqlComment = regexp.MustCompile(`(?s)/\*.*?\*/|--[^\n]*`)
	sqlValue   = regexp.MustCompile(`\$\d+|'(?:[^']|'')*'|\b\d+(?:\.\d+)?\b`)
	valueList  = regexp.MustCompile(`\?(?:\s*,\s*\?)+`)
	// The tables a statement names, which it keeps when somebody adds a column.
	tableName = regexp.MustCompile(`(?i)\b(?:from|join|into|update)\s+(?:only\s+)?([\w."]+)`)
	rowList   = regexp.MustCompile(`\(\?\)(?:\s*,\s*\(\?\))+`)
	// A driver reads the catalog once for each connection, and how many connections
	// a pool opens is not something the change decided.
	// Our own invariants are asked of the change only. invariant.StatementMark names them.
	catalogRead = regexp.MustCompile(`(?i)\bpg_|\binformation_schema\b|\baf_invariant\b`)
)

// shapeOf is what a statement is matched by on the two sides.
//
// Not the queryid. It is made from the ids of the tables, and a table that a
// migration made has another id in each copy. The ids also differ for each length
// of an IN list, and a loader that batches does not send the same lengths twice.
func shapeOf(text string) string {
	s := sqlComment.ReplaceAllString(text, " ")
	s = sqlValue.ReplaceAllString(s, "?")
	s = valueList.ReplaceAllString(s, "?")
	s = rowList.ReplaceAllString(s, "(?)")
	return strings.Join(strings.Fields(s), " ")
}

// aboutOf is what a statement does and to which tables, or nothing without a table.
func aboutOf(shape string) string {
	var tables []string
	for _, m := range tableName.FindAllStringSubmatch(shape, -1) {
		tables = append(tables, strings.ToLower(strings.ReplaceAll(m[1], `"`, "")))
	}
	if len(tables) == 0 {
		return ""
	}
	slices.Sort(tables)
	verb, _, _ := strings.Cut(shape, " ")
	return strings.ToLower(verb) + " " + strings.Join(slices.Compact(tables), " ")
}
