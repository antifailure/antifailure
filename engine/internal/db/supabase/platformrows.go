package supabase

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// platformSchemas are the schemas whose tables Supabase creates on every branch
// and whose rows the copy is not meant to bring across, except for the tables in
// carriedPlatformTables. The masking rules leave such a table alone, on the
// strength of that design, so the design is checked rather than trusted.
var platformSchemas = []string{"auth", "storage", "realtime"}

// PlatformFingerprints records, for every table of the platform schemas the copy
// does not carry, what is in it now: the row count and the highest transaction
// id that wrote a row (a table that was only counted, a partitioned parent, is
// counted alone). A branch's own platform tables hold rows from the first
// minute (migration ledgers, default buckets), so emptiness says nothing; a
// fingerprint that is the same before and after the copy says the copy did not
// write to the table, and one that differs says it did.
//
// A table that cannot be read is recorded as unreadable, which never equals
// anything, so it reads as changed: the rules then apply to it, which is the
// safe way round.
// PlatformFingerprints is platformFingerprints for the caller that compares.
func PlatformFingerprints(ctx context.Context, conn secrets.Value) (map[string]string, error) {
	db, err := pgcopy.OpenDB(conn)
	if err != nil {
		return nil, fmt.Errorf("db.supabase: open the candidate to fingerprint its platform tables: %w", err)
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(ctx, `
		SELECT n.nspname, c.relname, c.relkind::text
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition
		  AND n.nspname = ANY($1)
		ORDER BY n.nspname, c.relname`, pgArray(platformSchemas))
	if err != nil {
		return nil, fmt.Errorf("db.supabase: list the platform tables: %w", err)
	}
	type tbl struct{ schema, name, kind string }
	var tables []tbl
	for rows.Next() {
		var t tbl
		if err := rows.Scan(&t.schema, &t.name, &t.kind); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("db.supabase: list the platform tables: %w", err)
		}
		tables = append(tables, t)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db.supabase: list the platform tables: %w", err)
	}

	carried := map[string]bool{}
	for _, c := range carriedPlatformTables {
		carried[c] = true
	}
	out := map[string]string{}
	for _, t := range tables {
		name := t.schema + "." + t.name
		if carried[name] {
			continue
		}
		out[name] = fingerprintOf(ctx, db, t.schema, t.name, t.kind == "p")
	}
	return out, nil
}

func fingerprintOf(ctx context.Context, db *sql.DB, schema, table string, partitioned bool) string {
	if partitioned {
		// Every leaf the same way as a plain table: a parent's own count would
		// miss rows replaced one for one in a partition.
		rows, err := db.QueryContext(ctx, `
			SELECT n.nspname, c.relname FROM pg_partition_tree(($1 || '.' || $2)::regclass) t
			JOIN pg_class c ON c.oid = t.relid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE t.isleaf ORDER BY 1, 2`, quoteIdent(schema), quoteIdent(table))
		if err != nil {
			return "unreadable"
		}
		var leaves [][2]string
		for rows.Next() {
			var l [2]string
			if err := rows.Scan(&l[0], &l[1]); err != nil {
				_ = rows.Close()
				return "unreadable"
			}
			leaves = append(leaves, l)
		}
		_ = rows.Close()
		if rows.Err() != nil {
			return "unreadable"
		}
		var parts []string
		for _, l := range leaves {
			fp := fingerprintOf(ctx, db, l[0], l[1], false)
			if fp == "unreadable" {
				return fp
			}
			parts = append(parts, l[1]+"="+fp)
		}
		return strings.Join(parts, ",")
	}
	q := `SELECT count(*)::text || ':' || coalesce(max(xmin::text::bigint), 0)::text FROM ` +
		quoteIdent(schema) + "." + quoteIdent(table)
	var fp string
	if err := db.QueryRowContext(ctx, q).Scan(&fp); err != nil {
		return "unreadable"
	}
	return fp
}

// ChangedPlatformTables names the tables whose fingerprint is not what it was,
// sorted, as schema.table. A table that is new, gone or unreadable on either
// side counts as changed.
func ChangedPlatformTables(before, after map[string]string) []string {
	var out []string
	seen := map[string]bool{}
	for t, a := range after {
		seen[t] = true
		if b, ok := before[t]; !ok || b != a || a == "unreadable" || b == "unreadable" {
			out = append(out, t)
		}
	}
	for t := range before {
		if !seen[t] {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

func pgArray(items []string) string { return "{" + strings.Join(items, ",") + "}" }

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
