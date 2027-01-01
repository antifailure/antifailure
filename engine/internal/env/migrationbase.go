package env

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// MigrationBase names the copy the previous version actually started on.
// No golden means the start was not proved.
type MigrationBase struct {
	Golden     string
	Where      string
	Reason     string
	Columns    []masking.Assignment
	CodeSource insights.FailureTarget
	Check      map[string]insights.CheckUse
	Leftover   []Leftover
}

// StartMigrationBase stops after startup. Running workflows would change the data.
func (o *Orchestrator) StartMigrationBase(ctx context.Context, opts BaselineTwinOptions, failure MigrationExit) (result MigrationBase) {
	result.Reason = "Could not try the version before this change on the same masked copy."
	if opts.Golden == "" || ctx.Err() != nil {
		return result
	}
	ref := o.baseBranch()
	if want := opts.BaseRef; want != "" {
		ref = ""
		for _, name := range []string{"origin/" + want, want} {
			if full := change.FullBranch(name); o.CommitOf(ctx, full) != full {
				ref = full
				break
			}
		}
	}
	if ref == "" {
		return result
	}
	rev, _, err := resolveBaseline(o.opts.Root, schema.BaselineMergeBase, ref)
	if err != nil || rev == o.headCommit(ctx) && !opts.Uncommitted {
		result.Reason += " Fetch the base branch and its history."
		return result
	}
	tree, clean, err := o.baselineTree(ctx, rev)
	if err != nil {
		return result
	}
	defer clean()
	base, err := o.baselineOrchestrator(tree, opts.Golden, " (migration base)")
	if err != nil {
		return result
	}
	// Keep the same database and egress policy. The old services must run their
	// own commands, even when the change edits migrate in the manifest.
	old, err := manifest.Load(filepath.Join(tree, manifest.FileName))
	if err != nil || old.Name != o.opts.Manifest.Name || len(old.Services) == 0 {
		result.Reason += " Check the base version of antifailure.yaml."
		return result
	}
	m := *o.opts.Manifest
	m.Services = old.Services
	base.opts.Manifest = &m
	base.MarkEphemeral(opts.TTL)
	base.MarkFreshDatabase()
	// A second start is diagnostic. Never echo its private log to the terminal.
	progress := base.progress
	base.progress = func(line string) { progress(redact.Log(line)) }

	// The failed branch may have acquired a constraint earlier in the same file.
	// Read its columns there, but the rules on the untouched copy.
	names, set := o.failureColumns(ctx, failure)
	if len(names) > 0 {
		result.Where = names[0].where
		result.Check = names[0].check
	}
	var columns []masking.Assignment
	base.beforeMigrations = func(ctx context.Context, s *session) {
		if len(names) == 0 {
			return
		}
		conn, err := connectSession(ctx, base, s)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
		if tables, err := masking.ReadCatalog(ctx, conn); err == nil {
			columns = s.originalColumns(ctx, opts.Golden, tables, names)
		}
		if failure.numberedCode && len(names) == 1 && names[0].column != "" {
			// The failed branch may already have committed earlier files.
			// Only the untouched copy can show they ran before masking.
			applied, err := set.Applied(ctx, conn)
			if err != nil {
				applied = nil
			}
			result.CodeSource = set.FailureCodeSource(failure.Where, applied)
		}
	}

	up, err := base.Up(ctx)
	if up != nil && up.Made {
		defer func() {
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
			defer cancel()
			result.Leftover = leftBehind(base.Down(c))
		}()
	}
	if err != nil {
		result.Reason = "The version before this change also failed to start (" + ShortCause(err) + ")."
		return result
	}
	if !startedOn(up, opts.Golden, old.Services) || ctx.Err() != nil {
		return result
	}
	result.Golden, result.Columns, result.Reason = up.Golden, columns, ""
	return result
}

func startedOn(up *Result, golden string, services []schema.Service) bool {
	if up == nil || !up.NewDatabase || up.Golden != golden || !CopyIsUp(up) {
		return false
	}
	for _, s := range services {
		if s.Migrate != "" && !slices.ContainsFunc(up.Services, func(r provider.RunningService) bool {
			return r.Name == s.Name && r.Ready
		}) {
			return false
		}
	}
	return !slices.ContainsFunc(up.Services, func(r provider.RunningService) bool { return r.State == provider.NotStarted })
}

type migrationColumn struct {
	object, schema, table, column string
	where                         string
	newColumn                     bool
	primary                       int
	check                         map[string]insights.CheckUse
}

func (o *Orchestrator) failureColumns(ctx context.Context, f MigrationExit) ([]migrationColumn, insights.MigrationSet) {
	switch f.fact {
	case schemaOnly:
		return nil, insights.MigrationSet{}
	case valueLength, numberSize, integerInput, otherInput, rangeError:
		set := insights.Locate(os.DirFS(o.opts.Root), o.opts.Manifest)
		var names []migrationColumn
		for _, t := range set.FailureTargets(f.Where) {
			names = append(names, migrationColumn{schema: t.Schema, table: t.Table, column: t.Column})
		}
		return names, set
	}
	return o.constraintColumns(ctx, f), insights.MigrationSet{}
}

