package masking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// NewPostgresProber returns a CheckProber that evaluates CHECK constraints
// against generated values using a real Postgres connection.
//
// The probe runs inside a read-only transaction with a 10 second statement
// timeout. It never writes to the database and always rolls back.
//
// For a single column check (the check covers only the column being masked),
// no table data is read: the probe evaluates the check expression against the
// generated values directly using an unnest subquery.
//
// For a multi column check (the check covers the column plus other columns),
// at most 200 real rows are read from the table to provide values for the
// other referenced columns. If the table has no rows, the check is trivially
// true because there is nothing to mask and nothing to violate.
func NewPostgresProber(conn *pgx.Conn) CheckProber {
	return &postgresProber{conn: conn, timeout: 10 * time.Second}
}

// NewPostgresProberWithTimeout returns a CheckProber with a custom statement
// timeout. The timeout is applied via set_config so it takes effect for the
// transaction and all queries run within it.
func NewPostgresProberWithTimeout(conn *pgx.Conn, d time.Duration) CheckProber {
	return &postgresProber{conn: conn, timeout: d}
}

type postgresProber struct {
	conn    *pgx.Conn
	timeout time.Duration
}

func (p *postgresProber) Sample(ctx context.Context, t Table, column ColumnInfo, limit int) ([]*string, error) {
	// Build the ORDER BY clause using primary key columns, or ctid when none.
	var orderBy string
	if len(t.PrimaryKey) > 0 {
		var parts []string
		for _, pk := range t.PrimaryKey {
			parts = append(parts, quoteIdent(pk))
		}
		orderBy = strings.Join(parts, ", ")
	} else {
		orderBy = "ctid"
	}

	colIdent := quoteIdent(column.Name)
	query := fmt.Sprintf(
		"SELECT %s::text FROM %s WHERE %s IS NOT NULL ORDER BY %s LIMIT 400",
		colIdent, t.Qualified(), colIdent, orderBy)

	return p.sampleValues(ctx, query, limit, true)
}

// Read a few slots on evenly spaced heap pages, including the first
// and last. An indexed read from each end also covers sparse pages.
// Do not sort a keyless table or count its rows to take a sample.
func (p *postgresProber) sampleShape(ctx context.Context, t Table, c ColumnInfo) ([]*string, error) {
	return p.sampleValues(ctx, shapeQuery(t, c), 320, false, t.Qualified())
}

// Read through the parent so the same row policies apply. Use leaf
// sizes for the page offsets. A parent has no heap of its own.
func shapeQuery(t Table, c ColumnInfo) string {
	col := quoteIdent(c.Name)
	from := alone(t) + t.Qualified()
	query := fmt.Sprintf(`WITH heaps AS (
   SELECT relid FROM pg_partition_tree($1::text::regclass) WHERE isleaf
 ), pages AS (
   SELECT relid, greatest(pg_relation_size(relid) /
             current_setting('block_size')::bigint - 1, 0) AS last_page,
          greatest(1,32/count(*) OVER ()) AS samples
   FROM (SELECT relid FROM heaps UNION ALL
         SELECT $1::text::regclass WHERE NOT EXISTS (SELECT FROM heaps)) objects
 )
 SELECT picked.* FROM pages CROSS JOIN LATERAL (
   SELECT tableoid, ctid, left(%[1]s::text,512) FROM %[2]s AS source_rows
   WHERE tableoid = pages.relid AND ctid = ANY(ARRAY(
     SELECT ('(' || (pages.last_page * i / greatest(pages.samples-1,1)) || ',' || slot || ')')::tid
     FROM generate_series(0,pages.samples-1) i, generate_series(1,8) slot
   )) AND %[1]s IS NOT NULL LIMIT 256
 ) picked LIMIT 256`, col, from)
	parts := []string{"(" + query + ")"}
	edge := fmt.Sprintf("SELECT tableoid, ctid, left(%s::text,512) FROM %s WHERE %s IS NOT NULL", col, from, col)
	if len(t.PrimaryKey) > 0 {
		for _, direction := range []string{" ASC", " DESC"} {
			var keys []string
			for _, key := range t.PrimaryKey {
				keys = append(keys, quoteIdent(key)+direction)
			}
			parts = append(parts, "("+edge+" ORDER BY "+strings.Join(keys, ", ")+" LIMIT 32)")
		}
	} else {
		parts = append(parts, "("+edge+" LIMIT 64)")
	}
	// UNION counts a row once even when both ends overlap. Do not
	// deduplicate equal values in different rows.
	return "SELECT v FROM (" + strings.Join(parts, " UNION ") + ") sampled(rel,pos,v)"
}

