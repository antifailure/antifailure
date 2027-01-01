package insights

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Values finds filled values that became other values. It copies the records into
// temporary tables, which only its own connection can see and which end with it, and
// compares by primary key. All of that happens inside the database: only numbers leave it.
type Values struct {
	conn *pgx.Conn
	was  *recordSnapshot
	// kept is how many records of each table were copied.
	kept map[uint32]int64
	// usual is what a start of the old version changed, oldest first.
	usual []valueChanges
	found valueChanges
	// wrote are the columns that a trigger of their table writes, and untried the tables
	// whose triggers could not be tried.
	wrote   map[recordPlace]bool
	untried map[string]bool
	// compared are the tables that were looked at, with how many of the copied records
	// have no key any more. gaps say why a table or a column was not.
	compared map[string]int64
	gaps     map[string]string
	until    time.Time
	// full is the time that copying all records of one table may take. After that only
	// sample of them are.
	full   time.Duration
	sample int64
}

// valueChange counts what happened to the filled values of one column. cut are those that
// were too long for the new type, and unknown those that it cannot be turned back from.
type valueChange struct{ nulled, emptied, cut, other, unknown int64 }

type valueChanges map[recordPlace]valueChange

const (
	// valueLimit is for one look at all tables, and valueStatement for one table.
	valueLimit     = 30 * time.Second
	valueStatement = 10 * time.Second
	// valueSample is how many records are looked at when all of them take too long.
	valueSample = 100_000
	// triggerSample is how many records a trigger is tried on.
	triggerSample = 1000
)

// castFunction reads a text as a type, or as nothing when it is not one. A cast of its own
// would fail then.
const castFunction = `CREATE OR REPLACE FUNCTION pg_temp.af_cast(af_value text, af_type text) RETURNS text LANGUAGE plpgsql AS $af$
DECLARE af_read text; BEGIN EXECUTE 'SELECT ($1::'||af_type||')::text' INTO af_read USING af_value; RETURN af_read;
EXCEPTION WHEN others THEN RETURN NULL; END $af$`

// NewValues compares over conn, which nothing else may use until the last look.
// Without one it says that nothing was compared.
func NewValues(conn *pgx.Conn) *Values {
	return &Values{conn: conn, full: valueStatement, sample: valueSample}
}

// Keep copies what the database holds now.
func (v *Values) Keep(ctx context.Context, now *Records) {
	if v == nil {
		return
	}
	v.was, v.kept, v.gaps = nil, map[uint32]int64{}, map[string]string{}
	if now == nil || now.snap == nil {
		return
	}
	v.was, v.until = now.snap, time.Now().Add(valueLimit)
	// Made here, because the rehearsal watches what is made later. Without it the comparison
	// of a new type fails, and that is said.
	_ = v.within(ctx, valueStatement, true, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, castFunction)
		return err
	})
	for _, t := range v.was.tables {
		switch {
		case t.partition || t.gap != "" || t.count == 0:
		case now.moving[t.label]:
			v.gaps[t.label] = "the app goes on changing them by itself"
		default:
			if err := v.copy(ctx, t); err != nil {
				v.gaps[t.label] = whyNoValues(err)
			}
		}
	}
}

// Again is Keep after another start of the old version. It remembers what that start changed.
func (v *Values) Again(ctx context.Context, now *Records) {
	if v == nil {
		return
	}
	v.Compare(ctx, now)
	v.usual = append(v.usual, v.found)
	v.Keep(ctx, now)
}

// Triggers tries the triggers of each table on a temporary copy of a few of its records,
// and remembers which columns they write. The table itself is not written, because it
// would grow by that and make its queries look slower.
func (v *Values) Triggers(ctx context.Context) {
	if v == nil || v.was == nil {
		return
	}
	v.wrote, v.untried, v.until = map[recordPlace]bool{}, map[string]bool{}, time.Now().Add(valueLimit)
	for _, t := range v.was.tables {
		if _, ok := v.kept[t.oid]; ok && t.triggers &&
			v.within(ctx, valueStatement, false, func(tx pgx.Tx) error { return v.try(ctx, tx, t) }) != nil {
			v.untried[t.label] = true
		}
	}
}

