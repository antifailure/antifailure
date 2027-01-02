package invariant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Expected is a statement that selects something a run should have done, such
// as an order that was refunded.
//
// It is met by a row that was not there before the workflows. "Any row" would
// be the simple reading and it would be worthless: the environment starts as a
// copy of real data, that copy already holds a refunded order, and the
// statement would be met for ever by a run that never refunded anything.
type Expected struct {
	Invariant schema.Invariant
	// Met is true once a new row was seen, and At is when.
	Met bool
	At  time.Time
	// Columns and Rows are the new rows, at most DefaultMaxRows. Empty when
	// the new rows look the same as old ones and only their number told.
	Columns []string
	Rows    [][]string
	Asks    int
	// Err is why it could not be asked, so that nothing is known either way.
	Err error
	// WasThere is how many rows the statement returned before the workflows.
	WasThere int64

	after     *before
	before    *before
	beforeErr error
	pace      pace
}

// before is what a statement returned when the workflows had not started. Nil
// means that nothing was compared, and then any row meets it.
type before struct {
	count int64
	// digests is one number a row, nil when there were too many to keep.
	digests []int64
}

// WriteEvidence compares the rule and its observations without saving SQL,
// individual row hashes or report cells. A count alone has no row identity.
type WriteEvidence struct {
	Settled    bool   `json:"settled"`
	Definition string `json:"definition"`
	Before     string `json:"before"`
	Observed   string `json:"observed"`
}

// ObserveWrites samples the same projection after all workflows and waits.
// The first successful poll still decides the verdict, even if a later
// transaction changes or removes that row.
func ObserveWrites(ctx context.Context, connect Connector, settled []Expected, o Options) {
	rules := make([]schema.Invariant, len(settled))
	for i, e := range settled {
		rules[i] = e.Invariant
	}
	for i, final := range Expect(ctx, connect, rules, o) {
		settled[i].after = final.before
	}
}

func (e Expected) Evidence() WriteEvidence {
	rule := e.Invariant
	data, _ := json.Marshal([]string{rule.Name, rule.SQL, rule.Wait, rule.Timeout})
	return WriteEvidence{
		Settled:    true,
		Definition: fmt.Sprintf("%x", sha256.Sum256(data)),
		Before:     e.before.fingerprint(),
		Observed:   e.after.fingerprint(),
	}
}

func (b *before) fingerprint() string {
	if b == nil {
		return "unavailable"
	}
	if b.count > maxDigests {
		return fmt.Sprintf("count-only:%d", b.count)
	}
	ids := slices.Clone(b.digests)
	slices.Sort(ids)
	data, _ := json.Marshal(ids)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// maxDigests bounds what is remembered. The comparison is a hashed lookup in
// Postgres for as long as the list fits its working memory, and a scan of the
// list for each row past that.
const maxDigests = 20000

// ExpectAnyRow is the list for a place where there is no "before": any row
// meets it.
func ExpectAnyRow(invs []schema.Invariant) []Expected {
	out := make([]Expected, 0, len(invs))
	for _, inv := range invs {
		out = append(out, Expected{Invariant: inv})
	}
	return out
}

// Expect asks what is there already. It is called before the workflows start.
func Expect(ctx context.Context, connect Connector, invs []schema.Invariant, o Options) []Expected {
	s := &session{connect: connect}
	defer s.close()
	out := ExpectAnyRow(invs)
	for i := range out {
		e := &out[i]
		b := &before{}
		e.beforeErr = s.read(ctx, e.Invariant.Name, o.timeout(), func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, fmt.Sprintf("SELECT hashtextextended(%[2]s::text, 0) FROM %[1]s LIMIT %[3]d",
				source(e.Invariant.SQL), StatementMark, maxDigests+1))
			if err != nil {
				return err
			}
			b.digests, err = pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return err
			}
			b.count = int64(len(b.digests))
			if len(b.digests) > maxDigests {
				b.digests = nil
				return countRows(ctx, tx, e.Invariant.SQL, &b.count)
			}
			return nil
		})
		if e.beforeErr == nil {
			e.before, e.WasThere = b, b.count
		}
	}
	return out
}

// Settle asks, after the workflows, for everything not met yet. One with a
// timeout is asked until it is met or the timeout has passed, because the thing
// may be a worker's to do.
func Settle(ctx context.Context, connect Connector, exp []Expected, o Options) []Expected {
	s := &session{connect: connect}
	defer s.close()
	out := append([]Expected(nil), exp...)
	for i := range out {
		e := &out[i]
		if e.Met {
			continue
		}
		if e.Invariant.Timeout == "" {
			e.ask(ctx, s, o)
			continue
		}
		w, err := windowOf(e.Invariant)
		if err != nil {
			e.Err = err
			continue
		}
		// poll waits for Held, and what is waited for here is a row.
		res := poll(ctx, e.Invariant.Name, "", w, func(c context.Context) Result {
			e.ask(c, s, o)
			return Result{Held: e.Met, Err: e.Err}
		}, realClock{})
		e.Err = res.Err
	}
	return out
}

// ask looks once and records what it found.
func (e *Expected) ask(ctx context.Context, s *session, o Options) {
	e.Asks++
	var got answer
	few := o
	few.MaxRows = DefaultMaxRows
	met := false
	sql := e.Invariant.SQL
	e.Err = s.read(ctx, e.Invariant.Name, o.timeout(), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if e.before == nil {
			got, err = query(ctx, tx, bound(sql, DefaultMaxRows), few)
			met = len(got.rows) > 0
			return err
		}
		if e.before.digests != nil {
			got, err = query(ctx, tx, fmt.Sprintf(
				"SELECT * FROM %[1]s WHERE hashtextextended(%[2]s::text, 0) NOT IN (SELECT unnest($1::bigint[])) LIMIT %[3]d",
				source(sql), StatementMark, DefaultMaxRows+1), few, e.before.digests)
			if err != nil || len(got.rows) > 0 {
				met = err == nil
				return err
			}
		}
		// A statement may select nothing that tells one row from another, such
		// as the status alone. Then one more row than before is the answer.
		var count int64
		if err := countRows(ctx, tx, sql, &count); err != nil {
			return err
		}
		met = count > e.before.count
		return nil
	})
	if e.Err != nil || !met {
		return
	}
	if e.beforeErr != nil {
		e.Err = fmt.Errorf("it could not be asked before the workflows, so whether these rows are new is not known: %w", e.beforeErr)
		return
	}
	e.Met, e.At, e.Columns, e.Rows = true, time.Now(), got.columns, got.rows
}

func countRows(ctx context.Context, tx pgx.Tx, sql string, into *int64) error {
	return tx.QueryRow(ctx, "SELECT count(*) FROM "+source(sql)).Scan(into)
}

// read runs fn in a read only transaction on the session's connection, and
// replaces a connection that dropped.
func (s *session) read(ctx context.Context, name string, timeout time.Duration, fn func(context.Context, pgx.Tx) error) error {
	conn, err := s.current(ctx)
	if err != nil {
		return fmt.Errorf("invariant %s: %w", name, err)
	}
	_, err = inReadOnly(ctx, conn, name, timeout, fn)
	if err != nil && connectionClass(err) {
		s.drop()
	}
	return err
}

// Unmet reports that it was asked and that the run never did it.
func (e Expected) Unmet() bool { return !e.Met && e.Err == nil }
