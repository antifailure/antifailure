package insights

import (
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTakes_WhatAStatementStops(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]Stops{
		`CREATE INDEX i ON public.orders (a)`:                                       StopsWrites,
		`CREATE UNIQUE INDEX IF NOT EXISTS i ON "orders" (a)`:                       StopsWrites,
		`CREATE INDEX CONCURRENTLY i ON orders (a)`:                                 "",
		`REINDEX TABLE CONCURRENTLY orders`:                                         "",
		`ALTER TABLE ONLY public.orders ADD COLUMN a int`:                           StopsAll,
		`ALTER TABLE orders VALIDATE CONSTRAINT c`:                                  "",
		`ALTER TABLE users ADD COLUMN orders int`:                                   "",
		`ALTER TABLE orders ADD CONSTRAINT f FOREIGN KEY (a) REFERENCES users (id)`: StopsWrites,
		`ALTER TABLE items ADD CONSTRAINT f FOREIGN KEY (a) REFERENCES orders (id)`: StopsWrites,
		`CREATE TABLE items (o int REFERENCES orders)`:                              StopsWrites,
		`UPDATE orders SET a = 1`:                                                   StopsRows,
		`WITH x AS (SELECT 1) UPDATE orders SET a = 1`:                              StopsRows,
		`INSERT INTO orders SELECT 1`:                                               "",
		`SELECT * FROM orders`:                                                      "",
		`DROP TABLE orders`:                                                         StopsAll,
	} {
		require.Equal(t, want, takes(tokens(sql), "orders"), sql)
	}
}

func TestSafeForm_OnlyWhereItIsRight(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		sql         string
		major       int
		partitioned bool
		say         string
	}{
		{"CREATE INDEX i ON o (a)", 17, false, "CREATE INDEX CONCURRENTLY"},
		{"CREATE INDEX i ON o (a)", 17, true, "ON ONLY"},
		{"REINDEX TABLE o", 11, false, ""},
		{"REINDEX TABLE o", 12, false, "CONCURRENTLY"},
		{"ALTER TABLE o ALTER COLUMN a SET NOT NULL", 11, false, ""},
		{"ALTER TABLE o ALTER COLUMN a SET NOT NULL", 12, false, "CHECK (a IS NOT NULL) NOT VALID"},
		{"ALTER TABLE o ADD CONSTRAINT c CHECK (a > 0)", 17, false, "NOT VALID"},
		{"ALTER TABLE o ADD CONSTRAINT c FOREIGN KEY (a) REFERENCES u (id)", 17, false, "NOT VALID"},
		{"ALTER TABLE o ADD CONSTRAINT c FOREIGN KEY (a) REFERENCES u (id) NOT VALID", 17, false, ""},
		{"ALTER TABLE o ADD CONSTRAINT c FOREIGN KEY (a) REFERENCES u (id)", 17, true, ""},
		{"ALTER TABLE o ADD CONSTRAINT c UNIQUE (a)", 17, false, "USING INDEX"},
		{"ALTER TABLE o ADD CONSTRAINT c PRIMARY KEY (a)", 17, false, ""},
		{"ALTER TABLE o ALTER COLUMN a SET NOT NULL, ALTER COLUMN b SET NOT NULL", 17, false, ""},
		{"ALTER TABLE o ADD COLUMN x int, ALTER COLUMN a TYPE bigint", 17, false, "new type"},
		{"ALTER TABLE o ADD COLUMN k uuid DEFAULT gen_random_uuid()", 17, false, "without a default"},
		{"ALTER TABLE o ADD COLUMN k int DEFAULT 5", 17, false, ""},
		{"ALTER TABLE o ADD COLUMN k int GENERATED ALWAYS AS (a * 2) STORED", 17, false, ""},
		{"ALTER TABLE o SET UNLOGGED", 17, false, ""},
		{"DROP TABLE o", 17, false, ""},
	} {
		got := safeForm(tokens(c.sql), c.major, c.partitioned, Wait{MS: 1000}, 1000)
		if c.say == "" {
			require.Empty(t, got, c.sql)
		} else {
			require.Contains(t, got, c.say, c.sql)
		}
	}
	index := tokens("CREATE INDEX i ON o (a)")
	require.NotContains(t, safeForm(index, 17, false, Wait{MS: 1000, Kept: true}, 490), "CONCURRENTLY", "the index was quick")
	require.NotContains(t, safeForm(index, 17, false, Wait{MS: 1000, QueuedMS: 900}, 100), "CONCURRENTLY", "the index was quick")
}