func (v *Values) try(ctx context.Context, tx pgx.Tx, t *recordTable) error {
	var old, set, changed, sums []string
	for _, c := range t.columns {
		col := pgx.Identifier{c.name}.Sanitize()
		old = append(old, fmt.Sprintf("%s::text AS c%d", col, c.number))
		set = append(set, col+"=n."+col)
		changed = append(changed, fmt.Sprintf("n.%s::text IS DISTINCT FROM o.c%d AS c%d", col, c.number, c.number))
		sums = append(sums, fmt.Sprintf("coalesce(bool_or(c%d),false)", c.number))
	}
	rows, err := tx.Query(ctx, "SELECT replace(pg_get_triggerdef(oid),' ON '||$2||' ',' ON pg_temp.af_tried ') FROM pg_trigger WHERE tgrelid=$1 AND "+rowTrigger, t.oid, t.label)
	if err != nil {
		return err
	}
	triggers, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	// A function, because it can catch what a trigger refuses.
	if _, err := tx.Exec(ctx, "CREATE TEMP TABLE af_tried ON COMMIT DROP AS SELECT * FROM ONLY "+t.from()+fmt.Sprintf(" LIMIT %d;", triggerSample)+
		"CREATE TEMP TABLE af_old ON COMMIT DROP AS SELECT ctid AS place,"+strings.Join(old, ",")+" FROM pg_temp.af_tried;"+strings.Join(append(triggers, ""), ";")+
		"CREATE FUNCTION pg_temp.af_try() RETURNS bool[] LANGUAGE plpgsql AS $af_try$ DECLARE af_wrote bool[]; BEGIN WITH n AS (UPDATE pg_temp.af_tried n SET "+
		strings.Join(set, ",")+" FROM pg_temp.af_old o WHERE n.ctid=o.place RETURNING "+strings.Join(changed, ",")+") SELECT ARRAY["+strings.Join(sums, ",")+
		"] INTO af_wrote FROM n; RETURN af_wrote; EXCEPTION WHEN others THEN RETURN NULL; END $af_try$", pgx.QueryExecModeSimpleProtocol); err != nil {
		return err
	}
	var wrote []bool
	if err := tx.QueryRow(ctx, "SELECT pg_temp.af_try()", pgx.QueryExecModeSimpleProtocol).Scan(&wrote); err != nil {
		return err
	}
	if len(wrote) != len(t.columns) {
		return noValues("a trigger refused")
	}
	for i, c := range t.columns {
		v.wrote[recordPlace{t.label, c.number}] = wrote[i]
	}
	return nil
}

// Compare looks at the copied records again.
func (v *Values) Compare(ctx context.Context, now *Records) {
	if v == nil {
		return
	}
	v.found, v.compared, v.until = valueChanges{}, map[string]int64{}, time.Now().Add(valueLimit)
	if v.was == nil || now == nil || now.snap == nil {
		return
	}
	for _, t := range v.was.tables {
		if _, ok := v.kept[t.oid]; !ok {
			continue
		}
		a := now.snap.find(t)
		if a == nil || a.partition || a.gap != "" {
			continue // The count says it.
		}
		if now.moving[a.label] {
			v.gaps[t.label] = "the app goes on changing them by itself"
			continue
		}
		gone, seen := int64(0), valueChanges{}
		err := v.within(ctx, valueStatement, false, func(tx pgx.Tx) (err error) {
			gone, err = v.compare(ctx, tx, t, a, seen)
			return err
		})
		if err != nil {
			v.gaps[t.label] = whyNoValues(err)
			continue
		}
		maps.Copy(v.found, seen)
		v.compared[t.label] = max(0, gone-max(0, t.count-a.count)) // The count says how many are lost.
	}
}

// noValues is a reason that is written for the report. Another error can quote a value.
type noValues string

