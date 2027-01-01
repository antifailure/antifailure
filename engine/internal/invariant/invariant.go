// Package invariant runs the read only statements a manifest declares against
// the environment's database, so that a flow which appears to succeed while
// corrupting data is caught by the data rather than by the screen.
//
// Until this package existed the engine parsed an invariant, refused a
// malformed one, and showed it in `af explain`, and stopped there. Nothing ran
// the SQL and no report carried a result, which is the shape a half finished
// feature takes: every piece is visible and the thing itself does not happen.
// A green run was evidence that the workflows passed and evidence of nothing
// at all about the data.
//
// An invariant holds when its statement returns no rows. The rows are the
// point: a boolean says something is wrong, a set of rows says which ones, and
// the statement that found them is one somebody can run again by hand.
//
// # Read only is enforced, not trusted
//
// The manifest validator already refuses a statement that names a writing
// keyword, and that check cannot be complete. `SELECT do_the_thing()` names no
// keyword and writes, because the writing is inside the function. So every
// invariant runs inside a transaction opened READ ONLY, which is Postgres
// refusing the write rather than this package believing it will not happen,
// and the transaction is rolled back whatever the result. The static check
// catches the common mistake early with a good message; the transaction is
// what makes the promise true.
package invariant

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	afclock "github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Postgres SQLSTATE codes this package turns into the two error codes the
// catalog reserves for invariants.
const (
	// sqlstateReadOnly is read_only_sql_transaction, raised when a statement
	// attempts to write inside a READ ONLY transaction.
	sqlstateReadOnly = "25006"
	// sqlstateCanceled is query_canceled, which is what statement_timeout
	// raises when it fires.
	sqlstateCanceled = "57014"
)

// DefaultTimeout is how long one invariant may take.
//
// Invariants run after every workflow, so the cost is paid once per workflow
// and not once per run. Thirty seconds is generous for a read that is supposed
// to be quick and short enough that a runaway one is a failure rather than a
// hang.
const DefaultTimeout = 30 * time.Second

// DefaultMaxRows is how many violating rows are kept as evidence.
//
// Enough to see the shape of the problem, few enough that a check which finds
// a million broken rows does not pull a million rows over the wire or paste
// them into a pull request comment.
const DefaultMaxRows = 5

// Options tunes a run.
type Options struct {
	wholeRowID bool // Expected writes compare all projected values before rendering.
	// Timeout is the per invariant limit. Zero means DefaultTimeout.
	Timeout time.Duration
	// MaxRows is how many violating rows to keep. Zero means DefaultMaxRows.
	MaxRows int
	// Clock is what a polled invariant reads the time from and pauses on
	// between polls. Nil means the wall clock, which is what every caller in
	// production passes. A test passes a clock.Fake, so the number of polls is
	// the one the schedule makes and not the number a loaded machine had time
	// for.
	Clock afclock.Clock
	// Redact removes known secrets from what is read. Without one no value is
	// read at all, only how many rows there are and what the columns are
	// called, so that a caller who forgets it cannot leak.
	Redact Redactor
}

// Redactor is the part of *redact.Redactor that reading needs.
type Redactor interface {
	String(string) string
	// Registered are the secret values it knows.
	Registered() []string
}

func (o Options) timeout() time.Duration {
	if o.Timeout <= 0 {
		return DefaultTimeout
	}
	return o.Timeout
}

func (o Options) maxRows() int {
	if o.MaxRows <= 0 {
		return DefaultMaxRows
	}
	return o.MaxRows
}

func (o Options) clock() clock {
	if o.Clock == nil {
		return realClock{}
	}
	return o.Clock
}