func TestSafeForm_BothWhenTheStatementWasSlowToo(t *testing.T) {
	t.Parallel()
	for say, w := range map[string]Wait{"migration of its own": {MS: 9000, Kept: true}, "lock_timeout": {MS: 9000, QueuedMS: 8000}} {
		both := safeForm(tokens("CREATE INDEX i ON o (a)"), 17, false, w, 900)
		require.Contains(t, both, say)
		require.Contains(t, both, "CREATE INDEX CONCURRENTLY")
	}
}

func TestShown_HasNoValue(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]string{
		`UPDATE t SET a = 'zed', b = E'z\'ed' WHERE id = 4711`: `UPDATE t SET a = '...', b = E'...' WHERE id = ?`,
		`DO $x$ BEGIN PERFORM 'zed'; END $x$`:                  `DO '...'`,
		`/* zed */ ALTER TABLE t ADD c varchar(64) -- zed`:     `ALTER TABLE t ADD c varchar(64)`,
		`ALTER TABLE t ADD c text DEFAULT 'zed'`:               `ALTER TABLE t ADD c text DEFAULT '...'`,
		`SELECT "a1" FROM t WHERE x = $1 AND y = 12.5`:         `SELECT "a1" FROM t WHERE x = $1 AND y = ?`,
		`ALTER TABLE t ADD c text; UPDATE t SET c = 'zed'`:     `ALTER TABLE t ADD c text`,
	} {
		require.Equal(t, want, shown(sql))
	}
}

func TestPlace_FileAndLine(t *testing.T) {
	t.Parallel()
	const sql = "ALTER TABLE orders ADD COLUMN x text"
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	for name, c := range map[string]struct {
		files     fstest.MapFS
		changed   []string
		migration string
		at        string
	}{
		"sql":               {files: fstest.MapFS{"db/1.sql": file("SELECT 1;\n\nalter table orders -- why\n  ADD COLUMN x text;")}, at: "db/1.sql, line 3"},
		"in a program":      {files: fstest.MapFS{"app/m.py": file("x = 1\nop.execute(\"ALTER TABLE orders ADD COLUMN x text\")")}, at: "app/m.py, line 2"},
		"two files":         {files: fstest.MapFS{"db/1.sql": file(sql), "db/2.sql": file(sql)}},
		"two, one changed":  {files: fstest.MapFS{"db/1.sql": file(sql), "db/2.sql": file(sql)}, changed: []string{"db/2.sql"}, at: "db/2.sql, line 1"},
		"two, one ran":      {files: fstest.MapFS{"db/1.sql": file(sql), "db/2.sql": file(sql)}, migration: "2.sql", at: "db/2.sql, line 1"},
		"the folder ran":    {files: fstest.MapFS{"m/a/migration.sql": file(sql), "m/b/migration.sql": file(sql)}, migration: "b", at: "m/b/migration.sql, line 1"},
		"twice in one file": {files: fstest.MapFS{"db/1.sql": file(sql + ";\n" + sql)}, at: "db/1.sql"},
		"installed package": {files: fstest.MapFS{"node_modules/p/1.sql": file(sql)}},
		"nowhere":           {files: fstest.MapFS{"db/1.sql": file("SELECT 1")}},
		"a longer one":      {files: fstest.MapFS{"db/1.sql": file(sql + "_two")}},
	} {
		waits := []Wait{{raw: sql, Migration: c.migration}}
		Place(c.files, waits, c.changed)
		require.Equal(t, c.at, waits[0].At(), name)
	}
}

// Somebody can set the clock of the server forward while a migration runs.
func TestSpan_IsNeverLongerThanThisProcessSaw(t *testing.T) {
	t.Parallel()
	now := time.Now()
	s := span{from: now, to: now.Add(time.Hour), since: now, until: now.Add(time.Second)}
	require.InDelta(t, 1000, s.ms(), 1)
	s.to, s.until = now.Add(time.Second), now.Add(time.Hour)
	require.InDelta(t, 1000, s.ms(), 1)
}

func TestNameRan_SaysWhichMigrationsRanWhenNobodyFoundTheLine(t *testing.T) {
	t.Parallel()
	waits := []Wait{{Table: "orders", Statement: "ALTER TABLE orders"}}
	nameRan(waits, map[string]bool{"1": true}, map[string]bool{"1": true, "20260101_b": true, "20250101_a": true})
	require.Contains(t, waits[0].Detail(), "These migrations ran: 20250101_a, 20260101_b.")
	waits[0].Path = "db/2.sql"
	require.NotContains(t, waits[0].Detail(), "These migrations ran")
}

