package masking

import (
	"fmt"
	"strings"
)

// enginePostgres is the engine name a manifest datastore declares for the
// store this package was written against.
const enginePostgres = "postgres"

func init() { RegisterDialect(postgresDialect{}) }

// postgresDialect is the dialect every statement in this package used to be,
// written down rather than assumed.
//
// The type vocabulary is the identity mapping because Postgres names are the
// canonical ones, and the row key is ctid when there is no primary key.
type postgresDialect struct{}

func (postgresDialect) Engine() string { return enginePostgres }

// Canonical is the identity, because the canonical vocabulary IS the Postgres
// one. Written out rather than left implicit so that the projection law the
// conformance suite checks holds here too.
func (postgresDialect) Canonical(dataType string) string { return dataType }

func (postgresDialect) QuoteIdent(name string) string { return quoteIdent(name) }

func (postgresDialect) Qualify(t Table) string { return t.Qualified() }

// alone is the word that keeps a statement on a table's own rows when other
// tables inherit from it (Table.Inherited).
func alone(t Table) string {
	if t.Inherited {
		return "ONLY "
	}
	return ""
}

// Placeholder is Postgres's own positional parameter.
func (postgresDialect) Placeholder(n int) string { return fmt.Sprintf("$%d", n) }

// Unaddressable refuses a table Postgres does not store on the heap.
//
// Every HEAP table has a ctid, so every heap table can be rewritten one row at
// a time. A heap table with no primary key cannot be RESUMED, which is a
// different fact and the plan already says it: the chunk size is zero and the
// plan prints "in one statement (no primary key to chunk on)".
//
// This used to return empty for everything, and the sentence above was written
// as though it were about Postgres rather than about the heap. A table created
// `USING <am>` from an extension is still relkind 'r' and still a BASE TABLE in
// information_schema, so it was catalogued, planned, and written to by both of
// this dialect's addressing schemes, and neither of them is available on an
// access method that does not implement them. Measured against citus columnar
// on Postgres 17.2: `SELECT ctid::text FROM t` is refused outright with "UPDATE
// and CTID scans not supported for ColumnarScan", and so is `UPDATE t SET ...
// WHERE id = 2`, because that access method implements no UPDATE at all even
// though it will happily accept a PRIMARY KEY on the column. So neither the
// keyless path nor the keyed one survives, and which of the two an access
// method supports is not a question the catalog can answer: pg_am records the
// handler and nothing about what the handler implements.
//
// Refused rather than attempted, for the reason every other entry in
// checkFeasible is: the executor would discover this partway through a table,
// and a masking run that stops halfway leaves data neither real nor safe. The
// refusal is narrow, because Assign only consults it for a column masking
// would actually REWRITE: a table on a custom access method that is preserved,
// or that holds nothing a rule matches, goes through untouched, which is what
// lets a golden carry one at all.
func (postgresDialect) Unaddressable(t Table) string {
	// Empty is what a partitioned parent whose leaves are all heap reports,
	// and what a Table built by hand rather than read from a catalog carries.
	// Neither is a custom access method, and treating them as one would refuse
	// every masking run in the second case.
	if t.AccessMethod == "" || t.AccessMethod == heapAccessMethod {
		return ""
	}
	return "this table is stored with the " + t.AccessMethod + " access method rather than " +
		"the heap, and an access method need implement neither the ctid a keyless rewrite " +
		"addresses a row by nor the UPDATE a keyed one runs, so masking cannot rewrite it a " +
		"row at a time; give the column a rule that preserves it, or move the column out of " +
		"a table this engine cannot rewrite"
}

// RowKey reads a row's address out of a chunk: every column of the primary key,
// in key order, each rendered as text on the way out.
//
// EVERY column, not the first. A row of a table keyed on (tenant_id, id) is not
// named by its tenant, and addressing it by one used to rewrite every row of the
// tenant with one row's masked values and page past the rest of the tenant
// unvisited.
//
// Text on the way out only. A ctid read natively arrives as a struct that
// formats as nothing a comparison will match, which once produced an update
// that silently changed no rows, and one string per column is what the executor
// carries whatever the key's types are. The comparisons below never cast the
// column.
//
// A table with no primary key is addressed by ctid, the physical row
// identifier, which is only meaningful inside the transaction that read it.
// That is why such a table cannot be resumed.
//
// A ctid names a row only inside one table, and a partitioned table or an
// inheritance parent is read and rewritten through the parent: two partitions
// each hold a row at (0,1). So the address is the table the row lives in and
// the ctid there, as one value, "tableoid/ctid", which is what keeps one
// statement to one row.
func (postgresDialect) RowKey(tp TablePlan) []string {
	if len(tp.OrderBy) == 0 {
		return []string{"tableoid::text || '/' || ctid::text"}
	}
	out := make([]string, len(tp.OrderBy))
	for i, k := range tp.OrderBy {
		out[i] = quoteIdent(k) + "::text"
	}
	return out
}