// Result is what one invariant did.
//
// Held and Err are separate on purpose. An invariant that could not be run has
// not been shown to be violated, and reporting it as a violation would blame
// the application for something that is ours. Callers that treat any non-Held
// result as a failure would say the data is broken when the truth is that the
// check timed out.
type Result struct {
	Name        string
	Description string
	// Held is true when the statement returned no rows. It is false only when
	// rows came back; a result that could not be produced leaves it false and
	// sets Err, so read Err first.
	Held bool
	// Columns names the evidence columns, in the statement's own order.
	Columns []string
	// Rows is the evidence, at most MaxRows of them.
	Rows [][]string
	// More is true when the statement returned more rows than were kept.
	More bool
	// Duration is how long the statement took. For a polled invariant it is the
	// last evaluation's time, because that is the evidence the rows came from.
	Duration time.Duration
	// Err is why this invariant produced no verdict. AF-AGT-010 for a timeout,
	// AF-AGT-011 for a write attempt, and the underlying error otherwise.
	Err error
	// Attempts is how many times the statement was evaluated. Zero means the
	// invariant was not polled, which is every invariant without a timeout.
	Attempts int
	// Waited is the time from the first evaluation to the verdict. Zero when
	// the invariant was not polled.
	Waited time.Duration
	// TimedOut is true when polling ended because the timeout passed while the
	// invariant still returned rows. Such a result is also Violated.
	TimedOut bool
	// Note says something about the verdict a reader would otherwise miss. It is
	// set when a violation was shown, and then the database stopped answering
	// before the timeout: the rows are still the evidence, and the note says the
	// last checks could not reach the database. Combine sets it as well, to say
	// when the watch saw the rule broken. Empty for every other result. It leaves
	// this machine, so it is in our words only: what the database said is WatchErr.
	Note string
	// ids tells one row from another by the whole first column, which Rows may
	// hold only the beginning of.
	ids []string
	// Asked is how many asks were answered during the workflows, and WatchErr
	// the last reason for one that was not, or for the last checks of a rule with a
	// timeout. WatchErr can quote data, as Err can.
	Asked    int
	WatchErr error
	// Healed is what the watch saw during the workflows and the ask after them
	// did not: rows that broke the rule for a while. Set by Combine only.
	Healed *Healed
}

// Healed is a break that was over by the time the workflows had finished.
type Healed struct {
	// From and Until are those of the row that stayed broken the longest.
	From, Until time.Time
	// Rows is how many rows were broken and then not.
	Rows int
	// FromStart is true when that row was already broken as the workflows began.
	FromStart bool
	// Unconfirmed is true when the database could not be asked afterwards, so
	// that Until is only the last time the row was seen.
	Unconfirmed bool
	Columns     []string
	// Evidence is up to DefaultMaxRows of the rows, the longest break first.
	Evidence [][]string
}

// Ran reports whether this invariant produced a verdict either way.
func (r Result) Ran() bool { return r.Err == nil }

// Violated reports whether this invariant was shown to be broken.
//
// An invariant that could not be run is not violated. That distinction is the
// same one the report makes between a failed workflow and a blocked one.
func (r Result) Violated() bool { return r.Err == nil && !r.Held }

// Summary is the whole run in the terms a caller decides on.
type Summary struct {
	Results []Result
}

// Violated returns the invariants shown to be broken.
func (s Summary) Violated() []Result {
	var out []Result
	for _, r := range s.Results {
		if r.Violated() {
			out = append(out, r)
		}
	}
	return out
}

// Errored returns the invariants that produced no verdict.
func (s Summary) Errored() []Result {
	var out []Result
	for _, r := range s.Results {
		if r.Err != nil {
			out = append(out, r)
		}
	}
	return out
}

// Held reports whether every invariant ran and every one held.
//
// False when anything was violated AND when anything could not be run, because
// "every invariant held" is a claim, and a check that did not happen is not
// evidence for it.
func (s Summary) Held() bool {
	for _, r := range s.Results {
		if !r.Held || r.Err != nil {
			return false
		}
	}
	return true
}

// Conn is the part of *pgx.Conn this package uses, so a caller can pass a
// pooled connection or a test double.
type Conn interface {
	BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
}