func TestWaitLog_NothingIsNotNobodyWhenNoLookWorked(t *testing.T) {
	t.Parallel()
	require.Nil(t, (&waitLog{}).result(nil))
	require.Equal(t, []Wait{}, (&waitLog{looked: true}).result(nil))
}

func TestLintLeft_AWaitSpeaksForItsStatement(t *testing.T) {
	t.Parallel()
	const sql = "CREATE INDEX i ON orders (note)"
	r := Rehearsal{
		Lint: []LintFinding{
			{Rule: RuleIndexNotConcurrent, Migration: "1.sql", Statement: sql},
			{Rule: RuleNoLockTimeout, Migration: "1.sql", Statement: sql},
			{Rule: RuleNoLockTimeout, Migration: "1.sql", Statement: sql, others: true},
			{Rule: RuleIndexNotConcurrent, Migration: "2.sql", Statement: sql},
			{Rule: RuleTruncate, Migration: "1.sql", Statement: sql},
		},
		Waits: []Wait{{Table: "orders", MS: 900, Migration: "1.sql", raw: sql, Fix: "x"}},
	}
	require.Equal(t, r.Lint[2:], r.LintLeft())
	r.Waits[0].MS = 90
	require.Equal(t, r.Lint, r.LintLeft(), "nobody had to wait for long")
}

func TestLint_ALockTimeoutOfTwoStatementsIsNotFolded(t *testing.T) {
	t.Parallel()
	one, _ := lintLockTimeout(Split("1.sql", "CREATE INDEX i ON a (b)"), Schema{})
	require.False(t, one.others)
	two, _ := lintLockTimeout(Split("1.sql", "CREATE INDEX i ON a (b); ALTER TABLE c ADD x int"), Schema{})
	require.True(t, two.others)
	require.Contains(t, two.Statement, "CREATE INDEX")
}

// lasted is a span of so many milliseconds.
func lasted(ms int) span {
	now := time.Now()
	end := now.Add(time.Duration(ms) * time.Millisecond)
	return span{from: now, to: end, since: now, until: end}
}

func logOf(held ...*tableHeld) *waitLog {
	w := &waitLog{looked: true, major: 17, held: map[[2]string]*tableHeld{}, before: map[string]tableBefore{}}
	for _, h := range held {
		h.txn = "1"
		w.held[[2]string{h.txn, h.table}] = h
		w.before[h.table] = tableBefore{rows: 5}
	}
	return w
}

// CREATE INDEX for ten seconds and then a CHECK of 600 ms in the same transaction.
func TestResult_AShortStrongLockDoesNotHideALongOne(t *testing.T) {
	t.Parallel()
	const index = "CREATE INDEX i ON orders (a)"
	got := logOf(&tableHeld{table: "orders", writes: lasted(10600), held: lasted(10600), all: lasted(600),
		took: map[Stops]string{StopsWrites: index, StopsAll: "ALTER TABLE orders ADD CHECK (a > 0)"}}).result(nil)
	require.Len(t, got, 1)
	require.Equal(t, "Nobody can change orders for at least 10.6s while this change runs.", got[0].Title())
	require.InDelta(t, 10600, got[0].HeldMS, 1)
	require.Equal(t, index, got[0].Statement)
	require.Contains(t, got[0].Detail(), "For 600ms of that time nobody could read it either.")
}

func TestResult_APartitionLockedLongerThanItsTableIsKept(t *testing.T) {
	t.Parallel()
	of := func(table int) []Wait {
		return logOf(&tableHeld{table: "log", all: lasted(table), writes: lasted(table), held: lasted(table)},
			&tableHeld{table: "log_a", root: "log", writes: lasted(10000), held: lasted(10000)}).result(nil)
	}
	require.Len(t, of(600), 2)
	require.Equal(t, "log_a", of(600)[0].Table)
	require.Len(t, of(9900), 1)
	require.Equal(t, "log", of(9900)[0].Table)
}

func TestResult_TheLimitIsForAllTheTimeWithoutWrites(t *testing.T) {
	t.Parallel()
	got := logOf(&tableHeld{table: "orders", all: lasted(1950), writes: lasted(2050), held: lasted(2050)}).result(nil)
	require.Equal(t, StopsAll, got[0].Stops)
	require.InDelta(t, 1950, got[0].MS, 1, "nobody saw it unreadable for longer")
	require.InDelta(t, 2050, got[0].HeldMS, 1)
}