func (p *postgresProber) sampleValues(ctx context.Context, query string, limit int, distinct bool, args ...any) ([]*string, error) {
	if p == nil || p.conn == nil {
		return nil, errors.New("masking: no database connection for the probe")
	}
	tx, err := p.conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("masking: starting probe transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Set a statement timeout so a pathological query cannot block
	// the masking run. Use set_config so the timeout applies to the
	// transaction and all queries within it.
	ms := p.timeout.Milliseconds()
	if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprintf("%d", ms)); err != nil {
		return nil, fmt.Errorf("masking: setting statement timeout: %w", err)
	}

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, wrapPgError(err, "masking: sampling column values")
	}
	defer rows.Close()

	var out []*string
	seen := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, wrapPgError(err, "masking: scanning sample value")
		}
		if !distinct || !seen[v] {
			seen[v] = true
			copy := v
			out = append(out, &copy)
			if len(out) >= limit {
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, wrapPgError(err, "masking: sample rows")
	}
	return out, nil
}

func (p *postgresProber) Evaluate(ctx context.Context, t Table, column ColumnInfo, checks []Check, values []*string, wantExample bool) (CheckResult, error) {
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

	var partial bool
	for _, check := range checks {
		if check.Expr == "" {
			return CheckResult{}, &UnprovableError{Reason: "the constraint expression was not read from the catalog"}
		}

		// Check volatility of function calls and special keywords.
		if err := p.checkVolatility(ctx, tx, check.Expr); err != nil {
			return CheckResult{}, err
		}

		isSingleColumn := len(check.Columns) == 1 && check.Columns[0] == column.Name
		if isSingleColumn {
			res, err := p.evalSingleColumn(ctx, tx, t, column, check, values, wantExample)
			if err != nil {
				return CheckResult{}, err
			}
			if !res.OK {
				return res, nil
			}
			continue
		}

		// Multi column check.
		res, err := p.evalMultiColumn(ctx, tx, t, column, check, values, wantExample)
		if err != nil {
			return CheckResult{}, err
		}
		if !res.OK {
			return res, nil
		}
		partial = partial || res.partial
	}

	return CheckResult{OK: true, Total: len(values), partial: partial}, nil
}

// CallShape describes a function call found in a CHECK expression.
type CallShape struct {
	Name     string
	Arity    int
	AnyArity bool
}

// callArities scans the token stream and returns every function call with its
// computed arity and whether it uses keyword syntax (any-arity match).
func callArities(tokens []checkToken) []CallShape {
	var calls []CallShape
	for i, tok := range tokens {
		if tok.kind != tokenWord {
			continue
		}
		lower := strings.ToLower(tok.text)
		// Check for function call: WORD followed by '('
		if i+1 < len(tokens) && tokens[i+1].kind == tokenPunct && tokens[i+1].text == "(" {
			arity, anyArity := computeArity(tokens, i+1)
			calls = append(calls, CallShape{Name: lower, Arity: arity, AnyArity: anyArity})
		}
	}
	return calls
}

