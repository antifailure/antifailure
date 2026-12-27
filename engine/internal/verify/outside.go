package verify

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DetectorWayOut is the finding for a way from the copy to another server.
const DetectorWayOut = "reaches-another-server"

// NeverLooked are the places no scan looks at, whatever database it reads.
var NeverLooked = []string{
	"the files of the database, where rows that masking replaced can still stand and a superuser can read them",
	"the server's log",
	"the statistics of the planner, which masking takes again from the masked rows",
	"the names of schemas, tables and columns",
}

// scanOutside looks at what is not a row: the ways to another server, and the
// definitions. It then says what nothing here looked at.
func scanOutside(ctx context.Context, conn *pgx.Conn, report *Report) error {
	rows, err := conn.Query(ctx, `
SELECT 'foreign server', srvname, 'is defined' FROM pg_foreign_server
UNION ALL
SELECT 'extension', extname, 'opens a connection to any address it is given' FROM pg_extension WHERE extname = 'dblink'
UNION ALL
SELECT DISTINCT 'foreign data wrapper', fdwname, 'has options, which can hold an address and a password'
FROM pg_foreign_data_wrapper WHERE fdwoptions IS NOT NULL
UNION ALL
SELECT 'subscription', subname, 'follows a publication'
FROM pg_subscription WHERE subdbid = (SELECT oid FROM pg_database WHERE datname = current_database())
ORDER BY 1, 2`)
	if err != nil {
		return fmt.Errorf("verify: looking for ways to another server: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Finding, error) {
		f := Finding{Schema: "pg_catalog", Detector: DetectorWayOut}
		err := row.Scan(&f.Table, &f.Column, &f.Example)
		return f, err
	})
	if err != nil {
		return fmt.Errorf("verify: looking for ways to another server: %w", err)
	}
	report.Findings = append(report.Findings, found...)

	report.NotLooked = append([]string(nil), NeverLooked...)
	if report.Definitions, err = Definitions(ctx, conn); err != nil {
		report.Skipped = append(report.Skipped, "the definitions, such as defaults, functions and comments: "+unreadable(err))
	}
	var full int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_largeobject_metadata WHERE lo_get(oid, 0, 1) <> ''").Scan(&full); err != nil {
		report.Skipped = append(report.Skipped, "the large objects: "+unreadable(err))
	} else if full > 0 {
		report.Skipped = append(report.Skipped, fmt.Sprintf("the large objects: %d hold content, and nothing can say what it is", full))
	}
	// A column this role may not read is missing from the list the scan works
	// through, so it would pass without a word. A relation without a page holds no
	// row, and the rows of a partitioned table are in its partitions.
	closed, err := conn.Query(ctx, `
SELECT n.nspname || '.' || c.relname || ': this role may not read ' || string_agg(a.attname, ', ' ORDER BY a.attnum)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
WHERE c.relkind IN ('r', 'm') AND c.relpersistence <> 't' AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_toast'
  AND NOT has_column_privilege(c.oid, a.attnum, 'SELECT') AND pg_relation_size(c.oid) > 0
GROUP BY n.nspname, c.relname
ORDER BY 1`)
	if err != nil {
		return fmt.Errorf("verify: listing what this role cannot read: %w", err)
	}
	names, err := pgx.CollectRows(closed, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("verify: listing what this role cannot read: %w", err)
	}
	report.Skipped = append(report.Skipped, names...)
	// These send a request to the address a query or a job gives them. Nothing
	// stored in them points at production by itself, and an application needs them,
	// so they stay in the copy and are named.
	outward, err := conn.Query(ctx, `SELECT extname FROM pg_extension
WHERE extname IN ('http', 'pg_net', 'pg_cron', 'plproxy', 'plsh', 'aws_s3', 'aws_lambda', 'azure_storage', 'pg_curl') ORDER BY 1`)
	if err != nil {
		return fmt.Errorf("verify: listing the extensions: %w", err)
	}
	if names, err = pgx.CollectRows(outward, pgx.RowTo[string]); err != nil {
		return fmt.Errorf("verify: listing the extensions: %w", err)
	}
	for _, n := range names {
		report.NotLooked = append(report.NotLooked, "what the extension "+n+" does, which can act outside the database")
	}
	return nil
}

// unreadable says why the database did not answer, by the code alone. The text of
// an error can quote the value it stumbled over, and a report is printed, signed
// and handed on.
func unreadable(err error) string {
	var refused *pgconn.PgError
	if errors.As(err, &refused) {
		return "the database refused to read them (SQLSTATE " + refused.Code + ")"
	}
	return "they could not be read"
}

