package masking

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/db/triggers"
)

// The catalog is read from the database rather than declared in the manifest,
// and that is the whole design.
//
// A masking configuration that lists the columns to mask is a configuration
// that goes stale the moment somebody adds one, and the failure mode of a
// stale list is silent: the new column holds real email addresses and nothing
// says so. Reading the live schema means a column that appeared yesterday is
// classified today, and a column nobody wrote a rule for is reported rather
// than skipped.

// Check is a table level CHECK constraint.
type Check struct {
	Name       string
	Definition string
	Columns    []string
	// Expr is the expression exactly as Postgres prints it, from
	// pg_get_expr(con.conbin, con.conrelid), without the CHECK wrapper.
	Expr string
}

// Covers reports whether this check references the given column.
func (c Check) Covers(column string) bool {
	for _, col := range c.Columns {
		if col == column {
			return true
		}
	}
	return false
}

// Enumerates reports whether this check limits the column to a fixed list of
// values. That is a category and not personal data.
func (c Check) Enumerates(column string) bool {
	if len(c.Columns) != 1 || c.Columns[0] != column {
		return false
	}
	col, ok := enumeratedColumn(c.Definition)
	return ok && col == column
}

// Table is one table and its columns.
type Table struct {
	// Engine is the datastore engine this table was read from, which decides
	// what its type names mean and how a statement addresses a row in it. Set
	// by whatever read the catalog. Empty means Postgres, which is what a
	// Table meant before there was a second engine, and an engine nobody has a
	// dialect for is refused rather than treated as Postgres.
	Engine string
	Schema string
	Name   string
	// Columns are in ordinal order, which is the order a person reading the
	// table would see them.
	Columns []ColumnInfo
	// PrimaryKey is the columns of the primary key, in order. Empty when the
	// table has none, which matters because chunked updates need something to
	// order by.
	PrimaryKey []string
	// Rows is the planner's estimate, used to size chunks and to report
	// progress. Postgres reports -1 when it has no estimate.
	Rows int64
	// AccessMethod is the table access method the engine stores this table
	// with, as pg_am names it. Empty for a store that has no such concept and
	// for a Table nobody read from a catalog; "heap" for an ordinary Postgres
	// table.
	//
	// It is here because the Postgres dialect's whole addressing scheme is a
	// heap guarantee wearing the clothes of a universal one. Every heap table
	// has a ctid, so a table with no primary key can still be rewritten one
	// row at a time, and that sentence stops being true the moment relam is
	// not the heap: measured against citus columnar on Postgres 17.2, even
	// `SELECT ctid FROM t` is refused with "UPDATE and CTID scans not
	// supported for ColumnarScan", and so is an UPDATE addressed by the
	// primary key, because that access method implements no UPDATE at all.
	// Nothing in the catalog says which of those an access method supports,
	// so the engine cannot ask; what it can do is know it is not on the heap
	// and refuse at planning time.
	AccessMethod string
	// Inherited says that other tables inherit from this one (INHERITS, which is
	// not partitioning). A plain statement on it reaches their rows as well, and
	// each of them is a table with a plan of its own, so this one is addressed
	// alone. Without that, both plans wrote the same rows, and a child's own column
	// kept production's values while the run reported it as masked.
	Inherited bool
	// The root plan also covers names and keys found only on partitions.
	subject             vocabularySubject
	partitionReferences []Reference
	// partitionReferencedBy are the foreign keys that point at one partition of this
	// table by itself. They stop a rewrite as those in ReferencedBy do, and are kept
	// apart because no other key can be joined through them.
	partitionReferencedBy []Reference
	// computes has the computed columns that read each column of this table.
	computes map[string][]string
	// detaching are the partitions of this table that a statement on it does not reach.
	detaching []detachedPart
	// mayUseReplica says that the login may take the replica role. It is only read when
	// a key is there that the login cannot check.
	mayUseReplica bool
	// stuckInReplica says why this session could not leave the replica role, if so.
	stuckInReplica string
	// ReferencedBy are the foreign keys, from any table, that point at columns of
	// this one, single column and composite. Rewriting a referenced column is
	// only possible when the constraint is ON UPDATE CASCADE, and the plan needs
	// to know that before the run, not on the table where it fails.
	ReferencedBy []Reference
	// References are the foreign keys this table holds, whatever table they point
	// at. The planner needs both lists: a key whose parent is not in the catalog is
	// still a key this table's rewritten column takes part in.
	References []Reference
	// UpdateTriggers are the names of the triggers that fire on UPDATE of this
	// table and are enabled, which a rewrite would run. The masking run disables
	// them for the chunk it is writing, and that needs more than a write
	// privilege.
	UpdateTriggers []string
	// UpdateRules are the names of the rules that act on UPDATE of this table
	// and are enabled. The run disables them with the triggers, so they need
	// the same role.
	UpdateRules []string
	// Owner is the role that owns the table.
	Owner string
	// TriggersControllable reports whether the role reading the catalog can
	// disable this table's triggers: it is the owner, a member of the owner role,
	// or a superuser. On a hosted platform's own tables (Supabase's storage
	// tables belong to supabase_storage_admin) it is not, and nothing the user
	// can do changes that.
	TriggersControllable bool
	// ReplicaAllowed reports whether the role may set session_replication_role,
	// the fallback that skips triggers when it cannot disable them.
	ReplicaAllowed bool
	// Checks are the table level CHECK constraints. Definition is the text
	// from pg_get_constraintdef, and Columns are the columns the expression
	// references, from conkey.
	Checks []Check
}