func (n noValues) Error() string { return string(n) }

const outOfTime = noValues("the time limit ran out")

func whyNoValues(err error) string {
	var why noValues
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &why):
		return string(why)
	case errors.As(err, &pg) && pg.Code == "57014", errors.Is(err, context.DeadlineExceeded):
		return string(outOfTime)
	}
	return "the database could not compare them"
}

// within runs fn in a transaction that ends in time, and keeps what it did or not.
func (v *Values) within(ctx context.Context, limit time.Duration, keep bool, fn func(pgx.Tx) error) error {
	if v.conn == nil {
		return noValues("the database could not be reached")
	}
	left := min(time.Until(v.until), limit)
	if left < time.Millisecond {
		return outOfTime
	}
	tx, err := v.conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout=%d; SET LOCAL lock_timeout='1s'; SET LOCAL row_security=off", left.Milliseconds())); err != nil {
		return err
	}
	err = fn(tx)
	// The end of the transaction must not run out of time. pgx closes the connection when a
	// COMMIT or a ROLLBACK fails, and every copy is lost with it.
	_, unlimited := tx.Exec(ctx, "SET LOCAL statement_timeout=0")
	if err != nil || !keep {
		return err
	}
	if unlimited != nil {
		return unlimited
	}
	return tx.Commit(ctx)
}

func (t *recordTable) from() string { return pgx.Identifier{t.schema, t.name}.Sanitize() }

func (t *recordTable) copied() string { return fmt.Sprintf("af_kept_%d", t.oid) }

func (v *Values) copy(ctx context.Context, t *recordTable) error {
	var cols, keys []string
	for _, c := range t.columns {
		col := pgx.Identifier{c.name}.Sanitize()
		// As text, because a column of a type holds on to that type, and a migration that
		// drops or changes the type would stop.
		cols = append(cols, fmt.Sprintf(`%s::text COLLATE "C" AS c%d`, col, c.number))
		if c.key {
			keys = append(keys, col)
		}
	}
	order := ""
	if len(keys) > 0 {
		order = " ORDER BY " + strings.Join(keys, ",")
	}
	take := func(rows string, limit time.Duration) error {
		return v.within(ctx, limit, true, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL search_path=pg_catalog; SET LOCAL client_min_messages=error; DROP TABLE IF EXISTS pg_temp."+t.copied()); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, "CREATE TEMP TABLE "+t.copied()+" AS SELECT "+strings.Join(cols, ",")+" FROM ONLY "+t.from()+rows,
				pgx.QueryExecModeSimpleProtocol)
			if err == nil {
				v.kept[t.oid] = tag.RowsAffected()
			}
			return err
		})
	}
	err := take("", v.full)
	if err != nil && t.count > v.sample && whyNoValues(err) == string(outOfTime) {
		err = take(fmt.Sprintf("%s LIMIT %d", order, v.sample), valueStatement)
	}
	if err != nil {
		delete(v.kept, t.oid)
	}
	return err
}