// definitions lists every text a person wrote into the schema, and what holds it.
// What belongs to an extension is left out.
const definitions = `
WITH ours AS (
  SELECT c.oid, n.nspname || '.' || c.relname AS name, c.relkind, c.relpartbound, c.relispartition
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname <> 'information_schema' AND n.nspname !~ '^pg_(toast|temp|catalog)'
    AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
), functions AS (
  SELECT p.oid, n.nspname || '.' || p.proname AS name
  FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
  WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND p.prokind <> 'a'
    AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
)
SELECT 'the default of ' || ours.name || '.' || a.attname, pg_get_expr(d.adbin, d.adrelid)
FROM pg_attrdef d JOIN ours ON ours.oid = d.adrelid JOIN pg_attribute a ON a.attrelid = d.adrelid AND a.attnum = d.adnum
UNION ALL
SELECT 'the constraint ' || k.conname || ' on ' || coalesce(ours.name, format_type(k.contypid, NULL)), pg_get_constraintdef(k.oid)
FROM pg_constraint k LEFT JOIN ours ON ours.oid = k.conrelid
WHERE k.contype IN ('c', 'x') AND (ours.oid IS NOT NULL OR k.contypid <> 0 AND k.connamespace <> 'information_schema'::regnamespace)
UNION ALL
SELECT 'the default of the domain ' || format_type(t.oid, NULL), t.typdefault FROM pg_type t WHERE t.typtype = 'd' AND t.typdefault IS NOT NULL
UNION ALL
SELECT 'a label of the type ' || format_type(e.enumtypid, NULL), e.enumlabel FROM pg_enum e
UNION ALL
SELECT 'the ' || CASE ours.relkind WHEN 'm' THEN 'materialized ' ELSE '' END || 'view ' || ours.name, pg_get_viewdef(ours.oid)
FROM ours WHERE ours.relkind IN ('v', 'm')
UNION ALL
SELECT 'the rule ' || r.rulename || ' on ' || ours.name, pg_get_ruledef(r.oid)
FROM pg_rewrite r JOIN ours ON ours.oid = r.ev_class WHERE r.rulename <> '_RETURN'
UNION ALL
SELECT 'the trigger ' || t.tgname || ' on ' || ours.name, pg_get_triggerdef(t.oid) FROM pg_trigger t JOIN ours ON ours.oid = t.tgrelid WHERE NOT t.tgisinternal
UNION ALL
SELECT 'the index ' || ours.name, pg_get_indexdef(ours.oid) FROM ours WHERE ours.relkind IN ('i', 'I')
UNION ALL
SELECT 'the bounds of the partition ' || ours.name, pg_get_expr(ours.relpartbound, ours.oid) FROM ours WHERE ours.relispartition
UNION ALL
SELECT 'the policy ' || p.polname || ' on ' || ours.name, concat_ws(' ', pg_get_expr(p.polqual, p.polrelid), pg_get_expr(p.polwithcheck, p.polrelid))
FROM pg_policy p JOIN ours ON ours.oid = p.polrelid
UNION ALL
SELECT 'the function ' || functions.name, pg_get_functiondef(functions.oid) FROM functions
UNION ALL
SELECT 'the publication ' || p.pubname, to_jsonb(p) ->> 'rowfilter' FROM pg_publication_tables p
UNION ALL
SELECT 'the comment on ' || pg_describe_object(d.classoid, d.objoid, d.objsubid), d.description
FROM pg_description d WHERE d.objoid >= 16384
UNION ALL
SELECT 'the comment on ' || pg_describe_object(d.classoid, d.objoid, 0), d.description
FROM pg_shdescription d WHERE d.objoid = (SELECT oid FROM pg_database WHERE datname = current_database())
UNION ALL
SELECT 'a setting of the database', array_to_string(s.setconfig, ' ')
FROM pg_db_role_setting s WHERE s.setdatabase = (SELECT oid FROM pg_database WHERE datname = current_database())
ORDER BY 1`

// connectsWithPassword matches a connection string that carries a password, as an
// address and as a list of names and values.
var connectsWithPassword = regexp.MustCompile(`(?i)[a-z]://[^\s:/@']+:[^\s@']+@|\b(host|hostaddr|dbname|user)=\S+[^\n]*\bpassword=\S|\bpassword=\S+[^\n]*\b(host|hostaddr|dbname|user)=`)

// Definitions names each part of the schema that holds what looks like somebody's
// data or a secret, and what kind it is. The text itself is never in the answer.
func Definitions(ctx context.Context, conn *pgx.Conn) ([]string, error) {
	rows, err := conn.Query(ctx, definitions)
	if err != nil {
		return nil, fmt.Errorf("verify: reading the definitions: %w", err)
	}
	defer rows.Close()
	var out []string
	seen := map[string]bool{}
	note := func(where, kind string) {
		if line := where + " holds what looks like " + kind; !seen[line] {
			seen[line] = true
			out = append(out, line)
		}
	}
	for rows.Next() {
		var where string
		var text *string
		if err := rows.Scan(&where, &text); err != nil {
			return nil, fmt.Errorf("verify: reading the definitions: %w", err)
		}
		if text == nil {
			continue
		}
		if connectsWithPassword.MatchString(*text) {
			note(where, "a connection string with a password")
		}
		for _, d := range Detectors() {
			// An address of a machine is ordinary in a definition.
			if d.Name != "ip-address" && d.Match(*text) {
				note(where, "real data ("+d.Name+")")
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("verify: reading the definitions: %w", err)
	}
	return out, nil
}