// computeArity returns the arity of a function call starting at the '(' token
// at index openIdx. It also reports whether the call uses keyword syntax
// (extract, date_part, position, substring, overlay, trim, ltrim, rtrim) or
// contains FROM, FOR, IN, PLACING, AS at depth 1, in which case anyArity is
// true and the arity value is ignored for matching.
func computeArity(tokens []checkToken, openIdx int) (int, bool) {
	// Keyword-syntax function names that are matched by name only.
	keywordFuncs := map[string]bool{
		"extract":   true,
		"date_part": true,
		"position":  true,
		"substring": true,
		"overlay":   true,
		"trim":      true,
		"ltrim":     true,
		"rtrim":     true,
	}

	nameTok := tokens[openIdx-1]
	name := strings.ToLower(nameTok.text)
	if keywordFuncs[name] {
		return 0, true
	}

	// Scan the argument list, tracking nesting depth for parentheses
	// and brackets. Count commas at depth 1.
	parenDepth := 1
	bracketDepth := 0
	commaCount := 0
	anyArity := false
	seenArg := false

	for j := openIdx + 1; j < len(tokens); j++ {
		tok := tokens[j]
		switch tok.kind {
		case tokenPunct:
			switch tok.text {
			case "(":
				parenDepth++
			case ")":
				parenDepth--
				if parenDepth == 0 {
					// Found the matching closing paren
					if !seenArg {
						return 0, anyArity
					}
					if commaCount == 0 {
						return 1, anyArity
					}
					return commaCount + 1, anyArity
				}
			case "[":
				bracketDepth++
			case "]":
				bracketDepth--
			case ",":
				if parenDepth == 1 && bracketDepth == 0 {
					commaCount++
				}
			}
		case tokenWord, tokenString, tokenNumber, tokenQuotedIdent:
			// Any non-punctuation token at depth 1 indicates an argument.
			if parenDepth == 1 && bracketDepth == 0 {
				seenArg = true
			}
			upper := strings.ToUpper(tok.text)
			// Check for keyword syntax indicators at depth 1.
			// FROM in extract(epoch FROM ...), FOR in position(... FOR ...),
			// IN in position(... IN ...), PLACING in overlay(... PLACING ...),
			// AS in trim(... AS ...) or substring(... AS ...)
			if parenDepth == 1 && bracketDepth == 0 &&
				(upper == "FROM" || upper == "FOR" || upper == "IN" || upper == "PLACING" || upper == "AS") {
				anyArity = true
			}
		}
	}
	// If we exit the loop without finding the matching ')', treat as 0 arity.
	return 0, anyArity
}

// checkVolatility tokenizes the check expression and ensures no non-immutable
// functions or volatile SQL value keywords are used.
//
// Volatility is decided per call shape: by name AND the number of arguments in
// the call. Names that PostgreSQL writes in keyword syntax (extract,
// date_part, position, substring, overlay, trim, ltrim, rtrim) and any call
// whose argument list contains FROM, FOR, IN, PLACING, or AS at depth 1 are
// matched by name only (any arity). For other calls, we match overloads whose
// argument count falls within the function's declared range (pronargs minus
// pronargdefaults to pronargs, or variadic).
func (p *postgresProber) checkVolatility(ctx context.Context, tx pgx.Tx, expr string) error {
	tokens, ok := tokenizeCheck(expr)
	if !ok {
		return &UnprovableError{Reason: "the expression could not be read"}
	}

	// Collect function calls with their arities and any-arity flags.
	calls := callArities(tokens)

	// Check for SQL value keywords (current_date, now, etc.).
	volatileKeywords := []string{
		"current_date", "current_time", "current_timestamp",
		"localtime", "localtimestamp",
		"current_user", "session_user", "user",
		"current_schema", "current_catalog", "current_role",
	}

	for _, call := range calls {
		for _, kw := range volatileKeywords {
			if call.Name == kw {
				return &UnprovableError{Reason: fmt.Sprintf("calls %s, which is not immutable", kw)}
			}
		}
	}

	if len(calls) == 0 {
		return nil
	}

	// Build parameter slices for the query.
	names := make([]string, len(calls))
	arities := make([]int32, len(calls))
	anyArityFlags := make([]bool, len(calls))
	for i, call := range calls {
		names[i] = call.Name
		arities[i] = int32(call.Arity)
		anyArityFlags[i] = call.AnyArity
	}

	// Query pg_proc for functions in ANY schema. A call is refused if there is
	// ANY non-immutable overload of matching arity (or any arity for keyword
	// syntax calls). We match by: p.proname = c.name AND (c.anyarity OR
	// p.provariadic <> 0 OR c.arity BETWEEN p.pronargs - p.pronargdefaults AND p.pronargs)
	query := `
SELECT DISTINCT p.proname
FROM pg_proc p
JOIN unnest($1::text[], $2::int[], $3::bool[]) AS c(name, arity, anyarity)
  ON p.proname = c.name
  AND (c.anyarity OR p.provariadic <> 0 OR c.arity BETWEEN p.pronargs - p.pronargdefaults AND p.pronargs)
WHERE p.provolatile <> 'i'
ORDER BY 1`
	rows, err := tx.Query(ctx, query, names, arities, anyArityFlags)
	if err != nil {
		return fmt.Errorf("masking: checking function volatility: %w", err)
	}
	defer rows.Close()

	var volatile []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return fmt.Errorf("masking: scanning function volatility: %w", err)
		}
		volatile = append(volatile, name)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("masking: function volatility rows: %w", err)
	}

	if len(volatile) > 0 {
		return &UnprovableError{Reason: fmt.Sprintf("calls %s, which is not immutable", strings.Join(volatile, ", "))}
	}
	return nil
}

