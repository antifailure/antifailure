package insights

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Rule names one way a migration that succeeds in review takes production
// down. Every rule has a rationale and a fix, both carried on the finding,
// because a lint that says "unsafe" and stops is a lint people disable.
type Rule string

const (
	// RuleNotNullNoDefault is a NOT NULL column added with no default.
	RuleNotNullNoDefault Rule = "not_null_without_default"
	// RuleAlterColumnType is a type change that rewrites the table.
	RuleAlterColumnType Rule = "alter_column_type"
	// RuleIndexNotConcurrent is CREATE INDEX without CONCURRENTLY.
	RuleIndexNotConcurrent Rule = "index_not_concurrent"
	// RuleForeignKeyNotValid is a foreign key added without NOT VALID.
	RuleForeignKeyNotValid Rule = "foreign_key_not_valid"
	// RuleRenameColumnInUse is renaming a column something still reads.
	RuleRenameColumnInUse Rule = "rename_column_in_use"
	// RuleDropColumnInView is dropping a column a view still selects.
	RuleDropColumnInView Rule = "drop_column_in_view"
	// RuleNoLockTimeout is a migration that takes a blocking lock with no
	// lock_timeout set, so a lock wait becomes an outage.
	RuleNoLockTimeout Rule = "no_lock_timeout"
	// RuleSetNotNull is SET NOT NULL on a column that already exists.
	RuleSetNotNull Rule = "set_not_null_existing_column"
	// RuleCheckNotValid is a CHECK constraint added without NOT VALID.
	RuleCheckNotValid Rule = "check_constraint_not_valid"
	// RuleUniqueConstraint is ADD CONSTRAINT ... UNIQUE, which builds its
	// index in place.
	RuleUniqueConstraint Rule = "unique_constraint_builds_index"
	// RuleBackfillWithDDL is a backfill in the same transaction as the schema
	// change it belongs to.
	RuleBackfillWithDDL Rule = "backfill_in_ddl_transaction"
	// RuleDropIndexNotConcurrent is DROP INDEX without CONCURRENTLY.
	RuleDropIndexNotConcurrent Rule = "drop_index_not_concurrent"
	// RuleReindexNotConcurrent is REINDEX without CONCURRENTLY.
	RuleReindexNotConcurrent Rule = "reindex_not_concurrent"
	// RuleVacuumFull is VACUUM FULL, which rewrites the table offline.
	RuleVacuumFull Rule = "vacuum_full"
	// RuleCluster is CLUSTER, which rewrites the table offline.
	RuleCluster Rule = "cluster"
	// RuleDropTable is dropping a table.
	RuleDropTable Rule = "drop_table"
	// RuleTruncate is truncating a table.
	RuleTruncate Rule = "truncate"
	// RuleTableRewrite is a new column with a value of its own for every row,
	// which writes the whole table again.
	RuleTableRewrite Rule = "rewrites_table"
)

// AllRules is every rule, in the order the documentation lists them. Kept so
// the catalogue and the code cannot drift: TestEveryRuleIsInAllRules walks it
// against the constants, and tools/lintcheck walks the constants against
// lintcatalog.yaml.
func AllRules() []Rule {
	return []Rule{
		RuleNoLockTimeout,
		RuleNotNullNoDefault, RuleSetNotNull, RuleAlterColumnType,
		RuleIndexNotConcurrent, RuleDropIndexNotConcurrent, RuleReindexNotConcurrent,
		RuleForeignKeyNotValid, RuleCheckNotValid, RuleUniqueConstraint,
		RuleBackfillWithDDL,
		RuleRenameColumnInUse, RuleDropColumnInView,
		RuleVacuumFull, RuleCluster, RuleDropTable, RuleTruncate, RuleTableRewrite,
		// The database-security rules, declared in lint_security.go. They are
		// listed here because the findings machinery, the catalogue guard and
		// the identifier stamping all walk AllRules; they route to their own
		// policy key at the gate, not to migration_lint.
		RuleRLSDisabled, RuleRLSPolicyPermissive, RuleBroadGrant,
		RuleTenantColumnRemoved, RuleDBRolePrivBroadened,
	}
}

// LintFinding is one statement a rule objected to.
type LintFinding struct {
	// ID is the stable identifier, LINT-004 and its kind. It is assigned once
	// and never reused, and it is what a filter or a suppression should match
	// on. Rule beside it is prose: rules are renamed as they sharpen, and a
	// name that cannot be improved is a rule that cannot be improved.
	ID   FindingID `json:"id"`
	Rule Rule      `json:"rule"`
	// Migration and Statement locate it in the repository.
	Migration string `json:"migration"`
	Statement string `json:"statement"`
	// Table is what it touches, and Rows is how many rows that table holds on
	// the branch. Rows is what turns "this rewrites the table" from a note
	// into an outage, so it is on the finding rather than in a footnote.
	Table string `json:"table,omitempty"`
	Rows  int64  `json:"rows,omitempty"`
	// Detail says what will happen. Fix says what to write instead.
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
	// Index distinguishes repeated SQL. Later holds the other statements
	// with no timeout, so a quick first one cannot hide a slow second one.
	Index int           `json:"-"`
	Later []LintFinding `json:"-"`
	// others says that it is about more statements than this one.
	others bool
	// milder says that another action of the same statement can cost more under the same rule.
	milder bool
}

// Matches requires the exact statement the linter saw. A display string
// can be clipped or differ only inside a quoted value.
func (l LintFinding) Matches(st StatementTiming) bool {
	return l.Index > 0 && l.Index == st.Index && l.Migration == st.Migration &&
		l.Statement != "" && (st.raw == l.Statement || st.raw == "" && st.SQL == l.Statement)
}

// AboutWaiting excludes rules about lost data, compatibility and access.
func (l LintFinding) AboutWaiting() bool {
	return aboutWaiting[l.Rule] || l.Rule == RuleBackfillWithDDL
}

// Schema is what the database looked like before the migrations ran.
//
// The lint needs it because most of these rules are only true about a
// particular database: adding a NOT NULL column is fine on an empty table and
// fails on a full one, and dropping a column is fine until a view selects it.
// A lint that reads only the SQL has to guess at both, and guessing produces
// exactly the false positives that get a check switched off.
type Schema struct {
	// Rows is live rows per table, unqualified, from the planner's own
	// estimate. Exact counts would mean a sequential scan of every table.
	Rows map[string]int64
	// ViewsUsing maps "table.column" to the views that select it.
	ViewsUsing map[string][]string
	// IndexesUsing maps "table.column" to the indexes built on it, also those that only name it
	// in an expression, a WHERE or an INCLUDE. IndexesRemade are the ones with an expression or a
	// WHERE: Postgres builds them again for every new type of the column.
	IndexesUsing  map[string][]string
	IndexesRemade map[string][]string
	// Checks are the CHECK constraints that name a "table.column". A new type for it makes Postgres
	// check every row again.
	Checks map[string][]string
	// unproved are the ones that are NOT VALID. They count from their VALIDATE CONSTRAINT on.
	unproved map[string][]string
	// below are the indexes that only a partition has.
	below map[string][]string
	// Columns maps every "table.column" that exists to its type name. The
	// type is what makes rule two accurate: whether a change rewrites the
	// table depends on the type it is coming FROM, and the statement only
	// says what it is going to.
	Columns map[string]string
	// Collations has the columns with another order than the usual one.
	Collations map[string]string
	// LockTimeout is what the server hands a session that sets nothing, as
	// current_setting reports it: "0" when there is none.
	//
	// It is read because a great many projects set lock_timeout on the role
	// or on the database rather than in the migration file, and warning those
	// projects that they have no lock_timeout would be false and would be the
	// first finding they learned to ignore.
	LockTimeout string
	// Major is the version of Postgres, and Partitioned the tables with partitions. Both
	// decide which safe form there is.
	Major       int
	Partitioned map[string]bool
	// made are the tables that a file creates itself, unsure the columns whose type is not
	// certain, and utc says that the session is in UTC.
	made   newTables
	unsure unsure
	utc    bool
	// mixed are the names that a table with partitions and one without both have.
	mixed map[string]bool
}