// compare counts, for each column of the copy of t, the values that are others in now.
func (v *Values) compare(ctx context.Context, tx pgx.Tx, t, now *recordTable, out valueChanges) (gone int64, err error) {
	keys := func(t *recordTable) (n int) {
		for _, c := range t.columns {
			if c.key {
				n++
			}
		}
		return n
	}
	sameKey := keys(t) == keys(now)
	is := make([]*recordColumn, len(t.columns))
	for i, c := range t.columns {
		is[i] = now.column(c, now.oid != t.oid)
		sameKey = sameKey && (!c.key || is[i] != nil && is[i].key)
	}
	var on, contents, nowContents, kinds, asks []string
	for i, c := range t.columns {
		d := is[i]
		if d == nil {
			continue
		}
		o, n := fmt.Sprintf("o.c%d", c.number), "(n."+pgx.Identifier{d.name}.Sanitize()+`::text COLLATE "C")`
		if c.key && sameKey {
			on = append(on, o+"="+n)
		} else {
			contents, nowContents = append(contents, o), append(nowContents, n)
		}
		when := func(cond string, kind int) string { return fmt.Sprintf(" WHEN %s THEN %d", cond, kind) }
		cast := func(value, typ string) string {
			return "pg_temp.af_cast(" + value + ",'" + strings.ReplaceAll(typ, "'", "''") + "')"
		}
		const space, nothing = `E' \t\n\r'`, `('','{}','[]')`
		kind := "CASE WHEN n.tableoid IS NULL OR " + o + " IS NULL" + " THEN 0" + when(n+" IS NULL", 1) + when(o+"="+n, 0) +
			when(fmt.Sprintf("btrim(%s,%s) NOT IN %s AND btrim(%s,%s) IN %s", o, space, nothing, n, space, nothing), 2)
		if c.text && d.size > 0 {
			// Only what did not fit was cut by the type. Another shorter value can be a clean up.
			kind += when(fmt.Sprintf("char_length(%s)>%d AND btrim(%s,%s)<>btrim(%s,%s) AND starts_with(%s,%s)", o, d.size, o, space, n, space, o, n), 3)
		}
		if d.typ == "jsonb" {
			kind += when(cast(o, d.typ)+"="+n, 0) // A second cast would double the time.
		} else if d.typ == "json" {
			kind += when(cast(o, "jsonb")+"="+cast(n, "jsonb"), 0)
		} else if !d.text {
			if c.numeric && d.numeric {
				kind += when(cast(o, "numeric")+"::numeric="+cast(n, "numeric")+"::numeric", 0)
			}
			if c.typ != d.typ {
				// The new type keeps the value when the old one can be made of it again.
				back := cast(n, c.typ)
				kind += when(back+" IS NULL", 5) + when(back+"="+o, 0)
			}
		}
		kinds = append(kinds, fmt.Sprintf("%s ELSE 4 END AS k%d", kind, c.number))
		for k := 1; k <= 5; k++ {
			asks = append(asks, fmt.Sprintf("count(*) FILTER (WHERE k%d=%d)", c.number, k))
		}
	}
	if _, err := tx.Exec(ctx, "SET LOCAL search_path=pg_catalog"); err != nil {
		return 0, err
	}
	// intact is that every record is still there with the same content, whatever its key is.
	// Without a column outside of the key there is no content to say so.
	intact := func() (yes bool) {
		return len(contents) > 0 && tx.QueryRow(ctx, fmt.Sprintf("SELECT NOT EXISTS(SELECT ROW(%s)::text FROM pg_temp.%s o EXCEPT ALL SELECT ROW(%s)::text FROM ONLY %s n)",
			strings.Join(contents, ","), t.copied(), strings.Join(nowContents, ","), now.from()), pgx.QueryExecModeSimpleProtocol).Scan(&yes) == nil && yes
	}
	if len(on) == 0 {
		switch {
		case intact():
			return 0, nil
		case keys(t) == 0:
			return 0, noValues("there is no primary key")
		}
		return 0, noValues("the primary key is another one now")
	}
	from := " FROM pg_temp." + t.copied() + " o LEFT JOIN ONLY " + now.from() + " n ON " + strings.Join(on, " AND ")
	got := make([]valueChange, len(t.columns))
	var total, matched int64
	dest := []any{&total, &matched}
	for i := range t.columns {
		if g := &got[i]; is[i] != nil {
			dest = append(dest, &g.nulled, &g.emptied, &g.cut, &g.other, &g.unknown)
		}
	}
	if err := tx.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE there),"+strings.Join(asks, ",")+
		" FROM (SELECT n.tableoid IS NOT NULL AS there,"+strings.Join(kinds, ",")+from+") k", pgx.QueryExecModeSimpleProtocol).Scan(dest...); err != nil {
		return 0, err
	}
	for i, c := range t.columns {
		g := &got[i]
		if g.unknown > 0 {
			v.gaps["column "+c.name+" of "+t.label] = "the type is another one now"
			g.other = 0
		}
		if g.nulled+g.emptied+g.cut+g.other > 0 {
			out[recordPlace{t.label, c.number}] = *g
		}
	}
	if (len(out) > 0 || total-matched > max(0, t.count-now.count)) && intact() {
		if total > matched {
			clear(out) // The records got other keys.
			return 0, nil
		}
		// Every key is still there, so values that moved to another record look the same as
		// keys that did. Nothing is lost, but somebody has to say if that was meant.
		for at, g := range out {
			out[at] = valueChange{other: g.nulled + g.emptied + g.cut + g.other}
		}
	}
	return total - matched, nil
}