// ChecksOn returns every check that covers the given column, in the order
// they were read.
func (t Table) ChecksOn(column string) []Check {
	var out []Check
	for _, c := range t.Checks {
		if c.Covers(column) {
			out = append(out, c)
		}
	}
	return out
}

// heapAccessMethod is Postgres's own table access method, and the only one
// whose storage the addressing in this package may assume.
const heapAccessMethod = "heap"

// ColumnNamed returns a column by name, and the zero value when there is
// none, which is what a caller checking a field wants rather than an error.
func (t Table) ColumnNamed(name string) ColumnInfo {
	for _, c := range t.Columns {
		if c.Name == name {
			return c
		}
	}
	return ColumnInfo{}
}

// Qualified returns the schema qualified, quoted name.
func (t Table) Qualified() string { return quoteIdent(t.Schema) + "." + quoteIdent(t.Name) }

// String returns the readable name, for messages.
func (t Table) String() string { return t.Schema + "." + t.Name }

// ColumnInfo is one column as the database describes it.
type ColumnInfo struct {
	Name string
	// Type is the Postgres type name, such as text or timestamptz.
	Type string
	// SQLType is the type the way a cast accepts it, from format_type with the
	// column's length or precision. Type is information_schema's name, which is
	// USER-DEFINED for an enum or a domain and ARRAY for an array, and no cast
	// accepts either. It is what a key parameter is cast to, so the comparison
	// is on the column as stored and the key's index serves it.
	SQLType string
	// BareType is the type without its length or precision, as Postgres itself quotes
	// and qualifies it, so that a cast to it changes no value: bpchar for character(6).
	// For a domain that is no array it is the type under the domain.
	BareType string
	// Above names the tables this column is inherited from with INHERITS, as
	// schema.table. A rule for one of them covers the column here as well.
	Above []string
	// Enum reports that the column is an enum, or an array of one: a fixed list
	// of names the application matches by value, which holds no free text.
	Enum bool
	// Nullable reports whether the column accepts null, which decides whether
	// nullify is available for it.
	Nullable bool
	// Category is pg_type.typcategory: S for every kind of text, whatever its
	// name is and whatever extension or domain it came from, and C for a
	// composite. Empty for a store that has no such thing.
	Category string
	// Domain reports that the type is a domain, which can carry a constraint of
	// its own that no table level CHECK shows.
	Domain bool
	// DomainBase includes the length hidden by a domain's SQL name.
	DomainBase string
	// ShapeBlocked marks columns whose format affects routing, comparisons
	// or expressions the check probe cannot test.
	ShapeBlocked bool
	// The root plan must also exclude routing keys and keys declared
	// only on a partition from the ordinary word check.
	partitionKey bool
	// InUnique reports that some unique index reads this column, together with
	// others or inside an expression. A replacement that can repeat would
	// collide there, and the run would stop partway.
	InUnique bool
	// Unique reports whether a unique constraint or index covers this column
	// alone. A transform that does not preserve uniqueness cannot be used on
	// one, because the update would fail halfway through and leave the table
	// half masked.
	Unique bool
	// UniquePartial reports that a unique index with a WHERE clause covers this
	// column alone. It is kept apart from Unique because such an index leaves
	// some values out by design: GoTrue's token columns are unique only where
	// the value is not empty, so writing the empty string to all of them is
	// fine there and would not be under a full index.
	UniquePartial bool
	// UniqueNullsCollide reports that a unique index treats two NULLs as equal
	// (NULLS NOT DISTINCT, and not left out by a predicate), which is the only
	// way setting every row of the column to NULL can violate it.
	UniqueNullsCollide bool
	// ForeignKey names the column this one references, as schema.table.column,
	// when it does. Two columns joined by a foreign key have to mask
	// identically or the join breaks, and this is how the planner knows.
	ForeignKey string
	// Generated reports whether the database computes this column, in which
	// case it cannot be written to at all.
	Generated bool
}