// keyColumns renders the primary key as the table stores it, for a comparison
// or an order. One column is itself; several are a row value, which Postgres
// compares column by column, in order, and serves from the key's index.
func (postgresDialect) keyColumns(tp TablePlan) string {
	names := make([]string, len(tp.OrderBy))
	for i, k := range tp.OrderBy {
		names[i] = quoteIdent(k)
	}
	if len(names) == 1 {
		return names[0]
	}
	return "(" + strings.Join(names, ", ") + ")"
}

// keyParameters renders one parameter per key column, numbered from first, each
// cast to its column's type.
//
// THE PARAMETER IS CAST, NEVER THE COLUMN. key::text compared with a text
// parameter is an expression no btree serves, so every chunk read and every row
// update used to scan the whole table: 78 milliseconds a chunk and 13 a row on
// two hundred thousand rows. The type is the catalog's format_type, with its
// length or precision, so an enum, a domain or char(3) is named the way a cast
// accepts, and a value read out of the column always fits it. A key column the
// catalog did not describe is left uncast, and Postgres infers the parameter's
// type from the column it is compared with.
func (d postgresDialect) keyParameters(tp TablePlan, first int) string {
	params := make([]string, len(tp.OrderBy))
	for i, k := range tp.OrderBy {
		p := d.Placeholder(first + i)
		if typ := tp.Table.ColumnNamed(k).SQLType; typ != "" {
			p += "::" + typ
		}
		params[i] = p
	}
	if len(params) == 1 {
		return params[0]
	}
	return "(" + strings.Join(params, ", ") + ")"
}