// Connector opens a database connection for a run. It returns the connection
// and the function that closes it. RunWith calls it lazily and again after a
// connection class error, so a database restart mid run is not read as the
// data being wrong.
type Connector func(ctx context.Context) (Conn, func(), error)

// Run executes every invariant over one connection and returns one result each,
// in the order the manifest declares them.
//
// Run cannot reconnect. It hands the same connection to every invariant, so
// after a dead connection every later invariant fails with it. That is the
// behaviour the test for Run documents, and production uses RunWith, which
// opens a fresh connection after one dies.
//
// One invariant failing, timing out or erroring never stops the others: a run
// that stopped at the first violation would hide the second, and somebody
// fixing the first would then discover the second on the next run rather than
// this one.
func Run(ctx context.Context, conn Conn, invs []schema.Invariant, o Options) Summary {
	same := func(context.Context) (Conn, func(), error) { return conn, func() {}, nil }
	return RunWith(ctx, same, invs, o)
}

// RunWith executes every invariant and returns one result each, in manifest
// order, opening the connection through connect.
//
// The connection is opened on the first evaluation, not up front, and it is
// closed when the run returns. After any connection class error it is closed
// and dropped, so the next evaluation, whether a later poll of the same
// invariant or the next invariant, opens a fresh one. If that open fails, the
// evaluation fails with a connection class error, which a polled invariant
// retries until its timeout and a one shot invariant reports as not run.
func RunWith(ctx context.Context, connect Connector, invs []schema.Invariant, o Options) Summary {
	s := &session{connect: connect}
	defer s.close()

	out := Summary{Results: make([]Result, 0, len(invs))}
	for _, inv := range invs {
		// A cancelled run stops here rather than attempting the rest. Carrying
		// on would spend a round trip each to produce a list of identical
		// cancellation errors, and somebody reading the report would have to
		// work out that none of them is about their data. The ones not reached
		// are reported as unrun, which is what they are.
		if err := ctx.Err(); err != nil {
			out.Results = append(out.Results, Result{
				Name: inv.Name, Description: inv.Description,
				Err: fmt.Errorf("invariant %s was not run: %w", inv.Name, err),
			})
			continue
		}
		out.Results = append(out.Results, check(ctx, s, inv, o))
	}
	return out
}

// session is the one connection a run is using, and the means to replace it.
type session struct {
	connect Connector
	conn    Conn
	closer  func()
}

// current returns the open connection, opening one if there is none. A failed
// open is wrapped so connectionClass retries it like any dropped connection.
func (s *session) current(ctx context.Context) (Conn, error) {
	if s.conn != nil {
		return s.conn, nil
	}
	conn, closer, err := s.connect(ctx)
	if err != nil {
		return nil, reconnectError{err: err}
	}
	s.conn, s.closer = conn, closer
	return conn, nil
}

// drop closes the connection after a connection class error, so the next
// evaluation opens a fresh one rather than reusing the dead one.
func (s *session) drop() {
	if s.closer != nil {
		s.closer()
	}
	s.conn, s.closer = nil, nil
}

// close ends the run's connection. Called once, when the run returns.
func (s *session) close() { s.drop() }

// reconnectError marks a failure to open the connection again. It is a
// connection class failure by definition: the database was not reachable, which
// says nothing about the data.
type reconnectError struct{ err error }

func (e reconnectError) Error() string { return "reconnecting to the database: " + e.err.Error() }
func (e reconnectError) Unwrap() error { return e.err }

func one(ctx context.Context, conn Conn, inv schema.Invariant, o Options) Result {
	res := Result{Name: inv.Name, Description: inv.Description}
	timeout := o.timeout()

	d, err := inReadOnly(ctx, conn, inv.Name, timeout, func(ctx context.Context, tx pgx.Tx) error {
		got, err := query(ctx, tx, bound(inv.SQL, o.maxRows()), o)
		res.Columns, res.Rows, res.More, res.ids = got.columns, got.rows, got.more, got.ids
		return err
	})
	res.Duration = d
	if err != nil {
		res.Columns, res.Rows, res.More, res.ids = nil, nil, false, nil
		res.Err = err
		return res
	}
	res.Held = len(res.Rows) == 0
	return res
}