func TestExplain_OnlyTheStatementThatItCanOnlyBe(t *testing.T) {
	t.Parallel()
	const add, index, sleep = "ALTER TABLE orders ADD COLUMN x text", "CREATE INDEX i ON orders (x)", "SELECT pg_sleep(2)"
	timing := func(raw string) StatementTiming { return StatementTiming{Migration: "1.sql", raw: raw} }
	long := add + "; SELECT '" + strings.Repeat("x", serverKeeps) + "'"
	for name, c := range map[string]struct {
		took      string
		ran       []StatementTiming
		statement string
		during    string
	}{
		"one statement":              {add, nil, add, ""},
		"one of a text":              {sleep + "; " + add, nil, add, ""},
		"two of a text":              {add + "; ALTER TABLE orders ADD COLUMN y text", nil, "", ""},
		"a text that was cut":        {long, nil, "", ""},
		"the whole of it is known":   {long, []StatementTiming{timing(long)}, add, ""},
		"it ran before":              {sleep, []StatementTiming{timing(add), timing(sleep)}, add, sleep},
		"two ran before":             {sleep, []StatementTiming{timing(add), timing(add + "2"), timing(sleep)}, "", sleep},
		"another migration":          {sleep, []StatementTiming{{Migration: "0.sql", raw: add}, timing(sleep)}, "", sleep},
		"a later one is not blamed":  {sleep, []StatementTiming{timing(add)}, "", sleep},
		"nobody knows what ran":      {sleep, nil, "", sleep},
		"too weak to stop a reading": {index, nil, "", index},
	} {
		h := &tableHeld{table: "orders", all: lasted(2000), writes: lasted(2000), held: lasted(2000),
			took: map[Stops]string{StopsAll: c.took}, running: map[string]*span{c.took: ptr(lasted(2000))}}
		w := logOf(h).result(c.ran)[0]
		require.Equal(t, shown(c.statement), w.Statement, name)
		if c.statement == "" {
			require.Empty(t, w.Fix, name)
			require.Empty(t, w.raw, name)
			require.NotContains(t, w.Detail(), "The statement is", name)
			if c.during != "" {
				require.Contains(t, w.Detail(), "The lock was held while this ran: "+shown(c.during), name)
			}
		}
		if len(c.ran) > 0 && w.Migration != "" {
			require.Contains(t, w.Detail(), "It is in the migration 1.sql", name)
		}
	}
}

func ptr(s span) *span { return &s }

// The parent of the key has partitions and the table that changes has none.
func TestExplain_PartitionsOfTheTableThatIsChanged(t *testing.T) {
	t.Parallel()
	const key = "ALTER TABLE orders ADD CONSTRAINT f FOREIGN KEY (a) REFERENCES users (id)"
	w := logOf(&tableHeld{table: "users", writes: lasted(900), held: lasted(900), took: map[Stops]string{StopsWrites: key}, running: map[string]*span{key: ptr(lasted(900))}})
	w.before["users"] = tableBefore{partitioned: true}
	require.Contains(t, w.result(nil)[0].Fix, "NOT VALID")
	w.before["orders"] = tableBefore{partitioned: true}
	require.Empty(t, w.result(nil)[0].Fix)
}

// A text of three statements that ran for two seconds says nothing about the ALTER in it.
func TestExplain_TheTimeOfATextIsNotTheTimeOfOneStatement(t *testing.T) {
	t.Parallel()
	const add = "ALTER TABLE orders ADD COLUMN x text"
	of := func(text string) Wait {
		return logOf(&tableHeld{table: "orders", all: lasted(2000), writes: lasted(2000), held: lasted(2000),
			took: map[Stops]string{StopsAll: text}, running: map[string]*span{text: ptr(lasted(2000))}}).result(nil)[0]
	}
	require.False(t, of(add).Kept)
	require.True(t, of(add+"; SELECT pg_sleep(2)").Kept, "the ALTER itself is quick")
}

func TestExplain_NothingWithoutAdvice(t *testing.T) {
	t.Parallel()
	of := func(fix string) string {
		return Rehearsal{Lint: []LintFinding{{Rule: RuleSetNotNull, Detail: "d", Fix: fix, Statement: "s"}}}.Explain()
	}
	require.Contains(t, of("x"), "Instead: x")
	require.NotContains(t, of(""), "Instead:")
}

func TestWaitsText_HasNothingThatATerminalObeys(t *testing.T) {
	t.Parallel()
	const bad = "\x1b[2J"
	got := WaitsText([]Wait{{Table: "orders" + bad, Stops: StopsAll, MS: 900, Statement: "ALTER TABLE \"a" + bad + "\"", Fix: "CHECK (" + bad + ")"}})
	require.NotContains(t, got, "\x1b")
	require.Equal(t, 3, strings.Count(got, " [2J"), "the text itself stays")
}