// evalSingleColumn evaluates a check that covers only the column being masked.
// No table data is read; the check expression is evaluated against the generated
// values directly.
//
// Uses pg_input_is_valid to guard against values that are not valid input for
// the column's type. An invalid value counts as a check failure (the real
// UPDATE would fail with "value too long" or similar). On PostgreSQL older than
// 16, returns an UnprovableError because pg_input_is_valid does not exist.
// wantExample controls whether a failing example is returned.
func (p *postgresProber) evalSingleColumn(ctx context.Context, tx pgx.Tx, t Table, column ColumnInfo, check Check, values []*string, wantExample bool) (CheckResult, error) {
	sqlType := column.SQLType
	if sqlType == "" {
		return CheckResult{}, &UnprovableError{Reason: "the column SQL type is empty"}
	}

	// Check if pg_input_is_valid exists (PostgreSQL 16+).
	var hasPgInputIsValid bool
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'pg_input_is_valid' AND pronargs = 2)").Scan(&hasPgInputIsValid)
	if err != nil {
		return CheckResult{}, fmt.Errorf("masking: checking for pg_input_is_valid: %w", err)
	}
	if !hasPgInputIsValid {
		return CheckResult{}, &UnprovableError{Reason: "the server is older than PostgreSQL 16"}
	}

	// Quote the sqlType literal for pg_input_is_valid with single quotes doubled.
	sqlTypeQuoted := strings.ReplaceAll(sqlType, "'", "''")
	colIdent := quoteIdent(column.Name)

	// Build the query with CASE guard:
	// - NULL: evaluate check against NULL::<T>
	// - Invalid for type: count as failure (return the value)
	// - Valid: cast and evaluate check
	// Count rejected (by position, so duplicates and nulls count each).
	// Only return a failing example when wantExample is true.
	exampleSelect := "NULL"
	if wantExample {
		exampleSelect = "(array_agg(v ORDER BY n) FILTER (WHERE bad))[1]"
	}
	query := fmt.Sprintf(
		"WITH checked AS (SELECT v, n, CASE WHEN v IS NULL THEN (SELECT (%s) IS FALSE FROM (SELECT NULL::%s AS %s) z) WHEN NOT pg_input_is_valid(v, '%s') THEN true ELSE (SELECT (%s) IS FALSE FROM (SELECT v::%s AS %s) z) END AS bad FROM unnest($1::text[]) WITH ORDINALITY AS u(v, n)) SELECT count(*) FILTER (WHERE bad), count(*), %s FROM checked",
		check.Expr, sqlType, colIdent, sqlTypeQuoted, check.Expr, sqlType, colIdent, exampleSelect)

	var rejected, total int
	var failing sql.NullString
	err = tx.QueryRow(ctx, query, values).Scan(&rejected, &total, &failing)
	if err != nil {
		return CheckResult{}, wrapPgError(err, fmt.Sprintf("masking: evaluating single column check %s", check.Name))
	}
	if rejected > 0 {
		var failingPtr *string
		if wantExample && failing.Valid {
			failingPtr = &failing.String
		}
		return CheckResult{OK: false, Rejected: rejected, Total: total, Failing: failingPtr}, nil
	}
	return CheckResult{OK: true, Rejected: 0, Total: total}, nil
}