// A constraint name need not be unique. Keep its identity and both ends of
// every reference. A partial index can depend on columns outside its key.
func (o *Orchestrator) constraintColumns(ctx context.Context, f MigrationExit) []migrationColumn {
	conn, closeConn, err := o.connectBranch(ctx)
	if err != nil {
		return nil
	}
	defer closeConn()
	const query = `
WITH keys AS (
    SELECT c.oid, c.oid AS rel, a.attnum AS num, 1 AS pos, 1 AS side
    FROM pg_catalog.pg_class c
    JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid
    WHERE c.relkind IN ('r','p') AND c.relname = $1 AND a.attname = $2 AND NOT a.attisdropped
    UNION ALL
    SELECT con.oid, k.rel, k.num, k.pos, k.side
    FROM pg_catalog.pg_constraint con
    JOIN pg_catalog.pg_class c ON c.oid = con.conrelid
    CROSS JOIN LATERAL (
        SELECT con.conrelid AS rel, num, pos, 1 AS side FROM unnest(con.conkey) WITH ORDINALITY u(num,pos)
        UNION ALL
        SELECT con.confrelid, num, pos, 2 FROM unnest(con.confkey) WITH ORDINALITY u(num,pos)
    ) k
    WHERE con.conname = $3 AND c.relname = $1 AND con.contype::text = $4
    UNION ALL
    SELECT i.indexrelid, i.indrelid,
           CASE WHEN i.indpred IS NULL AND i.indexprs IS NULL AND i.indnatts = i.indnkeyatts
                 AND NOT coalesce((to_jsonb(i)->>'indnullsnotdistinct')::boolean, false)
                THEN k.num END, k.pos, 1
    FROM pg_catalog.pg_index i
    JOIN pg_catalog.pg_class idx ON idx.oid = i.indexrelid
    CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(num,pos)
    WHERE $4 = 'u' AND idx.relname = $3 AND i.indisunique AND k.pos <= i.indnkeyatts
)
SELECT k.oid::text, ns.nspname, c.relname, a.attname,
       CASE WHEN $4 = 'c' THEN pg_catalog.pg_get_expr(chk.conbin, chk.conrelid) ELSE '' END
FROM keys k
LEFT JOIN pg_catalog.pg_constraint chk ON $4 = 'c' AND chk.oid = k.oid
JOIN pg_catalog.pg_class c ON c.oid = k.rel
JOIN pg_catalog.pg_namespace ns ON ns.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = k.rel AND a.attnum = k.num AND NOT a.attisdropped
ORDER BY k.pos, k.side`
	kind := map[string]string{foreignKey: "f", uniqueKey: "u", checkConstraint: "c"}[f.fact]
	rows, err := conn.Query(ctx, query, f.table, f.column, f.constraint, kind)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var names []migrationColumn
	for rows.Next() {
		var n migrationColumn
		// A complex index returns a null column. Its name is taken.
		var column *string
		var expression string
		if err := rows.Scan(&n.object, &n.schema, &n.table, &column, &expression); err != nil || column == nil || len(names) > 0 && n.object != names[0].object {
			return nil
		}
		n.column = *column
		if f.fact == checkConstraint && len(names) == 0 {
			n.check = insights.CatalogCheck(insights.FailureTarget{Schema: n.schema, Table: n.table}, expression)
		}
		names = append(names, n)
	}
	if rows.Err() != nil {
		return nil
	}
	return keyColumnsOrSQL(f, names, func() (insights.MigrationSet, map[string]bool) {
		set := insights.Locate(os.DirFS(o.opts.Root), o.opts.Manifest)
		if strings.ContainsAny(f.Where, ": ") {
			return set, nil
		}
		applied, err := set.Applied(ctx, conn)
		if err != nil {
			return insights.MigrationSet{}, nil
		}
		return set, applied
	})
}

// Only a successful lookup that found nothing can mean the key rolled back.
func keyColumnsOrSQL(f MigrationExit, names []migrationColumn, read func() (insights.MigrationSet, map[string]bool)) []migrationColumn {
	if len(names) > 0 || f.fact != uniqueKey && f.fact != foreignKey && f.fact != checkConstraint {
		return names
	}
	set, applied := read()
	var key insights.AddedKey
	if f.fact == checkConstraint {
		key = set.FailureCheck(f.Where, f.constraint, f.table, applied)
	} else {
		key = set.FailureKey(f.Where, f.constraint, f.table, f.fact == foreignKey, applied)
	}
	for i, t := range key.Columns {
		n := migrationColumn{
			object: f.constraint, schema: t.Schema, table: t.Table, column: t.Column,
			where: key.Where, newColumn: key.NewColumn && i == 0, check: key.Check,
		}
		if t.Column == "" {
			n.primary = i/2 + 1
		}
		names = append(names, n)
	}
	return names
}