// ReadCatalog reads the tables and columns of a database.
//
// It reads only what the user owns: system schemas are excluded, because
// masking pg_catalog is neither possible nor desirable, and a plan that listed
// them would bury the tables somebody actually has to look at.
func ReadCatalog(ctx context.Context, conn *pgx.Conn) ([]Table, error) {
	// Partitions are excluded, and that is a correctness fix rather than a
	// saving.
	//
	// information_schema reports a partitioned parent and every one of its
	// partitions as a BASE TABLE, so both used to be catalogued. They hold the
	// same rows: a partition is where the parent's rows live, and an UPDATE on
	// the parent rewrites every one of them. Cataloguing both meant masking
	// those rows twice.
	//
	// Twice would only be wasteful. The damage is that a rule names a table,
	// and `events` is not `events_2026_08`, so the parent got the rules
	// somebody wrote and each partition got the fail-closed default instead.
	// The partitions sort after the parent, so they ran last and won: a column
	// deliberately marked `preserve` on the parent was emptied through its
	// partition, and nothing said so.
	//
	// relispartition is the only reliable way to tell. A name convention is
	// not: a partition may be called anything.
	const query = `
-- Read from pg_catalog and not from information_schema, which shows a role only
-- the tables it has a privilege on. The plan reads the source as a role that
-- does not own Supabase's net and supabase_functions tables, the run reads the
-- branch as one that does, and the two disagreed about which columns existed
-- (fifth Posthouse proof). data_type reproduces information_schema's own
-- expression, so every classification below it is unchanged.
SELECT ns.nspname, cl.relname, att.attname,
       CASE WHEN ty.typtype = 'd' THEN
              CASE WHEN bt.typelem <> 0 AND bt.typlen = -1 THEN 'ARRAY'
                   WHEN nbt.nspname = 'pg_catalog' THEN format_type(ty.typbasetype, NULL)
                   ELSE 'USER-DEFINED' END
            ELSE
              CASE WHEN ty.typelem <> 0 AND ty.typlen = -1 THEN 'ARRAY'
                   WHEN nty.nspname = 'pg_catalog' THEN format_type(att.atttypid, NULL)
                   ELSE 'USER-DEFINED' END
       END AS data_type,
       format_type(att.atttypid, att.atttypmod) AS sql_type,
       -- A length of -1 and not NULL, which prints character for character(6) and bit for
       -- bit(8). A cast reads those as one character and one bit, and cuts the rest off.
       -- A cast to a domain cuts as well, so a single value gets the type under the domain,
       -- and the column itself refuses what is too long.
       CASE WHEN ty.typtype = 'd' AND NOT (bt.typelem <> 0 AND bt.typlen = -1) THEN (
         WITH RECURSIVE under(oid, base, typtype) AS (
           SELECT ty.oid, ty.typbasetype, ty.typtype
           UNION ALL SELECT t.oid, t.typbasetype, t.typtype FROM under JOIN pg_type t ON under.typtype = 'd' AND t.oid = under.base)
         SELECT format_type(under.oid, -1) FROM under WHERE under.typtype <> 'd')
         ELSE format_type(att.atttypid, -1) END AS bare_type,
       NOT (att.attnotnull OR ty.typnotnull) AS nullable,
       att.attgenerated <> '' OR att.attidentity <> '' AS generated,
       att.attnum,
       -- An enum, or an array of one: a fixed list of names, not free text.
       (ty.typtype = 'e' OR (ty.typtype = 'b' AND ty.typelem <> 0 AND
          EXISTS (SELECT 1 FROM pg_type e WHERE e.oid = ty.typelem AND e.typtype = 'e'))) AS is_enum,
       ty.typcategory::text AS category,
       ty.typtype = 'd' AS is_domain,
       CASE WHEN ty.typtype = 'd' THEN format_type(ty.typbasetype, ty.typtypmod) ELSE '' END,
       EXISTS (SELECT 1 FROM pg_collation co WHERE co.oid = att.attcollation AND NOT co.collisdeterministic),
       -- A partitioned parent holds no rows of its own and carries no access
       -- method, and masking addresses one through the parent, so reading
       -- relam off the parent alone would report "" for a tree whose leaves
       -- are all columnar and mask it by a ctid none of them has. The whole
       -- tree is walked rather than its direct children, because a partition
       -- of a partition is where a leaf actually lives, and the first non heap
       -- leaf is the answer: one is enough to make the parent unaddressable.
       COALESCE(
         CASE WHEN cl.relkind = 'p' THEN (
           SELECT pam.amname
           FROM pg_partition_tree(cl.oid) pt
           JOIN pg_class part ON part.oid = pt.relid
           JOIN pg_am pam ON pam.oid = part.relam
           WHERE pam.amname <> 'heap'
           ORDER BY pam.amname
           LIMIT 1
         ) END,
         am.amname, '') AS access_method
FROM pg_class cl
JOIN pg_namespace ns ON ns.oid = cl.relnamespace
JOIN pg_attribute att ON att.attrelid = cl.oid AND att.attnum > 0 AND NOT att.attisdropped
JOIN pg_type ty ON ty.oid = att.atttypid
JOIN pg_namespace nty ON nty.oid = ty.typnamespace
LEFT JOIN pg_type bt ON bt.oid = ty.typbasetype AND ty.typtype = 'd'
LEFT JOIN pg_namespace nbt ON nbt.oid = bt.typnamespace
LEFT JOIN pg_am am ON am.oid = cl.relam
WHERE cl.relkind IN ('r', 'p')
  AND NOT cl.relispartition
  AND ns.nspname NOT IN ('pg_catalog', 'information_schema')
  AND ns.nspname NOT LIKE 'pg_toast%'
ORDER BY ns.nspname, cl.relname, att.attnum`

	rows, err := conn.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("masking: reading the catalog: %w", err)
	}
	defer rows.Close()

	byTable := map[string]*Table{}
	var order []string
	for rows.Next() {
		var schema, table, column, dataType, sqlType, bareType, category, domainBase, accessMethod string
		var nullable, generated, isEnum, isDomain, blocked bool
		var position int
		if err := rows.Scan(&schema, &table, &column, &dataType, &sqlType, &bareType, &nullable, &generated,
			&position, &isEnum, &category, &isDomain, &domainBase, &blocked, &accessMethod); err != nil {
			return nil, fmt.Errorf("masking: reading the catalog: %w", err)
		}
		key := schema + "." + table
		if _, ok := byTable[key]; !ok {
			// Stamped rather than left to the empty default, so that a table
			// read from Postgres says so and the compatibility case in
			// DialectFor covers only values nothing read from a database.
			byTable[key] = &Table{
				Engine: enginePostgres, Schema: schema, Name: table, Rows: -1,
				AccessMethod: accessMethod,
			}
			order = append(order, key)
		}
		byTable[key].Columns = append(byTable[key].Columns, ColumnInfo{
			Name: column, Type: dataType, SQLType: sqlType, BareType: bareType, Nullable: nullable, Generated: generated, Enum: isEnum,
			Category: category, Domain: isDomain, DomainBase: domainBase, ShapeBlocked: blocked,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("masking: reading the catalog: %w", err)
	}

	if err := readKeys(ctx, conn, byTable); err != nil {
		return nil, err
	}
	if err := readUnique(ctx, conn, byTable); err != nil {
		return nil, err
	}
	if err := readShapeRestrictions(ctx, conn, byTable); err != nil {
		return nil, err
	}
	if err := readChecks(ctx, conn, byTable); err != nil {
		return nil, err
	}
	partitions := map[string]*Table{}
	if err := readAncestors(ctx, conn, byTable, partitions); err != nil {
		return nil, err
	}
	if err := readReferences(ctx, conn, byTable, partitions); err != nil {
		return nil, err
	}
	if err := readTriggers(ctx, conn, byTable); err != nil {
		return nil, err
	}
	computed, err := readComputed(ctx, conn)
	if err != nil {
		return nil, err
	}
	detaching, err := readDetaching(ctx, conn)
	if err != nil {
		return nil, err
	}
	stuck := ""
	if err := refuseReplicaSession(ctx, conn); errors.Is(err, triggers.ErrStuckInReplica) {
		stuck = strings.TrimPrefix(err.Error(), nothingWritten)
	} else if err != nil {
		return nil, err
	}
	unseen := false
	for name, t := range byTable {
		t.computes, t.detaching, t.stuckInReplica = computed[name], detaching[name], stuck
		unseen = unseen || slices.ContainsFunc(t.pointingHere(), func(r Reference) bool { return r.fk.unseen })
	}
	if unseen && mayUseReplica(ctx, conn) {
		for _, t := range byTable {
			t.mayUseReplica = true
		}
	}
	if err := readEstimates(ctx, conn, byTable); err != nil {
		return nil, err
	}

	out := make([]Table, 0, len(order))
	for _, key := range order {
		out = append(out, *byTable[key])
	}
	return out, nil
}

// An expression index like lower(email) also depends on the table itself.
// When it names columns too, check for a whole-row variable in either expression.
const indexReadsColumn = `a.attnum = ANY(idx.indkey) OR EXISTS (
  SELECT 1 FROM pg_depend d
  WHERE d.classid = 'pg_class'::regclass AND d.objid = idx.indexrelid
    AND d.refclassid = 'pg_class'::regclass AND d.refobjid = idx.indrelid
    AND (d.refobjsubid = a.attnum OR d.refobjsubid = 0 AND
         (idx.indexprs::text LIKE '%:varattno 0 %' OR idx.indpred::text LIKE '%:varattno 0 %'
          OR NOT EXISTS (SELECT FROM pg_depend col
            WHERE col.classid = d.classid AND col.objid = d.objid AND col.refclassid = d.refclassid
              AND col.refobjid = d.refobjid AND col.refobjsubid > 0))))`

// A leaf may have its own indexes or be partitioned on a different key.
// Match by name on the root, since physical column numbers can differ.
// An expression partition key has a zero slot. In that case avoid shape
// on the entire relation rather than guessing which columns feed it.
func readShapeRestrictions(ctx context.Context, conn *pgx.Conn, tables map[string]*Table) error {
	rows, err := conn.Query(ctx, `
WITH RECURSIVE view_inputs(relid, attnum) AS (
  /* Only materialized views are refreshed. UNION visits each input once. */
  SELECT oid, 0 FROM pg_class WHERE relkind = 'm'
  UNION
  SELECT d.refobjid, d.refobjsubid
  FROM view_inputs v
  JOIN pg_rewrite rw ON rw.ev_class = v.relid AND rw.ev_type = '1'
  JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = rw.oid
  WHERE d.refclassid = 'pg_class'::regclass AND d.refobjid <> v.relid
), restricted AS (
  SELECT v.relid, a.attname, true AS block_shape, false AS is_key
  FROM view_inputs v
  JOIN pg_attribute a ON a.attrelid = v.relid AND v.attnum IN (0, a.attnum)
  WHERE a.attnum > 0 AND NOT a.attisdropped
  UNION
  SELECT pt.partrelid, a.attname, pt.partstrat IN ('r', 'l'), true
  FROM pg_partitioned_table pt
  JOIN pg_attribute a ON a.attrelid = pt.partrelid AND a.attnum > 0 AND NOT a.attisdropped
  WHERE a.attnum = ANY(pt.partattrs) OR 0 = ANY(pt.partattrs)
  UNION
  SELECT con.conrelid, a.attname, false, true
  FROM pg_constraint con
  JOIN pg_class cl ON cl.oid = con.conrelid AND cl.relispartition
  JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = ANY(con.conkey)
  WHERE con.contype = 'f'
  UNION
  SELECT idx.indrelid, a.attname,
         idx.indexprs IS NOT NULL OR idx.indpred IS NOT NULL OR idx.indisexclusion OR nondeterministic, idx.indisunique
  FROM pg_index idx
  JOIN pg_class cl ON cl.oid = idx.indrelid
  JOIN pg_attribute a ON a.attrelid = idx.indrelid AND a.attnum > 0 AND NOT a.attisdropped
  CROSS JOIN LATERAL (SELECT EXISTS (SELECT 1 FROM pg_collation co
    WHERE co.oid = ANY(idx.indcollation) AND NOT co.collisdeterministic) AS nondeterministic) coll
  WHERE (idx.indexprs IS NOT NULL OR idx.indpred IS NOT NULL OR idx.indisexclusion OR nondeterministic
         OR (cl.relispartition AND idx.indisunique))
    AND (`+indexReadsColumn+`)
  UNION
  SELECT def.adrelid, a.attname, true, false
  FROM pg_attrdef def
  JOIN pg_attribute dest ON dest.attrelid = def.adrelid AND dest.attnum = def.adnum
  JOIN pg_depend d ON d.classid = 'pg_attrdef'::regclass AND d.objid = def.oid
                  AND d.refclassid = 'pg_class'::regclass AND d.refobjid = def.adrelid
  JOIN pg_attribute a ON a.attrelid = def.adrelid AND d.refobjsubid IN (0, a.attnum)
  WHERE dest.attgenerated <> '' AND a.attnum > 0 AND a.attnum <> def.adnum
  UNION
  /* A check local to a partition is absent from the root's proof. */
  SELECT con.conrelid, a.attname, true, false
  FROM pg_constraint con
  JOIN pg_class part ON part.oid = con.conrelid AND part.relispartition
  JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = ANY(con.conkey)
  WHERE con.contype = 'c' AND con.conislocal
  UNION
  /* A constraint trigger can read any column of the row. */
  SELECT tg.tgrelid, a.attname, true, false
  FROM pg_trigger tg
  JOIN pg_constraint con ON con.oid = tg.tgconstraint AND con.contype = 't'
  JOIN pg_attribute a ON a.attrelid = tg.tgrelid AND a.attnum > 0 AND NOT a.attisdropped
  WHERE (tg.tgtype & 16) <> 0
)
SELECT DISTINCT ns.nspname, root.relname, r.attname, r.block_shape, r.is_key
FROM restricted r
JOIN pg_class cl ON cl.oid = r.relid
JOIN pg_class root ON root.oid = CASE WHEN cl.relispartition THEN pg_partition_root(cl.oid)::oid ELSE cl.oid END
JOIN pg_namespace ns ON ns.oid = root.relnamespace`)
	if err != nil {
		return fmt.Errorf("masking: reading code restrictions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, name string
		var blockShape, key bool
		if err := rows.Scan(&schema, &table, &name, &blockShape, &key); err != nil {
			return fmt.Errorf("masking: reading code restrictions: %w", err)
		}
		if t := tables[schema+"."+table]; t != nil {
			for i := range t.Columns {
				if t.Columns[i].Name == name {
					t.Columns[i].ShapeBlocked = t.Columns[i].ShapeBlocked || blockShape
					t.Columns[i].partitionKey = t.Columns[i].partitionKey || key
				}
			}
		}
	}
	return rows.Err()
}

// readKeys fills in primary keys and foreign key references.
func readKeys(ctx context.Context, conn *pgx.Conn, tables map[string]*Table) error {
	const query = `
-- contype is Postgres's internal single byte char type, which does not scan
-- into a string, so it is cast rather than decoded specially.
SELECT ns.nspname, cl.relname, con.contype::text,
       att.attname,
       fns.nspname, fcl.relname, fatt.attname,
       k.ord
FROM pg_constraint con
JOIN pg_class cl ON cl.oid = con.conrelid
JOIN pg_namespace ns ON ns.oid = cl.relnamespace
JOIN LATERAL unnest(con.conkey) WITH ORDINALITY AS k(attnum, ord) ON TRUE
JOIN pg_attribute att ON att.attrelid = con.conrelid AND att.attnum = k.attnum
LEFT JOIN pg_class fcl ON fcl.oid = con.confrelid
LEFT JOIN pg_namespace fns ON fns.oid = fcl.relnamespace
LEFT JOIN LATERAL unnest(con.confkey) WITH ORDINALITY AS fk(attnum, ord) ON fk.ord = k.ord
LEFT JOIN pg_attribute fatt ON fatt.attrelid = con.confrelid AND fatt.attnum = fk.attnum
WHERE con.contype IN ('p', 'f')
  AND ns.nspname NOT IN ('pg_catalog', 'information_schema')
ORDER BY ns.nspname, cl.relname, con.contype, k.ord`

	rows, err := conn.Query(ctx, query)
	if err != nil {
		return fmt.Errorf("masking: reading keys: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var schema, table, contype, column string
		var fSchema, fTable, fColumn *string
		var ord int
		if err := rows.Scan(&schema, &table, &contype, &column,
			&fSchema, &fTable, &fColumn, &ord); err != nil {
			return fmt.Errorf("masking: reading keys: %w", err)
		}
		t, ok := tables[schema+"."+table]
		if !ok {
			continue
		}
		switch contype {
		case "p":
			t.PrimaryKey = append(t.PrimaryKey, column)
		case "f":
			if fSchema == nil || fTable == nil || fColumn == nil {
				continue
			}
			for i := range t.Columns {
				if t.Columns[i].Name == column {
					t.Columns[i].ForeignKey = *fSchema + "." + *fTable + "." + *fColumn
				}
			}
		}
	}
	return rows.Err()
}

// readUnique marks columns covered by a single column unique constraint.
func readUnique(ctx context.Context, conn *pgx.Conn, tables map[string]*Table) error {
	const query = `
SELECT ns.nspname, cl.relname, att.attname, idx.indpred IS NOT NULL,
       -- Two NULLs collide only under NULLS NOT DISTINCT (PG 15 and later; read
       -- through to_jsonb so an older server, which has no such column, answers
       -- false), and not even then when the index leaves NULL out with a
       -- predicate that says so.
       COALESCE((to_jsonb(idx)->>'indnullsnotdistinct')::boolean, false)
         AND NOT (idx.indpred IS NOT NULL
                  AND pg_get_expr(idx.indpred, idx.indrelid) ILIKE '%' || att.attname || '%IS NOT NULL%')
FROM pg_index idx
JOIN pg_class cl ON cl.oid = idx.indrelid
JOIN pg_namespace ns ON ns.oid = cl.relnamespace
JOIN pg_attribute att ON att.attrelid = idx.indrelid AND att.attnum = idx.indkey[0]
WHERE idx.indisunique AND array_length(idx.indkey::int[], 1) = 1
  AND ns.nspname NOT IN ('pg_catalog', 'information_schema')`

	rows, err := conn.Query(ctx, query)
	if err != nil {
		return fmt.Errorf("masking: reading unique constraints: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var schema, table, column string
		var partial, nullsCollide bool
		if err := rows.Scan(&schema, &table, &column, &partial, &nullsCollide); err != nil {
			return fmt.Errorf("masking: reading unique constraints: %w", err)
		}
		t, ok := tables[schema+"."+table]
		if !ok {
			continue
		}
		for i := range t.Columns {
			if t.Columns[i].Name == column {
				if nullsCollide {
					t.Columns[i].UniqueNullsCollide = true
				}
				if partial {
					t.Columns[i].UniquePartial = true
				} else {
					t.Columns[i].Unique = true
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return readInUnique(ctx, conn, tables)
}

// readInUnique marks every column a unique index reads. A column inside an
// expression, as in lower(email), or in a predicate, is not in indkey, and the
// index depends on it, so both are asked.
func readInUnique(ctx context.Context, conn *pgx.Conn, tables map[string]*Table) error {
	rows, err := conn.Query(ctx, `
SELECT DISTINCT ns.nspname, cl.relname, a.attname
FROM pg_index idx
JOIN pg_class cl ON cl.oid = idx.indrelid
JOIN pg_namespace ns ON ns.oid = cl.relnamespace
JOIN pg_attribute a ON a.attrelid = idx.indrelid AND a.attnum > 0 AND NOT a.attisdropped
WHERE idx.indisunique
  AND ns.nspname NOT IN ('pg_catalog', 'information_schema')
  AND (`+indexReadsColumn+`)`)
	if err != nil {
		return fmt.Errorf("masking: reading unique indexes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, column string
		if err := rows.Scan(&schema, &table, &column); err != nil {
			return fmt.Errorf("masking: reading unique indexes: %w", err)
		}
		t, ok := tables[schema+"."+table]
		if !ok {
			continue
		}
		for i := range t.Columns {
			if t.Columns[i].Name == column {
				t.Columns[i].InUnique = true
			}
		}
	}
	return rows.Err()
}

// readChecks reads table level CHECK constraints.
func readChecks(ctx context.Context, conn *pgx.Conn, tables map[string]*Table) error {
	const query = `
SELECT ns.nspname, cl.relname, con.conname::text,
       pg_get_constraintdef(con.oid),
       pg_get_expr(con.conbin, con.conrelid),
       ARRAY(
         SELECT att.attname::text
         FROM unnest(con.conkey) AS k(attnum)
         JOIN pg_attribute att ON att.attrelid = con.conrelid AND att.attnum = k.attnum
         ORDER BY att.attnum
       )
FROM pg_constraint con
JOIN pg_class cl ON cl.oid = con.conrelid
JOIN pg_namespace ns ON ns.oid = cl.relnamespace
WHERE con.contype = 'c'
  AND con.conrelid <> 0
  AND ns.nspname NOT IN ('pg_catalog', 'information_schema')
ORDER BY ns.nspname, cl.relname, con.conname`

	rows, err := conn.Query(ctx, query)
	if err != nil {
		return fmt.Errorf("masking: reading check constraints: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var schema, table, name, definition, expr string
		var columns []string
		if err := rows.Scan(&schema, &table, &name, &definition, &expr, &columns); err != nil {
			return fmt.Errorf("masking: reading check constraints: %w", err)
		}
		t, ok := tables[schema+"."+table]
		if !ok {
			continue
		}
		t.Checks = append(t.Checks, Check{
			Name:       name,
			Definition: definition,
			Columns:    columns,
			Expr:       expr,
		})
	}
	return rows.Err()
}

// readEstimates fills in the planner's row counts.
//
// The estimate rather than a count, because counting every row of every table
// to decide how to chunk them would read the whole database before masking any
// of it, and the number is only used to size the work.
func readEstimates(ctx context.Context, conn *pgx.Conn, tables map[string]*Table) error {
	// Count only leaves. One unknown leaf makes the whole estimate unknown.
	const query = `
SELECT ns.nspname, cl.relname,
       CASE WHEN cl.relkind = 'p' THEN (
         SELECT CASE WHEN bool_or(part.reltuples < 0) THEN -1
                     ELSE coalesce(sum(part.reltuples::bigint), 0) END
         FROM pg_partition_tree(cl.oid) tree
         JOIN pg_class part ON part.oid = tree.relid
         WHERE tree.isleaf
       ) ELSE cl.reltuples END::bigint AS estimate,
       cl.relkind = 'r' AND EXISTS (SELECT 1 FROM pg_inherits inh WHERE inh.inhparent = cl.oid) AS inherited
FROM pg_class cl
JOIN pg_namespace ns ON ns.oid = cl.relnamespace
WHERE cl.relkind IN ('r', 'p')
  AND NOT cl.relispartition
  AND ns.nspname NOT IN ('pg_catalog', 'information_schema')`

	rows, err := conn.Query(ctx, query)
	if err != nil {
		return fmt.Errorf("masking: reading row estimates: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var schema, table string
		var estimate int64
		var inherited bool
		if err := rows.Scan(&schema, &table, &estimate, &inherited); err != nil {
			return fmt.Errorf("masking: reading row estimates: %w", err)
		}
		if t, ok := tables[schema+"."+table]; ok {
			t.Rows, t.Inherited = estimate, inherited
		}
	}
	return rows.Err()
}

// readAncestors notes on every inherited column which tables it comes from.
// Partitions have only the root plan, so report their names to the root.
//
// A table that others inherit from is written alone, so a rule somebody wrote for
// it has to be found from the tables below it, where the same column stands again.
func readAncestors(ctx context.Context, conn *pgx.Conn, tables, partitions map[string]*Table) error {
	rows, err := conn.Query(ctx, `
WITH RECURSIVE above AS (
  SELECT i.inhrelid AS child, i.inhparent AS parent
  FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid AND c.relkind = 'r' AND NOT c.relispartition
  UNION
  SELECT above.child, i.inhparent FROM above JOIN pg_inherits i ON i.inhrelid = above.parent
)
SELECT cn.nspname || '.' || c.relname, pn.nspname, p.relname, a.attname::text, false
FROM above
JOIN pg_class c ON c.oid = above.child JOIN pg_namespace cn ON cn.oid = c.relnamespace
JOIN pg_class p ON p.oid = above.parent JOIN pg_namespace pn ON pn.oid = p.relnamespace
JOIN pg_attribute a ON a.attrelid = p.oid AND a.attnum > 0 AND NOT a.attisdropped
UNION ALL
/* The child is about the same subject in the columns it adds. */
SELECT cn.nspname || '.' || c.relname, pn.nspname, p.relname, '', false
FROM above
JOIN pg_class c ON c.oid = above.child JOIN pg_namespace cn ON cn.oid = c.relnamespace
JOIN pg_class p ON p.oid = above.parent JOIN pg_namespace pn ON pn.oid = p.relnamespace
UNION ALL
SELECT rn.nspname || '.' || root.relname, pn.nspname, part.relname, '', true
FROM pg_class part JOIN pg_namespace pn ON pn.oid = part.relnamespace
JOIN pg_class root ON root.oid = pg_partition_root(part.oid)::oid
JOIN pg_namespace rn ON rn.oid = root.relnamespace
WHERE part.relispartition AND part.relkind IN ('r', 'p', 'f')
ORDER BY 1, 2, 3, 4`)
	if err != nil {
		return fmt.Errorf("masking: reading which tables inherit: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var target, schema, name, column string
		var partition bool
		if err := rows.Scan(&target, &schema, &name, &column, &partition); err != nil {
			return fmt.Errorf("masking: reading which tables inherit: %w", err)
		}
		t, ok := tables[target]
		if !ok {
			continue
		}
		related := schema + "." + name
		if column == "" {
			t.subject.include(schema, name)
			if partition {
				partitions[related] = t
			}
			continue
		}
		for i := range t.Columns {
			if t.Columns[i].Name == column {
				t.Columns[i].Above = append(t.Columns[i].Above, related)
			}
		}
	}
	return rows.Err()
}

// quoteIdent quotes an identifier for use in a statement.
//
// Every identifier that reaches SQL goes through this, including ones that
// came from the catalog. They are not user input today, and a table named by
// somebody who read this code and added a path from the manifest would be, so
// the quoting is unconditional rather than reasoned about per call site.
func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// SortTables orders tables so that a person reading a plan sees them the same
// way twice.
func SortTables(tables []Table) {
	sort.Slice(tables, func(i, j int) bool {
		if tables[i].Schema != tables[j].Schema {
			return tables[i].Schema < tables[j].Schema
		}
		return tables[i].Name < tables[j].Name
	})
}

// Reference is one foreign key that points at a table, as pg_constraint has it.
type Reference struct {
	// Constraint is the foreign key's name.
	Constraint string
	// Child is the table that holds it, as schema.table, and ChildColumns the
	// columns on that side.
	Child        string
	ChildColumns []string
	// Parent is the table it references, as schema.table. ParentColumns are the
	// referenced columns on that table.
	Parent        string
	ParentColumns []string
	// OnUpdate is the constraint's update action: a no action, r restrict,
	// c cascade, n set null, d set default.
	OnUpdate string
	// NotValid reports a constraint added with NOT VALID and never validated, so
	// rows from before it may hold anything.
	NotValid bool
	// OnDelete is the delete action, with the same letters.
	OnDelete string
	// fk is everything else the database says about the key.
	fk foreignKey
}

// childPlan names the table whose plan writes the rows that hold the key.
func (r Reference) childPlan() string { return cmp.Or(r.fk.childRoot, r.Child) }

// Cascades reports whether updating the referenced key updates the child rows.
func (r Reference) Cascades() bool { return r.OnUpdate == "c" }

// pointingHere are the foreign keys that point at this table or at one partition
// of it.
func (t Table) pointingHere() []Reference {
	return slices.Concat(t.ReferencedBy, t.partitionReferencedBy)
}

// readReferences attaches every foreign key to the table it points at.
func readReferences(ctx context.Context, conn *pgx.Conn, tables, partitions map[string]*Table) error {
	fks, err := readForeignKeys(ctx, conn)
	if err != nil {
		return err
	}
	for _, f := range fks {
		// A leaf's key tells us about the row, but cannot join the root's keys.
		child, parent := partitions[f.child()], partitions[f.parent()]
		if child != nil || parent != nil {
			if child == nil {
				child = tables[f.child()]
			}
			if child != nil {
				target := f.parent()
				if parent != nil {
					target = parent.String()
				}
				child.partitionReferences = append(child.partitionReferences, Reference{Parent: target, ChildColumns: f.childCols})
			}
		}
		if t, ok := tables[f.parentRoot]; ok {
			t.partitionReferencedBy = append(t.partitionReferencedBy, Reference{
				Constraint: f.name, Child: f.child(), ChildColumns: f.childCols,
				Parent: f.parent(), ParentColumns: f.parentCols, OnUpdate: f.onUpdate, OnDelete: f.onDelete, NotValid: f.notValid, fk: f,
			})
			continue
		}
		t, ok := tables[f.parent()]
		if !ok {
			continue
		}
		t.ReferencedBy = append(t.ReferencedBy, Reference{
			Constraint: f.name, Child: f.child(), ChildColumns: f.childCols,
			Parent: f.parent(), ParentColumns: f.parentCols, OnUpdate: f.onUpdate, OnDelete: f.onDelete, NotValid: f.notValid, fk: f,
		})
		if c, ok := tables[f.child()]; ok {
			c.References = append(c.References, Reference{
				Constraint: f.name, Child: f.child(), ChildColumns: f.childCols,
				Parent: f.parent(), ParentColumns: f.parentCols, OnUpdate: f.onUpdate, OnDelete: f.onDelete, NotValid: f.notValid, fk: f,
			})
		}
	}
	return nil
}

// readTriggers records, for every table with UPDATE triggers or rules, what
// they are and whether the role connected can switch them off.
func readTriggers(ctx context.Context, conn *pgx.Conn, tables map[string]*Table) error {
	var super bool
	if err := conn.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil {
		return fmt.Errorf("masking: reading the connected role: %w", err)
	}
	replica := super
	if !super {
		// PG 15 and later. An older server has no such privilege, so only a
		// superuser may set the parameter there.
		var ok bool
		if err := conn.QueryRow(ctx, `SELECT has_parameter_privilege(current_user, 'session_replication_role', 'SET')`).Scan(&ok); err == nil {
			replica = ok
		}
	}
	rows, err := conn.Query(ctx, `
SELECT ns.nspname, cl.relname, pg_get_userbyid(cl.relowner), tg.tgname::text,
       pg_has_role(current_user, cl.relowner, 'USAGE'), false
FROM pg_trigger tg
JOIN pg_class cl ON cl.oid = tg.tgrelid
JOIN pg_namespace ns ON ns.oid = cl.relnamespace
WHERE NOT tg.tgisinternal AND (tg.tgtype & 16) <> 0 AND tg.tgenabled IN ('O', 'A')
UNION ALL
SELECT ns.nspname, cl.relname, pg_get_userbyid(cl.relowner), rw.rulename::text,
       pg_has_role(current_user, cl.relowner, 'USAGE'), true
FROM pg_rewrite rw
JOIN pg_class cl ON cl.oid = rw.ev_class
JOIN pg_namespace ns ON ns.oid = cl.relnamespace
WHERE rw.ev_type = '2' AND rw.ev_enabled IN ('O', 'A')
ORDER BY 1, 2, 6, 4`)
	if err != nil {
		return fmt.Errorf("masking: reading the triggers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, table, owner, name string
		var member, rule bool
		if err := rows.Scan(&schema, &table, &owner, &name, &member, &rule); err != nil {
			return fmt.Errorf("masking: reading the triggers: %w", err)
		}
		t, ok := tables[schema+"."+table]
		if !ok {
			continue
		}
		if rule {
			t.UpdateRules = append(t.UpdateRules, name)
		} else {
			t.UpdateTriggers = append(t.UpdateTriggers, name)
		}
		t.Owner = owner
		t.TriggersControllable = super || member
		t.ReplicaAllowed = replica
	}
	return rows.Err()
}