// inReadOnly runs fn in a read only transaction that is always rolled back, and
// returns how long it took. Every statement this package sends goes through it.
func inReadOnly(ctx context.Context, conn Conn, name string, timeout time.Duration,
	fn func(ctx context.Context, tx pgx.Tx) error,
) (time.Duration, error) {
	// Two mechanisms, because one is not reliable on its own.
	//
	// statement_timeout is the one that should fire: Postgres cancels the
	// statement and the error carries 57014, which says precisely what
	// happened. The context deadline is a backstop for a server that never
	// answers at all, and it is set later so that Postgres normally wins.
	//
	// It does not always win. On a loaded machine the round trip after the
	// cancel can take longer than the grace period, and then the context
	// fires first and the error is a bare "context deadline exceeded". That
	// was not a hypothetical: it happened while another suite was using the
	// same server. So the classification below treats a deadline on THIS
	// context as the same answer, because it is: the invariant did not finish
	// in time. Racing for a better error message is fine; depending on
	// winning that race for a correct one is not.
	deadline := timeout + grace(timeout)
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	started := time.Now()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{
		AccessMode: pgx.ReadOnly,
		IsoLevel:   pgx.RepeatableRead,
	})
	if err != nil {
		return time.Since(started), fmt.Errorf("invariant %s: opening a read only transaction: %w", name, err)
	}
	// Rolled back whichever way this goes. An invariant observes and never
	// keeps anything, and a read only transaction has nothing to commit.
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		// A session's advisory lock outlives the rollback, and a function can
		// take one without its name being in the statement. Held on this
		// connection it would block the application for the whole run.
		if c, ok := conn.(interface {
			Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
		}); ok {
			_, _ = c.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock_all() AS "+StatementMark)
		}
	}()

	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = "+msLiteral(timeout)); err != nil {
		return time.Since(started), fmt.Errorf("invariant %s: setting the statement timeout: %w", name, err)
	}

	if err := fn(ctx, tx); err != nil {
		return time.Since(started), classify(name, timeout, err, ctx.Err())
	}
	return time.Since(started), nil
}

// bound wraps the statement so Postgres stops producing rows once there are
// enough, rather than this package reading a few and abandoning the rest.
//
// Abandoning is what the obvious implementation does, and it does not work.
// Breaking out of the row loop and closing leaves pgx to drain the portal to
// completion before the connection can be used again, so an invariant that
// matches a million rows pulls a million rows over the wire to throw them
// away, and one over an unbounded join never returns at all. A test that read
// five rows out of a four trillion row cross join proved it: the statement
// timeout never fired, because the statement had already delivered its first
// rows and it was the draining that hung.
//
// LIMIT max+1 puts the bound where the rows are. The extra row is how More is
// known without counting: max+1 rows back means there are more than max.
//
// Every form the manifest validator permits survives the wrap, which is
// checked against a real server rather than assumed: SELECT, WITH, VALUES and
// TABLE, an inner ORDER BY, and duplicate output column names, which a
// subquery is allowed to have as long as nothing references them by name.
func bound(sql string, max int) string {
	return fmt.Sprintf("SELECT * FROM %s LIMIT %d", source(sql), max+1)
}

// StatementMark is in the text of every statement this package sends, so that
// what reads the database's own statistics can leave our questions out of the
// project's traffic.
const StatementMark = "af_invariant"

// source is the declared statement as something to select from. The newline is
// what lets a statement end in a line comment without swallowing the bracket.
func source(sql string) string {
	return fmt.Sprintf("(%s\n) AS %s", strings.TrimSuffix(strings.TrimSpace(sql), ";"), StatementMark)
}

// maxCell is how much of one value is read. Enough to recognise a row by, and
// a text of a million characters stays where it is.
const maxCell = 200

// Withheld stands for a value that must not be shown.
const Withheld = "(withheld)"

