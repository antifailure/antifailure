package pgurl

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

// ScanCopy adds columns the copy login cannot read, including ones absent
// from the scanner's inventory. The normal scan already covers row policies.
func ScanCopy(ctx context.Context, conn *pgx.Conn, opts verify.Options) (verify.Report, error) {
	report, err := verify.Scan(ctx, conn, opts)
	if err != nil {
		return report, err
	}
	rows, err := conn.Query(ctx, `
 SELECT n.nspname || '.' || c.relname || '.' || a.attname
 FROM pg_catalog.pg_class c
 JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
 WHERE (c.relkind IN ('r','p') OR (c.relkind='m' AND c.relispopulated))
 AND c.relpersistence <> 't' AND n.nspname NOT IN ('pg_catalog','information_schema')
 AND n.nspname NOT LIKE 'pg_toast%'
 AND (NOT pg_catalog.has_schema_privilege(n.oid,'USAGE')
 OR NOT pg_catalog.has_column_privilege(c.oid,a.attnum,'SELECT'))
 ORDER BY n.nspname,c.relname,a.attnum`)
	if err != nil {
		return report, err
	}
	defer rows.Close()
	seen := make(map[string]bool)
	for _, skip := range report.Skipped {
		name, _, _ := strings.Cut(skip, ": ")
		seen[name] = true
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return report, err
		}
		if !seen[name] {
			report.Skipped = append(report.Skipped, name+": not checked because the copy login cannot read this column")
		}
	}
	return report, rows.Err()
}