// cure is the safe way to write a statement of this kind for this table.
func (s Schema) cure(f form, st Statement, table string) string {
	if s.mixed[table] {
		return ""
	}
	return f.cure(tokens(st.SQL), s.Major, s.Partitioned[table])
}

// CaptureSchema reads what the lint needs to know about a database.
func CaptureSchema(ctx context.Context, conn *pgx.Conn) (Schema, error) {
	s := Schema{
		Rows:          map[string]int64{},
		ViewsUsing:    map[string][]string{},
		IndexesUsing:  map[string][]string{},
		IndexesRemade: map[string][]string{},
		Checks:        map[string][]string{},
		unproved:      map[string][]string{},
		below:         map[string][]string{},
		Columns:       map[string]string{},
		Collations:    map[string]string{},
		unsure:        unsure{},
		Major:         serverMajor(conn),
		Partitioned:   map[string]bool{},
		mixed:         map[string]bool{},
	}

	// A failure here is not fatal. The value only decides whether one rule
	// stays quiet, and a rule that fires when it should not costs a reader ten
	// seconds, while a schema capture that fails costs them every rule.
	if err := conn.QueryRow(ctx, "SELECT current_setting('lock_timeout')").
		Scan(&s.LockTimeout); err != nil {
		s.LockTimeout = ""
	}

	rows, err := conn.Query(ctx, `
SELECT c.relname, GREATEST(c.reltuples, 0)::bigint, c.relkind = 'p'
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r','p') AND n.nspname NOT IN ('pg_catalog','information_schema')`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var name string
		var n int64
		var partitioned bool
		if err := rows.Scan(&name, &n, &partitioned); err != nil {
			rows.Close()
			return s, err
		}
		if other, twice := s.Partitioned[name]; twice && other != partitioned {
			s.mixed[name] = true
		}
		s.Rows[name], s.Partitioned[name] = n, partitioned
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	rows, err = conn.Query(ctx, `
SELECT table_name, column_name, udt_name || CASE
  WHEN character_maximum_length IS NOT NULL THEN '(' || character_maximum_length || ')'
  WHEN udt_name = 'numeric' AND numeric_precision IS NOT NULL THEN '(' || numeric_precision || ',' || numeric_scale || ')'
  WHEN udt_name IN ('time', 'timetz', 'timestamp', 'timestamptz') AND datetime_precision < 6 THEN '(' || datetime_precision || ')'
  ELSE '' END, coalesce(collation_name, '')
FROM information_schema.columns
WHERE table_schema NOT IN ('pg_catalog','information_schema')`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var table, column, name, collation string
		if err := rows.Scan(&table, &column, &name, &collation); err != nil {
			rows.Close()
			return s, err
		}
		key := table + "." + column
		if other, twice := s.Columns[key]; twice && (other != name || s.Collations[key] != collation) {
			s.unsure[key] = true // two schemas have a table of this name
		}
		s.Columns[key], s.Collations[key] = name, collation
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	// view_column_usage is the catalogue's own answer to "which views read
	// this column", which is the question rule six asks. Working it out from
	// the view definition text would mean parsing SQL to answer something
	// Postgres already tracks in pg_depend.
	rows, err = conn.Query(ctx, `
SELECT DISTINCT table_name, column_name, view_name
FROM information_schema.view_column_usage
WHERE table_schema NOT IN ('pg_catalog','information_schema')`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var table, column, view string
		if err := rows.Scan(&table, &column, &view); err != nil {
			rows.Close()
			return s, err
		}
		key := table + "." + column
		s.ViewsUsing[key] = append(s.ViewsUsing[key], view)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	rows, err = conn.Query(ctx, `
WITH RECURSIVE up AS (
  SELECT oid AS part, oid AS whole FROM pg_class WHERE relkind IN ('r', 'p', 'm')
  UNION SELECT up.part, h.inhparent FROM up JOIN pg_inherits h ON h.inhrelid = up.whole)
SELECT DISTINCT t.relname, a.attname, i.relname, x.indexprs IS NOT NULL OR x.indpred IS NOT NULL, up.part <> up.whole, false
FROM pg_index x
JOIN pg_class i ON i.oid = x.indexrelid
JOIN up ON up.part = x.indrelid
JOIN pg_class t ON t.oid = up.whole
JOIN pg_namespace n ON n.oid = t.relnamespace
JOIN pg_attribute a ON a.attrelid = x.indrelid AND a.attnum > 0
  AND (a.attnum = ANY(x.indkey) OR EXISTS (SELECT FROM pg_depend d WHERE d.classid = 'pg_class'::regclass
    AND d.objid = i.oid AND d.refclassid = 'pg_class'::regclass AND d.refobjid = x.indrelid AND d.refobjsubid = a.attnum))
WHERE n.nspname NOT IN ('pg_catalog','information_schema')
  AND (up.part = up.whole OR NOT EXISTS (SELECT FROM pg_inherits h WHERE h.inhrelid = i.oid))
UNION
SELECT t.relname, a.attname, c.conname, NOT c.convalidated, false, true
FROM pg_constraint c
JOIN up ON up.part = c.conrelid
JOIN pg_class t ON t.oid = up.whole
JOIN pg_namespace n ON n.oid = t.relnamespace
JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = ANY(c.conkey)
WHERE c.contype = 'c' AND n.nspname NOT IN ('pg_catalog','information_schema')
ORDER BY 1, 2, 3`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var table, column, index string
		// A CHECK has no index to build again. There the first one says that it is NOT VALID.
		var remade, below, check bool
		if err := rows.Scan(&table, &column, &index, &remade, &below, &check); err != nil {
			rows.Close()
			return s, err
		}
		key := table + "." + column
		switch {
		case check && remade:
			s.unproved[key] = append(s.unproved[key], index)
			continue
		case check:
			s.Checks[key] = append(s.Checks[key], index)
		case below:
			s.below[key] = append(s.below[key], index)
		default:
			s.IndexesUsing[key] = append(s.IndexesUsing[key], index)
		}
		if remade {
			s.IndexesRemade[key] = append(s.IndexesRemade[key], index)
		}
	}
	rows.Close()
	return s, rows.Err()
}

// Lint checks statements against every rule.
//
// largeRows is the manifest's large_table_rows. It decides severity rather
// than whether a rule fires at all, because a rewrite of a small table is
// still a rewrite and a reader deciding what to do with it wants the row
// count, not our opinion of it.
func Lint(stmts []Statement, schema Schema, largeRows int) []LintFinding {
	var out []LintFinding
	schema.made = findNew(stmts, schema)
	// The lock_timeout rule is about the migration rather than about any one
	// statement, and it comes first because it is the one whose absence turns
	// every other finding here from a pause into an outage.
	if f, ok := lintLockTimeout(stmts, schema); ok {
		out = append(out, f)
	}
	locking := lockingDDLPerMigration(stmts, schema)
	schema.unsure = maps.Clone(schema.unsure)
	for _, m := range []*map[string][]string{&schema.Checks, &schema.IndexesUsing, &schema.IndexesRemade} {
		// What the statements change in them is for this run only.
		if *m = maps.Clone(*m); *m == nil {
			*m = map[string][]string{}
		}
	}
	if schema.unsure == nil {
		schema.unsure = unsure{}
	}
	for i, st := range stmts {
		// Another file can be another session.
		schema.utc = inUTC(schema.utc && i > 0 && stmts[i-1].Migration == st.Migration, st)
		for _, l := range lintStatement(st, schema, largeRows, locking) {
			l.Index = st.Index
			out = append(out, l)
		}
		schema.unsure.after(st)
		schema.followChecks(tokens(masked(st.SQL)))
		schema.followIndexes(tokens(masked(st.SQL)))
	}
	// The identifier is stamped here rather than at each rule, so that a rule
	// added tomorrow cannot ship a finding with an empty one by forgetting a
	// field. It comes from the generated catalogue, and tools/lintcheck fails
	// the build when a rule has no entry there.
	for i := range out {
		out[i].ID = out[i].Rule.ID()
	}
	return out
}

func lintStatement(
	st Statement, schema Schema, largeRows int, locking map[string]blockingDDL,
) []LintFinding {
	upper, l := fold(st.SQL), tokens(masked(st.SQL))
	var out []LintFinding
	isNew := schema.made.spares(st, l)

	if strings.HasPrefix(upper, "CREATE INDEX") || strings.HasPrefix(upper, "CREATE UNIQUE INDEX") {
		// ON ONLY a table with partitions makes an empty index, which takes no time.
		if table := tableAfter(st.SQL, " ON "); !l.concurrently() && !isNew && (!l.has("ON", "ONLY") || !schema.Partitioned[table] || schema.mixed[table]) {
			detail, fix := "CREATE INDEX", schema.cure(formIndex, st, table)
			if l.start("CREATE", "UNIQUE") {
				detail, fix = "CREATE UNIQUE INDEX", strings.ReplaceAll(fix, "CREATE INDEX", "CREATE UNIQUE INDEX")
			}
			out = append(out, LintFinding{
				Rule: RuleIndexNotConcurrent, Migration: st.Migration, Statement: st.SQL,
				Table: table, Rows: schema.Rows[table],
				Detail: detail + " takes a SHARE lock on the table, which blocks every " +
					"INSERT, UPDATE and DELETE until the index is built. On a large table " +
					"that is the whole build, not a moment.",
				Fix: fix,
			})
		}
	}

	out = append(out, lintMaintenance(st, upper, l, schema)...)
	out = append(out, lintBackfill(st, upper, schema, locking)...)
	// The database-security rules run over every statement, not only ALTER
	// TABLE, because a GRANT, a CREATE POLICY and an ALTER ROLE are none of
	// them ALTER TABLE and each is a way a migration loosens who reads what.
	out = append(out, lintSecurity(st, upper)...)

	if isNew {
		return out
	}
	table, actions := l.altered()
	key := slices.ContainsFunc(actions, alteration.buildsKey)
	for _, a := range actions {
		if key && a.rewrites() && !a.buildsKey() {
			continue // the finding about the key says that too
		}
		f, ok := lintAction(a, st, table, schema, largeRows)
		if !ok {
			continue
		}
		// One statement can do several things, and says each kind once: the one that costs most.
		switch i := slices.IndexFunc(out, func(o LintFinding) bool { return o.Rule == f.Rule }); {
		case i < 0:
			out = append(out, f)
		case out[i].milder && !f.milder:
			out[i] = f
		}
	}
	return out
}

// holds says how many rows a table has.
func (s Schema) holds(what, table string) string {
	return fmt.Sprintf(" %s holds about %d rows.", what, s.Rows[table])
}

func lintAction(a alteration, st Statement, table string, schema Schema, largeRows int) (LintFinding, bool) {
	rows := schema.Rows[table]
	find := func(rule Rule, detail, fix string) (LintFinding, bool) {
		return LintFinding{Rule: rule, Migration: st.Migration, Statement: st.SQL,
			Table: table, Rows: rows, Detail: detail, Fix: fix}, true
	}
	milder := func(f LintFinding, ok bool) (LintFinding, bool) {
		f.milder = true
		return f, ok
	}
	key := table + "." + a.column
	switch {
	case a.refusedWithRows():
		detail := "Adding a NOT NULL column with no default is refused outright on a table " +
			"that has any rows, because every existing row would violate it."
		if rows > int64(largeRows) {
			detail += fmt.Sprintf(" This table holds about %d rows.", rows)
		}
		return find(RuleNotNullNoDefault, detail,
			"Add the column nullable and backfill it in batches. Then add CHECK (column IS NOT "+
				"NULL) NOT VALID, run VALIDATE CONSTRAINT in a later migration, and SET NOT NULL "+
				"after that. A constant DEFAULT also works from Postgres 11 and does not rewrite "+
				"the table.")

	case a.buildsKey():
		detail := fmt.Sprintf("A primary key is an index, and adding one builds that index in place, without CONCURRENTLY, "+
			"under an ACCESS EXCLUSIVE lock held for the whole build. Nothing can read or write %s until it finishes.", table)
		_, all := tokens(masked(st.SQL)).altered()
		if slices.ContainsFunc(all, alteration.rewrites) {
			detail += " Every row also gets a value of its own in the new column, so Postgres writes the whole table again first."
		}
		return find(RuleUniqueConstraint, detail+schema.holds("It", table), schema.cureKey(a, table))

	case a.rewrites():
		return find(RuleTableRewrite, fmt.Sprintf(
			"Every row gets a value of its own in the new column, so Postgres writes all of %s again under an ACCESS "+
				"EXCLUSIVE lock, and nothing can read or write it until that is done.", table)+schema.holds("It", table),
			a.fillLater())

	case a.kind == alterType:
		from := schema.Columns[key]
		if schema.unsure.has(table, a.column) {
			from = ""
		}
		to, cost := a.typeChange(from)
		newOrder := cost == keepsRowsInUTC || a.newOrder(from, schema.Collations[key])
		if cost == keepsRowsInUTC && schema.utc {
			cost = keepsRows
		}
		if cost == keepsRows {
			if checks := schema.Checks[key]; len(checks) > 0 {
				return milder(find(RuleAlterColumnType, fmt.Sprintf(
					"The rows stay as they are, but Postgres reads every one again for the CHECK %s, under an ACCESS EXCLUSIVE "+
						"lock, so nothing can read or write %s until that is done.", strings.Join(checks, ", "), table)+schema.holds("This table", table),
					"Drop the CHECK, change the type, and add the CHECK again with NOT VALID. Run VALIDATE CONSTRAINT in a later migration."))
			}
			indexes := schema.IndexesRemade[key]
			if newOrder {
				indexes = slices.Concat(schema.IndexesUsing[key], schema.below[key])
			}
			if len(indexes) > 0 {
				return milder(find(RuleAlterColumnType, fmt.Sprintf(
					"The rows stay as they are, but Postgres builds %s again under an ACCESS EXCLUSIVE lock, "+
						"so nothing can read or write %s until that is done.", strings.Join(indexes, ", "), table)+schema.holds("This table", table),
					schema.cure(formType, st, table)))
			}
			break
		}
		detail, fix := typeWords(a, st, to, cost, schema, table)
		f, ok := find(RuleAlterColumnType, detail, fix)
		f.milder = cost == keepsRowsInUTC
		return f, ok

	case a.kind == alterNotNull:
		return find(RuleSetNotNull, fmt.Sprintf(
			"SET NOT NULL reads every row of %s to prove none of them is null, and it "+
				"holds an ACCESS EXCLUSIVE lock for the whole scan, so nothing can read "+
				"the table either.", table)+schema.holds("This table", table),
			schema.cure(formNotNull, st, table))

	case a.kind == alterForeign && !a.rest.has("NOT", "VALID"):
		return find(RuleForeignKeyNotValid,
			"Adding a foreign key scans every existing row to validate it, holding "+
				"a SHARE ROW EXCLUSIVE lock on both tables for the whole scan, which blocks "+
				"writes to the table being referenced as well.",
			schema.cure(formForeign, st, table))

	case a.kind == alterCheck && !a.rest.has("NOT", "VALID"):
		return find(RuleCheckNotValid, fmt.Sprintf(
			"Adding a CHECK constraint reads every existing row to validate it, under "+
				"an ACCESS EXCLUSIVE lock held for the whole scan, so nothing can read "+
				"or write %s while it runs.", table)+schema.holds("This table", table),
			schema.cure(formCheck, st, table))

	// USING INDEX is the second half of the fix this rule recommends, and
	// firing on it would warn somebody about the safe form of the change
	// they made to avoid the unsafe one.
	case a.kind == alterUnique && !a.rest.start("USING", "INDEX"):
		return milder(find(RuleUniqueConstraint, fmt.Sprintf(
			"A unique constraint is an index with a catalogue entry, and adding one "+
				"builds that index in place, without CONCURRENTLY, under an ACCESS "+
				"EXCLUSIVE lock held for the whole build. Nothing can read or write %s "+
				"until it finishes.", table)+schema.holds("It", table),
			schema.cure(formUnique, st, table)))

	case a.kind == alterRenameColumn:
		users := append(append([]string{}, schema.ViewsUsing[key]...), schema.IndexesUsing[key]...)
		detail := "A rename is not backward compatible. Between the migration and the last " +
			"old instance shutting down, the running application asks for a column that no " +
			"longer exists, and a rolling deploy guarantees that window exists."
		if len(users) > 0 {
			detail += " In the database it is read by " + strings.Join(users, ", ") + "."
		}
		return find(RuleRenameColumnInUse, detail,
			"Add the new column, write to both, migrate readers, then drop the old one. "+
				"Four deploys instead of one, and none of them has a window where the "+
				"application is wrong.")

	case a.kind == alterDropColumn && len(schema.ViewsUsing[key]) > 0:
		views := strings.Join(schema.ViewsUsing[key], ", ")
		detail := "The view " + views + " selects this column. " +
			"Postgres refuses the drop unless CASCADE is given"
		if a.rest.has("CASCADE") {
			detail = "The view " + views + " selects this column, and " +
				"CASCADE drops the view with it, silently and without a further error"
		}
		return find(RuleDropColumnInView, detail+".",
			"Change or drop the view first, in its own migration, so the dependency is "+
				"removed deliberately rather than as a side effect.")
	}
	return LintFinding{}, false
}

// followIndexes learns which index an earlier statement adds or drops. The database does not have it yet, and
// a new type for its column makes Postgres build it again all the same.
func (s Schema) followIndexes(l tokenList) {
	add := func(table, name string, over tokenList) {
		depth, remade := 0, over.has("WHERE")
		for i := range over {
			switch {
			case over.at(i, "("):
				depth++
				remade = remade || depth > 1 // an expression
			case over.at(i, ")"):
				depth--
			}
		}
		for _, t := range over {
			if t.literal || !t.quoted && !isIdentByte(t.name[0]) && t.name[0] < 0x80 {
				continue // no name of a column
			}
			key := table + "." + t.name
			s.IndexesUsing[key] = append(slices.Clone(s.IndexesUsing[key]), name)
			if remade {
				s.IndexesRemade[key] = append(slices.Clone(s.IndexesRemade[key]), name)
			}
		}
	}
	drop := func(name string) {
		for _, m := range []map[string][]string{s.IndexesUsing, s.IndexesRemade} {
			for key, names := range m {
				m[key] = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == name })
			}
		}
	}
	if l.start("DROP", "INDEX") {
		for _, name := range l.targets(2) {
			drop(name)
		}
		return
	}
	const unnamed = "the index that an earlier statement adds"
	if on := l.find("ON"); on > 0 && (l.start("CREATE", "INDEX") || l.start("CREATE", "UNIQUE", "INDEX")) {
		name := unnamed
		if given, next := l.name(l.find("INDEX")); next == on-1 {
			name = given
		}
		table, next := l.name(on)
		add(table, name, l.from(next))
		return
	}
	table, _ := l.altered()
	if table == "" {
		return
	}
	_, next := l.name(2)
	for _, a := range l.from(next).actions() {
		if a.start("DROP", "CONSTRAINT") {
			name, _ := a.name(a.find("CONSTRAINT"))
			drop(name)
		}
		if !a.start("ADD") || a.has("USING", "INDEX") || !a.has("UNIQUE") && !a.has("PRIMARY", "KEY") && !a.has("EXCLUDE") {
			continue
		}
		name := unnamed
		if i := a.find("CONSTRAINT"); i > 0 {
			name, _ = a.name(i)
		}
		add(table, name, a.from(a.find("(")-1))
	}
}

// followChecks learns which CHECK an earlier statement adds, validates or drops.
func (s Schema) followChecks(l tokenList) {
	table, _ := l.altered()
	if table == "" {
		return
	}
	_, next := l.name(2)
	for _, a := range l.from(next).actions() {
		name := "that the file adds"
		if i := a.find("CONSTRAINT"); i > 0 {
			name, _ = a.name(i)
		}
		switch {
		case a.start("DROP", "CONSTRAINT"):
			for key, checks := range s.Checks {
				if strings.HasPrefix(key, table+".") {
					s.Checks[key] = slices.DeleteFunc(slices.Clone(checks), func(c string) bool { return c == name })
				}
			}
		case a.start("VALIDATE", "CONSTRAINT"):
			for key, checks := range s.unproved {
				if strings.HasPrefix(key, table+".") && slices.Contains(checks, name) {
					s.Checks[key] = append(slices.Clone(s.Checks[key]), name)
				}
			}
		case a.start("ADD") && a.has("CHECK"):
			for _, t := range a {
				s.Checks[table+"."+t.name] = append(slices.Clone(s.Checks[table+"."+t.name]), name)
			}
		}
	}
}

// cureKey is how to add a primary key while people use the table.
func (s Schema) cureKey(a alteration, table string) string {
	first := ""
	if a.kind == alterAddColumn {
		first = "Add the column without the key and without a value for the old rows, fill it in small steps, and make it NOT NULL. "
	}
	switch {
	case s.mixed[table]:
		return ""
	case s.Partitioned[table]:
		return first + "On each partition, build the index with CREATE UNIQUE INDEX CONCURRENTLY, outside a transaction, and add it as " +
			"PRIMARY KEY USING INDEX. Every column of it has to be NOT NULL already. Then add the key to the table itself, which takes " +
			"over the ones of its partitions."
	}
	return first + "Build it first with CREATE UNIQUE INDEX CONCURRENTLY, outside a transaction. When every column of it is NOT NULL " +
		"already, add the constraint as PRIMARY KEY USING INDEX."
}

// typeWords says what a new type costs and what to write instead.
func typeWords(a alteration, st Statement, to string, cost typeCost, schema Schema, table string) (detail, fix string) {
	const inUTC = "Postgres 12 and newer then keep the rows as they are, and only build the indexes on the column again."
	fix = schema.cure(formType, st, table)
	if cost == keepsRowsInUTC {
		return "This keeps the rows only while the time zone of the session is UTC. In any other, Postgres takes every " +
				"stored time for a time in that zone and writes the whole table again under an ACCESS EXCLUSIVE lock, " +
				"so nothing can read it either." + schema.holds("This table", table),
			"If the stored times are in UTC, run SET timezone = 'UTC' before this statement. " + inUTC
	}
	detail = fmt.Sprintf("Changing a column to %s rewrites the whole table under an ACCESS "+
		"EXCLUSIVE lock, so nothing can read it either.", to) + schema.holds("This table", table)
	if cost == worksOutRows {
		detail += " USING works out a new value for every row, so this is so whatever the old type was."
		if utcOnly.MatchString(st.SQL) && a.rest.start("timestamptz", "USING") {
			fix = "Leave out USING, and run SET timezone = 'UTC' before this statement. " + inUTC
		}
	}
	return detail, fix
}

// utcOnly is the usual way to turn a time without a zone into one with it.
var utcOnly = regexp.MustCompile(`(?i)\bUSING\s+\(?\s*[\w".]+\s+AT\s+TIME\s+ZONE\s+'(?:UTC|Etc/UTC|GMT)'\s*\)?\s*$`)

// tableAfter is the table that follows a keyword, skipping the noise words that can stand
// between the two. It goes by words and not by letters: the ON inside envirONment_usage was
// once taken for the one in front of the table.
func tableAfter(sql, keyword string) string {
	plain := masked(sql)
	l := tokens(plain)
	i := l.find(strings.Fields(keyword)...)
	if i < 0 {
		// The statement can stand in a block, between dollar signs.
		if from := strings.IndexByte(sql, '$'); plain != sql && from >= 0 {
			tag, begin := dollarTag(sql, from)
			body, _, _ := strings.Cut(sql[begin:], tag)
			for _, st := range Split("", body) {
				if table := tableAfter(st.SQL, keyword); table != "" {
					return table
				}
			}
		}
		return ""
	}
	if l.at(i, "(") {
		i += 2 + len(l.from(i+1).inside()) // the options of a CLUSTER
	}
	for l.at(i, "TABLE") || l.at(i, "VERBOSE") {
		i++
	}
	table, _ := l.name(i)
	return table
}

// blockingDDL is a statement that takes a lock ordinary traffic cannot pass
// through: which table waits for it, and under which mode.
type blockingDDL struct {
	Table string
	Mode  string
	SQL   string
}

// classify reports the table a statement locks against ordinary traffic and
// the mode it locks it in.
//
// The CONCURRENTLY spellings deliberately return false. They take a SHARE
// UPDATE EXCLUSIVE lock, which reads and writes pass through, and the whole
// point of the rules that recommend them is that a migration written that way
// is one nothing else has to wait for.
func classify(sql, upper string, schema Schema) (blockingDDL, bool) {
	hit := func(table, mode string) (blockingDDL, bool) {
		return blockingDDL{Table: table, Mode: mode, SQL: sql}, true
	}
	l := tokens(masked(sql))
	if table, actions := l.altered(); len(actions) > 0 {
		mode := alterLock(actions, l)
		return blockingDDL{Table: table, Mode: mode, SQL: sql}, mode != ""
	}
	switch {
	case strings.HasPrefix(upper, "DROP TABLE"):
		return hit(tableAfter(sql, "DROP TABLE"), "ACCESS EXCLUSIVE")
	case strings.HasPrefix(upper, "TRUNCATE"):
		return hit(tableAfter(sql, "TRUNCATE"), "ACCESS EXCLUSIVE")
	case strings.HasPrefix(upper, "CLUSTER"):
		return hit(tableAfter(sql, "CLUSTER"), "ACCESS EXCLUSIVE")
	case strings.HasPrefix(upper, "VACUUM"):
		table, full := vacuumTarget(l)
		return blockingDDL{Table: table, Mode: "ACCESS EXCLUSIVE", SQL: sql}, full
	case l.concurrently():
		return blockingDDL{}, false
	case strings.HasPrefix(upper, "DROP INDEX"):
		return hit(tableOfIndex(schema, tableAfter(sql, "DROP INDEX")), "ACCESS EXCLUSIVE")
	case strings.HasPrefix(upper, "CREATE INDEX"), strings.HasPrefix(upper, "CREATE UNIQUE INDEX"):
		return hit(tableAfter(sql, "ON"), "SHARE")
	case strings.HasPrefix(upper, "REINDEX"):
		kind, name := reindexTarget(l)
		switch kind {
		case "TABLE":
			return hit(name, "SHARE")
		case "INDEX":
			return hit(tableOfIndex(schema, name), "SHARE")
		}
		// SCHEMA, DATABASE and SYSTEM name no one table, and SYSTEM cannot be
		// made concurrent at all, so there is nothing useful to say about
		// which table waits.
	}
	return blockingDDL{}, false
}

// lintLockTimeout is the rule about the migration rather than about one
// statement, and it is the one that takes sites down.
//
// A lock request that cannot be granted immediately does not wait politely to
// one side. It joins the queue for the table, and every statement that arrives
// after it queues behind the request rather than behind the table, including
// the SELECTs that would otherwise have been allowed straight through. So an
// ALTER TABLE that would have taken four milliseconds, blocked behind one long
// running transaction, stops all traffic on that table for as long as that
// transaction runs.
//
// The fix is one line, which is why the absence of it is worth a finding of its
// own rather than a sentence inside every other one.
//
// A timeout covers a lock only if it is in effect at the moment the lock is
// asked for. So the migrations are followed in the order one session runs them,
// one transaction per file, and every lock is judged against the value of that
// moment. This rule used to ask only whether a SET appeared anywhere, and so a
// SET after the ALTER, a RESET or a SET to zero before it, a SET LOCAL whose
// transaction had already ended, a ROLLBACK that undid the SET, and an ALTER
// ROLE that reaches only later sessions all read as covered while the lock they
// were meant to bound would have queued with no limit.
func lintLockTimeout(stmts []Statement, schema Schema) (LintFinding, bool) {
	s := newSessionTimeout(configured(schema.LockTimeout))
	var first *LintFinding
	for i, st := range stmts {
		if i > 0 && st.Migration != stmts[i-1].Migration {
			s.commit("the end of " + stmts[i-1].Migration)
		}
		upper := fold(st.SQL)
		s.apply(st, upper)
		ddl, ok := classify(st.SQL, upper, schema)
		if !ok || schema.made.spares(st, tokens(masked(st.SQL))) {
			continue
		}
		if s.effective().state == timeoutOn {
			continue
		}
		finding := s.unbounded(st, ddl, schema)
		if first == nil {
			first = &finding
		} else {
			first.others = true
			first.Later = append(first.Later, finding)
		}
	}
	if first == nil {
		return LintFinding{}, false
	}
	return *first, true
}

// unbounded is the finding about a lock that no timeout covers.
func (s *sessionTimeout) unbounded(st Statement, ddl blockingDDL, schema Schema) LintFinding {
	// The table is unknown when the statement names an index the branch's
	// catalogue does not have, which is every index the migrations
	// themselves created. The rule is still right; only the name is
	// missing, and a sentence with a hole in it reads like a bug.
	detail := fmt.Sprintf(
		"%s. This statement requests a lock on %s in %s mode. "+
			"If this request has to wait, later work that conflicts with it queues behind the request.",
		s.effective().sentence(), cmp.Or(ddl.Table, "the table it touches"), ddl.Mode)
	if rows := schema.Rows[ddl.Table]; rows > 0 {
		detail += fmt.Sprintf(" That table holds about %d rows.", rows)
	}
	for _, note := range s.notes {
		detail += " " + note
	}
	return LintFinding{
		Index: st.Index,
		Rule:  RuleNoLockTimeout, Migration: st.Migration, Statement: st.SQL,
		Table: ddl.Table, Rows: schema.Rows[ddl.Table], Detail: detail,
		Fix: "Run SET lock_timeout = '3s' before the first statement. Retry the migration if the wait times out.",
	}
}

// configured reports whether a server setting is set to anything at all.
// current_setting returns the string "0" for a timeout that is off.
func configured(setting string) bool {
	setting = strings.TrimSpace(setting)
	return setting != "" && setting != "0"
}

// timeoutState is what a session's lock_timeout amounts to at one point in the
// migrations.
type timeoutState int

const (
	timeoutOff timeoutState = iota
	timeoutOn
	// timeoutUnreadable is a value the file does not spell out: a parameter, an
	// expression, or whatever a ROLLBACK TO SAVEPOINT left. It never covers a
	// lock, because a rule that guessed it did would be the false negative this
	// rule exists to prevent.
	timeoutUnreadable
)

// timeoutValue is one lock_timeout and the reason it is what it is. why is
// empty for the value a session starts with.
type timeoutValue struct {
	state timeoutState
	why   string
	// written is a value that the migration set itself.
	written bool
}

// sentence opens a finding about a lock this value does not cover.
func (v timeoutValue) sentence() string {
	switch {
	case v.state == timeoutUnreadable:
		return "Whether lock_timeout is in effect when this statement runs could not be read " +
			"statically, because " + v.why
	case v.why != "":
		return "lock_timeout is off when this statement runs, because " + v.why
	default:
		return "Nothing in these migrations sets lock_timeout before this statement runs"
	}
}

// sessionTimeout follows lock_timeout through the migrations the way Postgres
// does for the one session that applies them.
//
// A SET or SET SESSION lasts for the session, across files, until something
// replaces it. A SET LOCAL lasts until its transaction ends, which is the end of
// its file or a COMMIT, END or ROLLBACK written inside it. A ROLLBACK also undoes
// a SET made inside the transaction it ends. RESET returns to the value the
// session started with, which is the server's.
type sessionTimeout struct {
	setting string
	server  timeoutValue
	session timeoutValue
	local   *timeoutValue
	// begun is the session's value when the current transaction began, which is
	// what a ROLLBACK returns to.
	begun timeoutValue
	// notes are sentences about statements that look as if they set the timeout
	// and do not, so that a finding does not contradict the file it is about.
	notes []string
}

func newSessionTimeout(serverSetsIt bool) *sessionTimeout {
	server := timeoutValue{state: timeoutOff}
	if serverSetsIt {
		server.state = timeoutOn
	}
	return &sessionTimeout{setting: "LOCK_TIMEOUT", server: server, session: server, begun: server}
}

// effective is the value a statement runs with.
func (s *sessionTimeout) effective() timeoutValue {
	if s.local != nil {
		return *s.local
	}
	return s.session
}

// set applies a SET, or a SET LOCAL when local is true.
func (s *sessionTimeout) set(local bool, v timeoutValue) {
	if local {
		s.local = &v
		return
	}
	s.session = v
	s.local = nil
}

// serverValue is the value a session starts with, carrying why when it is off.
func (s *sessionTimeout) serverValue(why string) timeoutValue {
	if s.server.state == timeoutOn {
		return s.server
	}
	return timeoutValue{state: timeoutOff, why: why}
}

// commit ends the transaction, which ends a SET LOCAL and keeps every SET.
func (s *sessionTimeout) commit(at string) {
	if s.local != nil && s.local.state == timeoutOn && s.session.state == timeoutOff {
		s.session.why = "the SET LOCAL before it ended with its transaction at " + at
	}
	s.local = nil
	s.begun = s.session
}

// rollback ends the transaction and undoes every SET made inside it.
func (s *sessionTimeout) rollback(at string) {
	undid := s.session.state == timeoutOn || (s.local != nil && s.local.state == timeoutOn)
	s.session = s.begun
	s.local = nil
	if undid && s.session.state == timeoutOff {
		s.session.why = "the ROLLBACK at " + at + " undid the lock_timeout set inside its transaction"
	}
	s.begun = s.session
}

// apply moves the session past one statement.
func (s *sessionTimeout) apply(st Statement, upper string) {
	at := fmt.Sprintf("statement %d of %s", st.Index, st.Migration)
	switch firstWord(upper) {
	case "BEGIN", "START":
		s.begun = s.session
	case "COMMIT", "END":
		s.commit(at)
	case "ROLLBACK", "ABORT":
		if strings.Contains(upper, " TO ") {
			// A ROLLBACK TO SAVEPOINT undoes only what came after its savepoint,
			// and savepoints are not followed here.
			u := timeoutValue{state: timeoutUnreadable, why: "the ROLLBACK TO SAVEPOINT at " + at +
				" may have undone a SET, and savepoints are not followed"}
			s.session, s.local = u, &u
			return
		}
		s.rollback(at)
	case "RESET":
		if rest := strings.TrimSpace(strings.TrimPrefix(upper, "RESET")); rest == s.setting || rest == "ALL" {
			s.set(false, s.serverValue(at+" resets it to the server's value, which is 0"))
		}
	case "SET":
		s.applySet(upper, at)
	case "SELECT":
		if strings.Contains(upper, "SET_CONFIG(") {
			s.applySetConfig(upper, at)
		}
	case "ALTER":
		for _, kind := range []string{"ALTER ROLE", "ALTER USER", "ALTER DATABASE"} {
			if strings.HasPrefix(upper, kind) && strings.Contains(upper, " SET LOCK_TIMEOUT") {
				s.notes = append(s.notes, "The "+kind+" at "+at+" sets lock_timeout only for "+
					"sessions that start after it, not for the one running these migrations.")
			}
		}
	}
}

// applySet follows SET, SET SESSION and SET LOCAL for lock_timeout, and ignores
// every other SET.
func (s *sessionTimeout) applySet(upper, at string) {
	rest := strings.TrimSpace(strings.TrimPrefix(upper, "SET"))
	local := false
	switch {
	case strings.HasPrefix(rest, "LOCAL "):
		local, rest = true, strings.TrimSpace(strings.TrimPrefix(rest, "LOCAL "))
	case strings.HasPrefix(rest, "SESSION "):
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "SESSION "))
	}
	if !strings.HasPrefix(rest, s.setting) {
		return
	}
	rest = strings.TrimSpace(strings.TrimPrefix(rest, s.setting))
	switch {
	case strings.HasPrefix(rest, "="):
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "="))
	case strings.HasPrefix(rest, "TO "):
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "TO "))
	default:
		return
	}
	if rest == "DEFAULT" {
		s.set(local, s.serverValue(at+" sets it back to the server's value, which is 0"))
		return
	}
	s.setLiteral(local, strings.Trim(rest, "'"), at)
}