// lookAhead is how much of a value is read past the first thousand characters.
// It is there so that a secret near the cut is seen whole, so it is longer than
// the longest one that is registered.
func lookAhead(red Redactor) int {
	longest := 256
	if red != nil {
		for _, v := range red.Registered() {
			longest = max(longest, utf8.RuneCountInString(v)+1)
		}
	}
	return min(longest, 32<<10)
}

// cell is one value for display, from what the server returned of it.
func cell(v string, ahead int, red Redactor) string {
	if red == nil {
		return Withheld
	}
	if utf8.RuneCountInString(v) < 1000+ahead {
		return Quote(v, maxCell, red)
	}
	// The server cut it. If a secret may go on behind the cut, nothing of the
	// value is shown.
	if i := strings.LastIndex(v, "-----BEGIN"); i >= 0 && !strings.Contains(v[i:], "-----END") {
		return Withheld
	}
	if loc := hexRun.FindStringIndex(v[max(0, len(v)-2*minHex):]); loc != nil && isHex(v[len(v)-1]) {
		return Withheld
	}
	for _, secret := range red.Registered() {
		for n := min(len(secret)-1, len(v)); n >= 4; n-- {
			if strings.HasSuffix(v, secret[:n]) {
				return Withheld
			}
		}
	}
	// One that only looks like a secret is found by its shape, and half of it
	// has another shape, so the end is left out as well.
	runes := []rune(Quote(v, len(v), red))
	short := Quote(string(runes[:max(0, len(runes)-ahead)]), maxCell-1, red)
	return strings.TrimSuffix(short, "…") + "…"
}

type answer struct {
	columns []string
	rows    [][]string
	ids     []string
	more    bool
}

// query runs a statement that carries its own LIMIT and keeps at most the
// asked for number of rows.
//
// The exact count past the limit is deliberately not known, which is why
// Result carries More rather than a total: "at least six" is honest, and a
// number that cost a million rows to compute would not be worth it.
//
// Every value is cut by the server, and cleaned and redacted here, so nothing
// further on has to remember to do it.
func query(ctx context.Context, tx pgx.Tx, sql string, o Options, args ...any) (answer, error) {
	var out answer
	desc, err := tx.Prepare(ctx, "", sql)
	if err != nil {
		return out, err
	}
	ahead := lookAhead(o.Redact)
	names, values := make([]string, 0, len(desc.Fields)), make([]string, 0, len(desc.Fields))
	for i, f := range desc.Fields {
		out.columns = append(out.columns, Quote(f.Name, maxCell, o.Redact))
		// Named by position, because a statement may return one name twice.
		c := fmt.Sprintf("c%d", i+1)
		names = append(names, c)
		switch f.DataTypeOID {
		case pgtype.ByteaOID:
			// Nobody can read it, and no redactor can.
			values = append(values, fmt.Sprintf("'(' || octet_length(%s) || ' bytes)'", c))
		case pgtype.DateOID, pgtype.TimestampOID, pgtype.TimestamptzOID:
			values = append(values, c)
		default:
			values = append(values, fmt.Sprintf("left(%s::text, %d)", c, 1000+ahead))
		}
	}
	if len(names) > 0 {
		// The last column says which row it is, by default using the first value. Not md5: a
		// server in FIPS mode refuses it, and only when there is a broken row to show.
		// The collation is named for a value that has none of its own.
		identity := "c1"
		if o.wholeRowID {
			identity = StatementMark
		}
		sql = fmt.Sprintf("SELECT %s, hashtextextended(%s::text COLLATE \"C\", 0)::text FROM (%s\n) AS %s(%s)",
			strings.Join(values, ", "), identity, sql, StatementMark, strings.Join(names, ", "))
	}
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return answer{}, err
	}
	defer rows.Close()
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return answer{}, err
		}
		id := ""
		if n := len(vals); n > 0 {
			id, _ = vals[n-1].(string)
			vals = vals[:n-1]
		}
		out.ids = append(out.ids, id)
		out.rows = append(out.rows, render(vals, ahead, o.Redact))
	}
	// Checked rather than ignored, because a statement_timeout that fires
	// mid-stream surfaces here rather than from Query.
	if err := rows.Err(); err != nil {
		return answer{}, err
	}
	if out.more = len(out.rows) > o.maxRows(); out.more {
		out.rows, out.ids = out.rows[:o.maxRows()], out.ids[:o.maxRows()]
	}
	return out, nil
}