// SelectChunk builds the read for one chunk.
//
// Keyset pagination on the whole key: the rows after the last address masked,
// in the key's own order. A boundary that falls inside a run of rows sharing
// their first key column resumes inside that run rather than after it, which is
// the page the first column alone used to skip.
func (d postgresDialect) SelectChunk(tp TablePlan, after []string) Query {
	cols := make([]string, 0, len(tp.Columns)+len(tp.OrderBy)+1)
	cols = append(cols, d.RowKey(tp)...)
	for _, c := range tp.Columns {
		// An array column is read as its text literal, which is what the each:
		// transforms parse. Natively it arrives as a Go slice, which would be
		// flattened to a string no parser could read back.
		// A uuid column arrives as pgx's [16]byte, which a transform would see
		// as "[115 2 ...]" and uuid_remap would refuse (fourth proof, P4-7), so
		// it is read as text for the same reason. json and jsonb arrive as a Go map.
		// Shape probes read ::text too. Strip CHAR padding on both paths
		// so the writer does not mistake padding for customer whitespace.
		if c.Transform == shapeRemap || c.Column.Type == "ARRAY" || strings.EqualFold(c.Column.Type, "uuid") || holdsJSON(c.Column) {
			cols = append(cols, quoteIdent(c.Column.Name)+"::text AS "+quoteIdent(c.Column.Name))
		} else {
			cols = append(cols, quoteIdent(c.Column.Name))
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "SELECT %s FROM %s%s", strings.Join(cols, ", "), alone(tp.Table), d.Qualify(tp.Table))
	if tp.where != "" {
		// Read whole, without pages (maskUnreached).
		return Query{SQL: b.String() + " WHERE " + tp.where}
	}
	if len(tp.OrderBy) == 0 {
		// No key, so no order a resume could rely on. The plan masks such a
		// table in one statement, and a preview only needs some rows.
		if tp.ChunkSize > 0 {
			fmt.Fprintf(&b, " LIMIT %d", tp.ChunkSize)
		}
		return Query{SQL: b.String()}
	}

	var args []any
	if len(after) == len(tp.OrderBy) {
		fmt.Fprintf(&b, " WHERE %s > %s", d.keyColumns(tp), d.keyParameters(tp, 1))
		for _, v := range after {
			args = append(args, v)
		}
	}
	// QUALIFIED WITH THE TABLE, because this read selects each key column cast
	// to text, and Postgres resolves a bare name in ORDER BY to an OUTPUT column
	// before a table column. "tenant_id"::text is output under the name
	// tenant_id, so ORDER BY "tenant_id" sorted the text of the key while the
	// bound above compared the key as stored. That was a Sort over a Seq Scan on
	// every chunk, and a page cut off by LIMIT in one order and bounded in
	// another, which skips rows. A qualified name can only mean the table's own
	// column.
	order := make([]string, len(tp.OrderBy))
	for i, k := range tp.OrderBy {
		order[i] = d.Qualify(tp.Table) + "." + quoteIdent(k)
	}
	fmt.Fprintf(&b, " ORDER BY %s", strings.Join(order, ", "))
	if tp.ChunkSize > 0 {
		fmt.Fprintf(&b, " LIMIT %d", tp.ChunkSize)
	}
	return Query{SQL: b.String(), Args: args}
}

// Update rewrites the planned columns of one row, addressed by its whole
// primary key, or by the table it lives in and its ctid when it has none.
//
// The address is the first parameters, one per key column, and the masked
// values follow in the plan's column order. ctid is compared as a tid, which is
// a TID scan, where ctid::text was a scan of the whole table to find one row.
//
// Array columns are written as text literals and must be cast to the array type
// so that Postgres knows the element type (especially for empty arrays).
// The cast uses ::text::array_type where array_type comes from the catalog's
// BareType (format_type with a typmod of -1), which is quoted and schema qualified
// by Postgres itself. For a hand built Table without BareType, the bare
// placeholder is used.
func (d postgresDialect) Update(tp TablePlan) Statement {
	width := tp.AddressWidth()
	names := make([]string, 0, len(tp.Columns))
	sets := make([]string, 0, len(tp.Columns))
	for i, c := range tp.Columns {
		names = append(names, c.Column.Name)
		placeholder := d.Placeholder(width + i + 1)
		// Array columns need an explicit cast from text to the array type.
		if c.Column.Type == "ARRAY" {
			if c.Column.BareType != "" {
				// BareType from the catalog is format_type(att.atttypid, -1),
				// e.g. "bpchar[]", "character varying[]", "numeric[]", or a quoted domain
				// array like "\"odd (name)\"[]". It is exactly what a cast needs.
				placeholder += "::text::" + c.Column.BareType
			}
			// If BareType is empty (hand built Table), use the bare placeholder.
		}
		sets = append(sets, fmt.Sprintf("%s = %s", quoteIdent(c.Column.Name), placeholder))
	}

	// Both halves of the address are compared as what they are, so the row is
	// still found by a TID scan.
	where := "tableoid = split_part(" + d.Placeholder(1) + ", '/', 1)::oid AND ctid = split_part(" +
		d.Placeholder(1) + ", '/', 2)::tid"
	if len(tp.OrderBy) > 0 {
		where = d.keyColumns(tp) + " = " + d.keyParameters(tp, 1)
	}
	return Statement{
		SQL: fmt.Sprintf("UPDATE %s%s SET %s WHERE %s",
			alone(tp.Table), d.Qualify(tp.Table), strings.Join(sets, ", "), where),
		Table: tp.Table.String(), Columns: names,
		Keyed: len(tp.OrderBy) > 0,
	}
}

// updateAtOnce is Update for many rows in one statement. Each parameter is the list of
// what Update takes for one row, as text, so every value is cast to its column's type
// without the length, and the column refuses a value that is too long as it does in Update.
func updateAtOnce(tp TablePlan) string {
	d := postgresDialect{}
	width := tp.AddressWidth()
	lists, names := make([]string, width+len(tp.Columns)), make([]string, width+len(tp.Columns))
	for i := range lists {
		lists[i], names[i] = d.Placeholder(i+1)+"::text[]", fmt.Sprintf("af_value_%d", i+1)
	}
	sets := make([]string, len(tp.Columns))
	for i, c := range tp.Columns {
		sets[i] = quoteIdent(c.Column.Name) + " = af_rows." + names[width+i]
		if c.Column.BareType != "" {
			sets[i] += "::" + c.Column.BareType
		}
	}
	where := make([]string, 0, width)
	for i, k := range tp.OrderBy {
		value := "af_rows." + names[i]
		if typ := tp.Table.ColumnNamed(k).SQLType; typ != "" {
			value += "::" + typ
		}
		where = append(where, quoteIdent(k)+" = "+value)
	}
	if len(where) == 0 {
		where = []string{"tableoid = split_part(af_rows.af_value_1, '/', 1)::oid", "ctid = split_part(af_rows.af_value_1, '/', 2)::tid"}
	}
	return fmt.Sprintf("UPDATE %s%s SET %s FROM unnest(%s) AS af_rows(%s) WHERE %s",
		alone(tp.Table), d.Qualify(tp.Table), strings.Join(sets, ", "),
		strings.Join(lists, ", "), strings.Join(names, ", "), strings.Join(where, " AND "))
}