// Sampling again sees the replacements. Scrambled prefixes alone can
// make a column that used shape look like a candidate for nullify.
func (s *session) originalColumns(ctx context.Context, version string, tables []masking.Table, names []migrationColumn) []masking.Assignment {
	g, ok := findGolden(s.goldens, version)
	if !ok || !g.Verified {
		return nil
	}
	recorded, ok := s.recorded(ctx, g)
	if !ok {
		return nil
	}
	return matchingColumns(masking.RecordedColumns(tables, recorded.AppliedRules()), names)
}

// recorded is the signed report of a copy, and false when it cannot be read or trusted.
func (s *session) recorded(ctx context.Context, g provider.GoldenVersion) (verify.Report, bool) {
	if g.Attestation == "" {
		if reader, ok := s.dbProv.(interface {
			Attestation(context.Context, string) (string, error)
		}); ok {
			raw, err := reader.Attestation(ctx, g.ID)
			if err != nil {
				return verify.Report{}, false
			}
			g.Attestation = raw
		}
	}
	a, ok := verify.ParseAttestation(g.Attestation)
	if !ok || !a.Verify() || a.Provenance != g.Provenance {
		return verify.Report{}, false
	}
	return a.Report, true
}

// holdsLongRecord names the providers that keep the signed record in a table, a comment or
// several labels. A managed cloud keeps it in a few short tags and refuses a longer one, and
// then there is no copy at all.
func holdsLongRecord(provider string) bool {
	switch provider {
	case "docker", "neon", "supabase", "dblab", "pgurl", "xata":
		return true
	}
	return false
}

func matchingColumns(all []masking.Assignment, names []migrationColumn) []masking.Assignment {
	var columns []masking.Assignment
	for _, n := range names {
		schema, before := n.schema, len(columns)
		var table masking.Table
		for _, a := range all {
			if a.Table.Name != n.table || n.schema != "" && a.Table.Schema != n.schema {
				continue
			}
			if schema != "" && schema != a.Table.Schema {
				return nil
			}
			schema, table = a.Table.Schema, a.Table
			if n.primary > 0 {
				if len(table.PrimaryKey) != len(names)/2 {
					return nil
				}
				n.column = table.PrimaryKey[n.primary-1]
			}
			if n.column == "" || a.Column.Name == n.column {
				columns = append(columns, a)
			}
		}
		if n.newColumn {
			// No old value was masked. Refuse a name that existed before.
			if table.Name == "" || len(columns) != before {
				return nil
			}
			columns = append(columns, masking.Assignment{Table: table, Column: masking.ColumnInfo{Name: n.column}, Transform: masking.PreserveTransform})
		}
		// A column the change added or renamed is absent from the original.
		// For a size error, examine the whole table in that case.
		if len(columns) == before && n.object == "" && schema != "" {
			for _, a := range all {
				if a.Table.Schema == schema && a.Table.Name == n.table {
					columns = append(columns, a)
				}
			}
		}
		if len(columns) == before {
			return nil
		}
	}
	return columns
}

// MaskingReason compares the failing expression with the original catalog.
func (b MigrationBase) MaskingReason(f MigrationExit) string {
	if t := b.CodeSource; f.numberedCode && t.Column != "" && len(b.Columns) == 1 {
		// A missing column can fall back to its table, even a one-column table.
		a := b.Columns[0]
		if a.Table.Name == t.Table && (t.Schema == "" || t.Schema == a.Table.Schema) && a.Column.Name == t.Column &&
			!a.Table.Inherited && len(a.Table.UpdateTriggers)+len(a.Table.UpdateRules) == 0 &&
			a.Transform == "string_remap:shape" && a.Problem == "" && !a.Column.Generated && a.Column.ForeignKey == "" {
			return ""
		}
	}
	if f.fact != checkConstraint {
		return f.MaskingReason(b.Columns)
	}
	unknown := "Could not verify every input to the check constraint " + f.constraint + ". Inspect the expression and its functions before merging."
	if len(b.Columns) == 0 || len(b.Columns) != len(b.Check) {
		return unknown
	}
	for _, a := range b.Columns {
		need := b.Check[a.Column.Name]
		if need == 0 || a.Table.Name != f.table || a.Problem != "" || a.Column.Generated {
			return unknown
		}
		k := a.KeptFacts()
		// A cascade may replace a value without a direct write.
		if !a.Rewrites() && k.Smallest && k.Biggest {
			continue
		}
		// Length counts characters. It says nothing about byte counts or padding.
		text := a.Column.Type == "text" || a.Column.Type == "character varying" || a.Column.Type == "varchar"
		if need&insights.CheckValue != 0 || !k.Null ||
			need&insights.CheckLength != 0 && (!text || !k.Length) ||
			need&insights.CheckEmpty != 0 && (!text || !k.Empty) {
			return "Masking may change whether " + a.Table.String() + "." + a.Column.Name + " passes the check constraint. Review its rule in 'af mask plan' and refresh the copy."
		}
	}
	return ""
}