// quiet is how many changed values of a kind say nothing about the change: about what the
// old version did at both of its last starts.
func (v *Values) quiet(at recordPlace, kind func(valueChange) int64) (most int64, usual bool) {
	if n := len(v.usual); n >= 2 {
		if a, b := kind(v.usual[n-2][at]), kind(v.usual[n-1][at]); a > 0 && b > 0 {
			return 2 * max(a, b), true
		}
	}
	return 0, false
}

// report says what happened to the filled values of c, which is d now. counted is that
// the missing values were reported already. own is that Antifailure
// removed so many itself.
func (v *Values) report(b *recordTable, c, d *recordColumn, counted bool, own func(n int64) bool, loss func(kind string, drifts bool, detail string)) {
	if v == nil {
		return
	}
	at := recordPlace{b.label, c.number}
	got := v.found[at]
	name := "column " + c.name + " of " + b.label
	if d.name != c.name {
		name = "column " + c.name + " (now renamed) of " + b.label
	}
	say := func(kind string, of func(valueChange) int64, detail string) {
		n := of(got)
		most, usual := v.quiet(at, of)
		if n <= most {
			return
		}
		switch {
		case own(n):
		case v.untried[b.label]:
			v.gaps[b.label] = "its triggers could not be tried"
		case v.wrote[at]:
			v.gaps["column "+c.name+" of "+b.label] = "a trigger of the table writes it"
		default:
			loss(kind, usual && kind == RecordLoss, detail) // A rewrite is a question already.
		}
	}
	emptied := func(g valueChange) int64 {
		if counted {
			return g.emptied
		}
		return g.emptied + g.nulled
	}
	say(RecordLoss, emptied, were(emptied(got), name)+" emptied.")
	say(RecordLoss, func(g valueChange) int64 { return g.cut }, were(got.cut, name)+" cut short.")
	say(RecordRewrite, func(g valueChange) int64 { return g.other }, were(got.other, name)+" changed to another value.")
}

func were(n int64, where string) string {
	if n == 1 {
		return "1 value in " + where + " was"
	}
	return fmt.Sprintf("%d values in %s were", n, where)
}

// complete is that every record of the table was found again by its key.
func (v *Values) complete(t *recordTable) bool {
	if v == nil {
		return false
	}
	gone, ok := v.compared[t.label]
	return ok && gone == 0 && v.kept[t.oid] >= t.count
}

// notes say what was not looked at.
func (v *Values) notes() []string {
	if v == nil || v.was == nil {
		return nil
	}
	var out []string
	why := map[string][]string{}
	for what, reason := range v.gaps {
		why[reason] = append(why[reason], what)
	}
	for reason, of := range why {
		slices.Sort(of)
		out = append(out, "Not checked: changed values in "+strings.Join(of, ", ")+", because "+reason+".")
	}
	for _, t := range v.was.tables {
		gone, ok := v.compared[t.label]
		if !ok {
			continue
		}
		if n := v.kept[t.oid]; n < t.count {
			out = append(out, fmt.Sprintf("Only the first %d of %d records of %s were looked at for changed values.", n, t.count, t.label))
		}
		if gone > 0 {
			out = append(out, fmt.Sprintf("Not checked: changed values in %d of the records of %s, because no record has their key now.", gone, t.label))
		}
	}
	slices.Sort(out)
	return out
}