// Admissible returns the subset of values that every single column check
// evaluates to true or null for. Multi column checks do not filter.
// Uses pg_input_is_valid to guard against cast errors on individual inputs.
// Returns an error if the server is older than PostgreSQL 16 (pg_input_is_valid
// does not exist).
func (p *postgresProber) Admissible(ctx context.Context, t Table, column ColumnInfo, checks []Check, values []*string) ([]*string, error) {
	sqlType := column.SQLType
	if sqlType == "" {
		return nil, &UnprovableError{Reason: "the column SQL type is empty"}
	}

	tx, err := p.conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("masking: starting probe transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Set a statement timeout.
	ms := p.timeout.Milliseconds()
	if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprintf("%d", ms)); err != nil {
		return nil, fmt.Errorf("masking: setting statement timeout: %w", err)
	}

	// Check if pg_input_is_valid exists (PostgreSQL 16+).
	var hasPgInputIsValid bool
	err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'pg_input_is_valid' AND pronargs = 2)").Scan(&hasPgInputIsValid)
	if err != nil {
		return nil, fmt.Errorf("masking: checking for pg_input_is_valid: %w", err)
	}
	if !hasPgInputIsValid {
		return nil, &UnprovableError{Reason: "the server is older than PostgreSQL 16"}
	}

	// Collect single column checks for this column.
	var singleColumnExprs []string
	for _, check := range checks {
		if len(check.Columns) == 1 && check.Columns[0] == column.Name {
			if check.Expr == "" {
				return nil, &UnprovableError{Reason: "the constraint expression was not read from the catalog"}
			}
			// Check volatility.
			if err := p.checkVolatility(ctx, tx, check.Expr); err != nil {
				return nil, err
			}
			singleColumnExprs = append(singleColumnExprs, check.Expr)
		}
	}

	// If no single column checks, all values are admissible.
	if len(singleColumnExprs) == 0 {
		return values, nil
	}

	// For each single column check, filter values that pass.
	// We use pg_input_is_valid as a guard, then cast and evaluate.
	admissible := values
	for _, expr := range singleColumnExprs {
		// Build query with pg_input_is_valid guard.
		// Quote the sqlType literal for pg_input_is_valid with single quotes doubled.
		sqlTypeQuoted := strings.ReplaceAll(sqlType, "'", "''")
		colIdent := quoteIdent(column.Name)
		query := fmt.Sprintf(
			"SELECT v FROM unnest($1::text[]) WITH ORDINALITY AS u(v, n) WHERE pg_input_is_valid(v, '%s') AND (SELECT (%s) IS NOT FALSE FROM (SELECT v::%s AS %s) z) ORDER BY n",
			sqlTypeQuoted, expr, sqlType, colIdent)

		rows, err := tx.Query(ctx, query, admissible)
		if err != nil {
			return nil, wrapPgError(err, fmt.Sprintf("masking: evaluating admissible for check %s", expr))
		}

		var passed []*string
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return nil, wrapPgError(err, "masking: scanning admissible value")
			}
			passed = append(passed, &v)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, wrapPgError(err, "masking: admissible rows")
		}
		rows.Close()

		admissible = passed
		if len(admissible) == 0 {
			break
		}
	}

	return admissible, nil
}