// applySetConfig follows SELECT set_config('lock_timeout', value, is_local),
// which is SET, or SET LOCAL when is_local is true, spelled as a function. It
// counts only when the value and is_local are both written out in the file.
func (s *sessionTimeout) applySetConfig(upper, at string) {
	call := upper[strings.Index(upper, "SET_CONFIG(")+len("SET_CONFIG("):]
	args, ok := callArguments(call)
	unreadable := func(why string) {
		u := timeoutValue{state: timeoutUnreadable, why: at + why}
		s.session, s.local = u, &u
	}
	if !ok {
		unreadable(" calls set_config in a way that could not be followed")
		return
	}
	name, quoted := literalString(args[0])
	if !quoted {
		unreadable(" calls set_config with a setting name the file does not spell out")
		return
	}
	if name != s.setting {
		return
	}
	if len(args) != 3 {
		s.notes = append(s.notes, fmt.Sprintf("The set_config at %s is called with %d "+
			"arguments, and Postgres has only set_config(setting_name, new_value, is_local), "+
			"so that statement fails and sets nothing.", at, len(args)))
		return
	}
	var local bool
	switch strings.TrimSpace(args[2]) {
	case "TRUE", "'TRUE'":
		local = true
	case "FALSE", "'FALSE'":
	default:
		unreadable(" calls set_config with an is_local the file does not spell out, so " +
			"whether it lasts past its transaction is not known")
		return
	}
	value, quoted := literalString(args[1])
	if !quoted {
		s.set(local, timeoutValue{state: timeoutUnreadable,
			why: at + " sets it with set_config to a value the file does not spell out"})
		return
	}
	s.setLiteral(local, value, at)
}

