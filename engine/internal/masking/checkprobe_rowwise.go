package masking

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// RowwiseProber is the optional second interface a prober can offer for checks
// that read other columns of the row.
type RowwiseProber interface {
	// EvaluateRowwise reads up to 200 rows of t (ordered by ctid), applies
	// transform to each row's value of column (nil in, nil out is the
	// transform's own business: call it with the nil), and judges the multi
	// column checks against each row's masked value together with THAT row's
	// other columns. Rejected counts rows, Total counts rows read.
	EvaluateRowwise(ctx context.Context, t Table, column ColumnInfo, checks []Check, apply func(in *string) (*string, error)) (CheckResult, error)
}

func (p *postgresProber) EvaluateRowwise(ctx context.Context, t Table, column ColumnInfo, checks []Check, apply func(in *string) (*string, error)) (CheckResult, error) {
	tx, err := p.conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return CheckResult{}, fmt.Errorf("masking: starting probe transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Set a statement timeout so a pathological check cannot block
	// the masking run. Use set_config so the timeout applies to the
	// transaction and all queries within it.
	ms := p.timeout.Milliseconds()
	if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprintf("%d", ms)); err != nil {
		return CheckResult{}, fmt.Errorf("masking: setting statement timeout: %w", err)
	}

	// Check pg_input_is_valid exists (PostgreSQL 16+).
	var hasPgInputIsValid bool
	err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'pg_input_is_valid' AND pronargs = 2)").Scan(&hasPgInputIsValid)
	if err != nil {
		return CheckResult{}, fmt.Errorf("masking: checking for pg_input_is_valid: %w", err)
	}
	if !hasPgInputIsValid {
		return CheckResult{}, &UnprovableError{Reason: "the server is older than PostgreSQL 16"}
	}

	// Step 1: read up to 200 rows ordered by ctid.
	// We need ctid and the column value. NULL values stay nil.
	colIdent := quoteIdent(column.Name)
	step1Query := fmt.Sprintf(
		"SELECT ctid::text, %s::text FROM %s ORDER BY ctid LIMIT 200",
		colIdent, t.Qualified())

	rows, err := tx.Query(ctx, step1Query)
	if err != nil {
		return CheckResult{}, wrapPgError(err, fmt.Sprintf("masking: reading rows for rowwise evaluation on %s", t.Qualified()))
	}
	defer rows.Close()

	var ids []string
	var ins []*string
	for rows.Next() {
		var id string
		var v sql.NullString
		if err := rows.Scan(&id, &v); err != nil {
			return CheckResult{}, wrapPgError(err, "masking: scanning rowwise input row")
		}
		ids = append(ids, id)
		if v.Valid {
			copy := v.String
			ins = append(ins, &copy)
		} else {
			ins = append(ins, nil)
		}
	}
	if err := rows.Err(); err != nil {
		return CheckResult{}, wrapPgError(err, "masking: rowwise input rows")
	}

	if len(ids) == 0 {
		// Zero rows: nothing to mask, nothing to violate.
		return CheckResult{OK: true, Rejected: 0, Total: 0}, nil
	}

	// Step 2: call apply on each input, collecting outs.
	// nil in, nil out is the transform's business; we call apply with nil.
	outs := make([]*string, len(ins))
	for i, in := range ins {
		out, err := apply(in)
		if err != nil {
			return CheckResult{}, fmt.Errorf("masking: the transform could not run on a row of %s: %w", t.Qualified(), err)
		}
		outs[i] = out
	}

	// Step 3: for each check, judge each row with its own other columns.
	sqlType := column.SQLType
	if sqlType == "" {
		return CheckResult{}, &UnprovableError{Reason: "the column SQL type is empty"}
	}
	sqlTypeQuoted := strings.ReplaceAll(sqlType, "'", "''")

	for _, check := range checks {
		if check.Expr == "" {
			return CheckResult{}, &UnprovableError{Reason: "the constraint expression was not read from the catalog"}
		}

		// Check volatility.
		if err := p.checkVolatility(ctx, tx, check.Expr); err != nil {
			return CheckResult{}, err
		}

		// Build the list of other referenced columns (excluding the column being masked).
		var otherCols []string
		for _, colName := range check.Columns {
			if colName == column.Name {
				continue
			}
			// Verify the column exists in the table.
			found := false
			for _, c := range t.Columns {
				if c.Name == colName {
					found = true
					break
				}
			}
			if !found {
				return CheckResult{}, &UnprovableError{Reason: fmt.Sprintf("referenced column %s not found in table %s", colName, t.Qualified())}
			}
			otherCols = append(otherCols, quoteIdent(colName))
		}

		// For a single column check, there are no other columns.
		// The check expression should still work because it only references this column.
		// But EvaluateRowwise is intended for multi-column checks. We handle both.

		// Build the others string: comma-separated r.<quoted_col> for each other column.
		// If there are no other columns, othersStr is empty.
		var othersStr string
		if len(otherCols) > 0 {
			var parts []string
			for _, oc := range otherCols {
				parts = append(parts, "r."+oc)
			}
			othersStr = strings.Join(parts, ", ")
		}

		// Build the query:
		// WITH g AS (
		//   SELECT u.id::tid AS id, u.v
		//   FROM unnest($1::tid[], $2::text[]) AS u(id, v)
		// )
		// SELECT count(*) FILTER (WHERE bad), count(*)
		// FROM (
		//   SELECT CASE
		//     WHEN g.v IS NULL THEN (
		//       SELECT (<expr>) IS FALSE
		//       FROM (SELECT <others>, NULL::<sqltype> AS <col>) z
		//     )
		//     WHEN NOT pg_input_is_valid(g.v, '<sqltype>') THEN true
		//     ELSE (
		//       SELECT (<expr>) IS FALSE
		//       FROM (SELECT <others>, g.v::<sqltype> AS <col>) z
		//     )
		//   END AS bad
		//   FROM g
		//   JOIN <table> r ON r.ctid = g.id
		// ) q

		// Prepare the "others" part for the NULL case and the value case.
		// When othersStr is empty, we still need valid SQL.
		nullOthers := othersStr
		if nullOthers != "" {
			nullOthers = nullOthers + ", "
		}
		nullOthers += "NULL::" + sqlType + " AS " + colIdent

		valueOthers := othersStr
		if valueOthers != "" {
			valueOthers = valueOthers + ", "
		}
		valueOthers += "g.v::" + sqlType + " AS " + colIdent

		query := fmt.Sprintf(`
WITH g AS (
  SELECT u.id::tid AS id, u.v
  FROM unnest($1::tid[], $2::text[]) AS u(id, v)
)
SELECT count(*) FILTER (WHERE bad), count(*)
FROM (
  SELECT CASE
    WHEN g.v IS NULL THEN (
      SELECT (%s) IS FALSE
      FROM (SELECT %s) z
    )
    WHEN NOT pg_input_is_valid(g.v, '%s') THEN true
    ELSE (
      SELECT (%s) IS FALSE
      FROM (SELECT %s) z
    )
  END AS bad
  FROM g
  JOIN %s r ON r.ctid = g.id
) q`, check.Expr, nullOthers, sqlTypeQuoted, check.Expr, valueOthers, t.Qualified())

		var rejected, total int
		err = tx.QueryRow(ctx, query, ids, outs).Scan(&rejected, &total)
		if err != nil {
			return CheckResult{}, wrapPgError(err, fmt.Sprintf("masking: evaluating rowwise check %s", check.Name))
		}

		if rejected > 0 {
			return CheckResult{OK: false, Rejected: rejected, Total: total}, nil
		}
	}

	return CheckResult{OK: true, Rejected: 0, Total: len(ids)}, nil
}