// evalMultiColumn evaluates a check that covers the column plus other columns.
// It reads up to 200 real rows from the table to provide values for the other
// referenced columns. If the table has no rows, the check is trivially true.
//
// Uses pg_input_is_valid to guard against values that are not valid input for
// the column's type. An invalid value counts as a check failure. On PostgreSQL
// older than 16, returns an UnprovableError because pg_input_is_valid does not
// exist.
// wantExample controls whether a failing example is returned.
func (p *postgresProber) evalMultiColumn(ctx context.Context, tx pgx.Tx, t Table, column ColumnInfo, check Check, values []*string, wantExample bool) (CheckResult, error) {
	sqlType := column.SQLType
	if sqlType == "" {
		return CheckResult{}, &UnprovableError{Reason: "the column SQL type is empty"}
	}

	// Check if pg_input_is_valid exists (PostgreSQL 16+).
	var hasPgInputIsValid bool
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'pg_input_is_valid' AND pronargs = 2)").Scan(&hasPgInputIsValid)
	if err != nil {
		return CheckResult{}, fmt.Errorf("masking: checking for pg_input_is_valid: %w", err)
	}
	if !hasPgInputIsValid {
		return CheckResult{}, &UnprovableError{Reason: "the server is older than PostgreSQL 16"}
	}

	// First, check if the table has any rows.
	countQuery := fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM %s LIMIT 1) x", t.Qualified())
	var count int64
	err = tx.QueryRow(ctx, countQuery).Scan(&count)
	if err != nil {
		return CheckResult{}, wrapPgError(err, fmt.Sprintf("masking: checking table row count for multi column check %s", check.Name))
	}
	if count == 0 {
		// No rows in the table: nothing to mask, nothing to violate.
		return CheckResult{OK: true, Rejected: 0, Total: len(values)}, nil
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

	// Quote the sqlType literal for pg_input_is_valid with single quotes doubled.
	sqlTypeQuoted := strings.ReplaceAll(sqlType, "'", "''")
	colIdent := quoteIdent(column.Name)
	otherColsStr := strings.Join(otherCols, ", ")

	// Build the query with CASE guard:
	// - NULL: evaluate check against NULL::<T>
	// - Invalid for type: count as failure (return the value)
	// - Valid: cast and evaluate check
	// For multi-column: we test each generated value against up to 200 real rows.
	// Rejected counts how many generated values (by position) had at least one
	// failing combination. Total is len(values).
	// A multi column check is judged against real rows of the other columns,
	// so which generated value fails says something about those rows. No
	// example is ever returned here, whatever the caller asked for.
	_ = wantExample
	// One extra row tells us whether the first 200 cover the table.
	query := fmt.Sprintf(
		`WITH sample AS (SELECT %s FROM %s LIMIT 201), checked AS (
 SELECT g.n, CASE WHEN g.v IS NULL THEN (SELECT (%s) IS FALSE FROM (SELECT %s, NULL::%s AS %s) z)
                  WHEN NOT pg_input_is_valid(g.v, '%s') THEN true
                  ELSE (SELECT (%s) IS FALSE FROM (SELECT %s, g.v::%s AS %s) z) END AS bad
 FROM (SELECT * FROM sample LIMIT 200) r CROSS JOIN unnest($1::text[]) WITH ORDINALITY AS g(v, n))
 SELECT count(DISTINCT n) FILTER (WHERE bad), count(DISTINCT n), EXISTS (SELECT FROM sample OFFSET 200) FROM checked`,
		otherColsStr, t.Qualified(), check.Expr, otherColsStr, sqlType, colIdent, sqlTypeQuoted, check.Expr, otherColsStr, sqlType, colIdent)

	var rejected, total int
	var partial bool
	err = tx.QueryRow(ctx, query, values).Scan(&rejected, &total, &partial)
	if err != nil {
		return CheckResult{}, wrapPgError(err, fmt.Sprintf("masking: evaluating multi column check %s", check.Name))
	}
	if rejected > 0 {
		return CheckResult{OK: false, Rejected: rejected, Total: total}, nil
	}
	return CheckResult{OK: true, Total: total, partial: partial}, nil
}

var errStatementTimeout = errors.New("the test query hit the statement timeout")

// wrapPgError wraps a *pgconn.PgError without including any value in the message.
// Maps SQLSTATE 57014 to "the test query hit the statement timeout".
func wrapPgError(err error, msg string) error {
	var pgErr *pgconn.PgError
	if err != nil && !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
		_ = errors.As(err, &pgErr)
	}
	if pgErr != nil {
		if pgErr.Code == "57014" {
			return fmt.Errorf("%s: %w", msg, errStatementTimeout)
		}
		return fmt.Errorf("%s: the database refused the test query (SQLSTATE %s)", msg, pgErr.Code)
	}
	return fmt.Errorf("%s: %w", msg, err)
}