// setLiteral applies a timeout written out in the file. Postgres reads it as a
// number with an optional unit, milliseconds when there is none, and zero turns
// the timeout off.
func (s *sessionTimeout) setLiteral(local bool, text, at string) {
	text = strings.TrimSpace(text)
	if text == "" {
		s.set(local, timeoutValue{state: timeoutOff,
			why: at + " sets it to an empty value, which is not a timeout"})
		return
	}
	unit := strings.TrimLeft(text, "0123456789.")
	number := text[:len(text)-len(unit)]
	switch strings.TrimSpace(unit) {
	case "", "US", "MS", "S", "MIN", "H", "D":
	default:
		number = ""
	}
	if number == "" || strings.Count(number, ".") > 1 {
		s.notes = append(s.notes, "The lock_timeout set at "+at+" is not a value Postgres "+
			"accepts, so that statement fails and sets nothing.")
		return
	}
	if strings.Trim(number, "0.") == "" {
		s.set(local, timeoutValue{state: timeoutOff, written: true, why: at + " sets it to 0, which turns it off"})
		return
	}
	s.set(local, timeoutValue{state: timeoutOn, written: true})
}

// callArguments splits the arguments of a call whose opening parenthesis has
// already been read, at the commas that belong to it rather than to a nested
// call or a quoted string. It reports false when the call is never closed.
func callArguments(s string) ([]string, bool) {
	var args []string
	depth, start, quoted := 0, 0, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'':
			quoted = !quoted
		case quoted:
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		case c == ')':
			return append(args, strings.TrimSpace(s[start:i])), true
		case c == ',' && depth == 0:
			args = append(args, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return nil, false
}

// literalString reports the contents of a single quoted SQL string, and false
// for anything else, a parameter or an expression included.
func literalString(arg string) (string, bool) {
	arg = strings.TrimSpace(arg)
	if len(arg) < 2 || arg[0] != '\'' || arg[len(arg)-1] != '\'' {
		return "", false
	}
	inner := arg[1 : len(arg)-1]
	if strings.Contains(strings.ReplaceAll(inner, "''", ""), "'") {
		return "", false
	}
	return strings.ReplaceAll(inner, "''", "'"), true
}

// lockingDDLPerMigration is the first blocking statement in each migration
// file, which is what the backfill rule needs: every tool in the list runs one
// migration file in one transaction, so a lock taken anywhere in the file is
// held until the file commits.
func lockingDDLPerMigration(stmts []Statement, schema Schema) map[string]blockingDDL {
	out := map[string]blockingDDL{}
	for _, st := range stmts {
		if _, seen := out[st.Migration]; seen {
			continue
		}
		if ddl, ok := classify(st.SQL, fold(st.SQL), schema); ok && !schema.made.holds(st) {
			out[st.Migration] = ddl
		}
	}
	return out
}

// lintBackfill objects to changing rows in the same file as the schema.
//
// The rule is about the transaction boundary rather than about how many rows
// the statement touches. The lock the DDL took is held until the transaction
// commits, so a five minute UPDATE turns a four millisecond ALTER into a five
// minute ACCESS EXCLUSIVE lock, and the row count on the finding is what tells
// a reader which of those two this is.
func lintBackfill(
	st Statement, upper string, schema Schema, locking map[string]blockingDDL,
) []LintFinding {
	var table string
	l := tokens(st.SQL)
	switch {
	case strings.HasPrefix(upper, "UPDATE "):
		table = tableAfter(st.SQL, "UPDATE")
	case strings.HasPrefix(upper, "DELETE FROM"):
		table = tableAfter(st.SQL, "DELETE FROM")
	case l.start("WITH"):
		// The change stands behind the queries that it uses.
		if f, target := l.read(); f == formRows {
			table = target
		}
	}
	if table == "" {
		return nil
	}
	ddl, ok := locking[st.Migration]
	if !ok {
		return nil
	}
	return []LintFinding{{
		Rule: RuleBackfillWithDDL, Migration: st.Migration, Statement: st.SQL,
		Table: table, Rows: schema.Rows[table],
		Detail: fmt.Sprintf(
			"This migration file also runs %s, and every tool here applies one file in one "+
				"transaction. The %s lock that statement takes on %s is held until the file "+
				"commits, which means it is held for the length of this row change rather "+
				"than for the length of the schema change.",
			ddl.SQL, ddl.Mode, cmp.Or(ddl.Table, "its table")) + schema.holds(table, table),
		Fix: "Put the row change in a migration of its own, after the one that changes the " +
			"schema, and run it in batches with a commit between them. Nothing then holds a " +
			"lock, or a snapshot, across the whole table at once.",
	}}
}

// lintMaintenance covers the statements that are dangerous on their own rather
// than as part of an ALTER TABLE. None of them is subtle; their absence from a
// lint is what is conspicuous, because anybody who has read strong_migrations
// will look for exactly these.
func lintMaintenance(st Statement, upper string, l tokenList, schema Schema) []LintFinding {
	find := func(rule Rule, table, detail, fix string) []LintFinding {
		return []LintFinding{{
			Rule: rule, Migration: st.Migration, Statement: st.SQL,
			Table: table, Rows: schema.Rows[table], Detail: detail, Fix: fix,
		}}
	}
	rowsOf := func(table string) string {
		if n := schema.Rows[table]; n > 0 {
			return fmt.Sprintf(" %s holds about %d rows.", table, n)
		}
		return ""
	}
	// The table is named where one is known. DROP INDEX and REINDEX name an
	// index, and the table behind it is only known when the branch's catalogue
	// had that index in it.
	named := func(table string) string {
		if table == "" {
			return "the table"
		}
		return table
	}

	switch {
	case strings.HasPrefix(upper, "DROP INDEX"):
		if l.concurrently() {
			return nil
		}
		table := tableOfIndex(schema, tableAfter(st.SQL, "DROP INDEX"))
		on := "the table"
		if table != "" {
			on = table + ", the table"
		}
		return find(RuleDropIndexNotConcurrent, table,
			"DROP INDEX takes its ACCESS EXCLUSIVE lock on "+on+" the index is "+
				"built on, not on the index alone, so every read and every write there waits. "+
				"The drop itself is a catalogue change and takes no time; the wait for the "+
				"lock is the whole cost, and nothing bounds it."+rowsOf(table),
			"DROP INDEX CONCURRENTLY, which takes a SHARE UPDATE EXCLUSIVE lock that reads "+
				"and writes pass through. Like the CONCURRENTLY build it cannot run inside a "+
				"transaction, so the migration has to be split or the tool told not to wrap it.")

	case strings.HasPrefix(upper, "REINDEX"):
		if l.concurrently() {
			return nil
		}
		kind, name := reindexTarget(l)
		table := name
		if kind == "INDEX" {
			table = tableOfIndex(schema, name)
		}
		return find(RuleReindexNotConcurrent, table,
			"REINDEX takes an ACCESS EXCLUSIVE lock on the index and a SHARE lock on "+
				named(table)+", so every INSERT, UPDATE and DELETE waits for the whole "+
				"rebuild, which on a large index is minutes rather than moments."+rowsOf(table),
			schema.cure(formReindex, st, table))

	case strings.HasPrefix(upper, "VACUUM"):
		table, full := vacuumTarget(l)
		if !full {
			return nil
		}
		return find(RuleVacuumFull, table,
			"VACUUM FULL does not reclaim space in place. It copies "+named(table)+" into a "+
				"new file and rebuilds every index on it, under an ACCESS EXCLUSIVE lock held "+
				"for the whole copy, so nothing can read the table either. It also needs as "+
				"much free disk as the table and its indexes already occupy."+rowsOf(table),
			"Plain VACUUM makes the dead space reusable without a rewrite and without "+
				"blocking readers or writers, which is what almost every case actually wants. "+
				"Where the file itself has to shrink, pg_repack performs the same rewrite and "+
				"holds the strong lock only at the start and at the end.")

	case strings.HasPrefix(upper, "CLUSTER"):
		table := tableAfter(st.SQL, "CLUSTER")
		return find(RuleCluster, table,
			"CLUSTER rewrites "+named(table)+" in index order under an ACCESS EXCLUSIVE lock "+
				"held for the whole rewrite, so nothing can read or write it meanwhile. The "+
				"ordering is also not maintained afterwards: new rows go wherever there is "+
				"room, so the benefit decays and somebody schedules the outage again."+
				rowsOf(table),
			"pg_repack --order-by does the same reordering while holding the strong lock only "+
				"at the start and at the end. Where the physical order matters permanently, an "+
				"index that covers the query is usually the cheaper answer than one that has "+
				"to be re-established on a schedule.")

	case strings.HasPrefix(upper, "DROP TABLE"):
		return each(l.targets(2), func(table string) []LintFinding {
			return find(RuleDropTable, table,
				"Dropping "+named(table)+" takes an ACCESS EXCLUSIVE lock and the rows are gone "+
					"when the transaction commits. A rolling deploy also means instances running "+
					"the old code are still reading this table between the migration and the last "+
					"one shutting down, and they will fail rather than degrade."+rowsOf(table),
				"Stop the application reading it and deploy that first. Rename the table out of "+
					"the way in the next migration, so a rollback is a rename back, and drop it "+
					"only once nothing has referred to it for a release.")
		})

	case strings.HasPrefix(upper, "TRUNCATE"):
		return each(l.targets(1), func(table string) []LintFinding {
			return find(RuleTruncate, table,
				"TRUNCATE takes an ACCESS EXCLUSIVE lock on "+named(table)+" and removes every "+
					"row at once. Unlike DELETE it leaves nothing to recover from: the only undo "+
					"is rolling back the transaction it ran in."+rowsOf(table),
				"Decide explicitly whether these rows are meant to be gone in production, because "+
					"a migration is applied there too, and a TRUNCATE written to reset a "+
					"development database deletes production's rows the first time it reaches it. "+
					"Where the table is genuinely being reloaded, truncate and reload in the same "+
					"transaction so a failure leaves the old rows in place.")
		})
	}
	return nil
}

// targets are all the tables of a DROP or a TRUNCATE.
func (l tokenList) targets(i int) (out []string) {
	if l.at(i, "TABLE") {
		i++
	}
	for _, one := range l.from(i).actions() {
		table, _ := one.name(0)
		out = append(out, table)
	}
	return out
}

func each(tables []string, find func(string) []LintFinding) (out []LintFinding) {
	for _, table := range tables {
		out = append(out, find(table)...)
	}
	return out
}

// tableOfIndex finds the table an index is built on, so a finding about
// dropping or rebuilding an index can name the table whose traffic waits and
// how many rows it holds. IndexesUsing is keyed the other way round because
// the rename rule asks the opposite question of it.
func tableOfIndex(schema Schema, index string) string {
	for key, names := range schema.IndexesUsing {
		for _, name := range names {
			if name == index {
				return key[:strings.LastIndexByte(key, '.')]
			}
		}
	}
	return ""
}

// reindexTarget returns what kind of object a REINDEX names and its name.
func reindexTarget(l tokenList) (kind, name string) {
	for i := range l {
		for _, k := range []string{"INDEX", "TABLE", "SCHEMA", "DATABASE", "SYSTEM"} {
			if l.at(i, k) {
				name, _ := l.name(i + 1)
				return k, name
			}
		}
	}
	return "", ""
}

// vacuumTarget splits a VACUUM into whether it is a FULL one and the table it
// names. Both spellings of the options have to be read, the bare keywords and
// the parenthesised list, because FULL is the word that turns a maintenance
// command into a table rewrite under a lock nothing can read through.
func vacuumTarget(l tokenList) (table string, full bool) {
	i := 1
	if l.at(i, "(") {
		for i++; i < len(l) && !l.at(i, ")"); i++ {
			full = full || l.at(i, "FULL")
		}
		i++
	}
	for ; l.at(i, "FULL") || l.at(i, "FREEZE") || l.at(i, "VERBOSE") || l.at(i, "ANALYZE"); i++ {
		full = full || l.at(i, "FULL")
	}
	table, _ = l.name(i)
	return table, full
}