// render turns one row into strings for display.
func render(vals []any, ahead int, red Redactor) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		switch t := v.(type) {
		case nil:
			out[i] = "NULL"
		case time.Time:
			out[i] = cell(t.UTC().Format(time.RFC3339), ahead, red)
		default:
			out[i] = cell(fmt.Sprint(t), ahead, red)
		}
	}
	return out
}

// minHex is how many hex digits are worth reading. A secret has at least as many.
const minHex = 8

var hexRun = regexp.MustCompile(fmt.Sprintf("[0-9A-Fa-f]{%d,}", minHex))

func isHex(c byte) bool { return strings.IndexByte("0123456789abcdefABCDEF", c) >= 0 }

// unhex marks each run of hex digits that spells a secret. Postgres writes bytea
// this way, also inside a json value, an array, a row and an error.
func unhex(s string, red Redactor) string {
	return hexRun.ReplaceAllStringFunc(s, func(run string) string {
		// A digit that belongs to the text before it moves every pair by one.
		for from := range 2 {
			pairs := run[from:]
			raw, err := hex.DecodeString(pairs[:len(pairs)&^1])
			if text := string(raw); err == nil && red.String(text) != text {
				return redact.Marker
			}
		}
		return run
	})
}

// Quote is the one way in for words that came out of the database: a value, a
// column's name, an error. Known secrets go first, while the text is still as
// it was, because cleaning can change one. Then control and format characters
// go, and secrets once more, for one that such a character had divided. It is
// cut at the very end, so that a cut cannot leave half a secret.
func Quote(s string, most int, red Redactor) string {
	s = strings.ToValidUTF8(s, "")
	if red != nil {
		s = unhex(red.String(s), red)
	}
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)), " ")
	if red != nil {
		s = unhex(red.String(s), red)
	}
	if runes := []rune(s); len(runes) > most {
		s = string(runes[:most]) + "…"
	}
	return s
}

// grace is how long past statement_timeout the context waits.
//
// Proportional rather than fixed, because the round trip that carries the
// cancellation is what has to fit in it, and a machine slow enough to make a
// short invariant miss its timeout is slow enough to need more than a constant.
// Never less than five seconds, so a 100ms invariant on a busy laptop still
// gets a sane cancellation window.
func grace(timeout time.Duration) time.Duration {
	g := timeout / 2
	if g < 5*time.Second {
		g = 5 * time.Second
	}
	return g
}

// classify turns a failed statement into the catalog code that describes it.
//
// ctxErr is this invariant's own context error, consulted because a deadline
// that fires here means the same thing statement_timeout means and should not
// reach somebody as "context deadline exceeded".
func classify(name string, timeout time.Duration, err error, ctxErr error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case sqlstateCanceled:
			return aferrors.Wrap(err, aferrors.AFAGT010,
				"invariant", name, "timeout", timeout.String())
		case sqlstateReadOnly:
			return aferrors.Wrap(err, aferrors.AFAGT011, "invariant", name)
		}
	}
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return aferrors.Wrap(err, aferrors.AFAGT010,
			"invariant", name, "timeout", timeout.String())
	}
	return fmt.Errorf("invariant %s: %w", name, err)
}

// msLiteral renders a duration as an integer millisecond literal.
//
// statement_timeout takes no parameter, so this is interpolated. It is built
// from a time.Duration and can only ever be digits.
func msLiteral(d time.Duration) string {
	ms := d.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return fmt.Sprintf("%d", ms)
}
