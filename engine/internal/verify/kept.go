package verify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Masked is what masking knows and a scan of the finished copy cannot see.
type Masked struct {
	// Kept are the text columns that hold their original values, by the name they have
	// in the copy, schema.table.column.
	Kept map[string]Original
}

// Original is why a column holds its original values.
type Original struct {
	// Decided says that a rule for exactly this column keeps it, which is somebody's
	// answer.
	Decided bool
	// Keep is that rule, for a column that has none.
	Keep string
}

// KeptColumn is a column that holds what production holds and is not plainly
// harmless. It carries counts and never a value.
type KeptColumn struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
	Column string `json:"column"`
	Looks  string `json:"looks"`
	// Rows is how many values look so, of the Read values that were read.
	Rows int `json:"rows"`
	Read int `json:"read"`
	// All says that Read is every value, and not a part of them.
	All bool `json:"all"`
	// Cut says that some values were too deep, too long or of a type that is not taken
	// apart, or bytes, so that names in them were not looked for.
	Cut bool `json:"cut,omitempty"`
	// Later counts what else was found after the first rows, by the name of its detector.
	Later map[string]int `json:"later,omitempty"`
	// Decided says that a rule for exactly this column keeps it.
	Decided bool `json:"decided"`
}

func (k KeptColumn) String() string {
	why, read := "", "the first %d values"
	if k.Decided {
		why = " by a line in your rules"
	}
	if k.All {
		read = "all %d values"
	}
	what := "Nothing in it looks like people"
	if k.Looks == LooksUnclear {
		what = "It holds text that nobody has judged"
	} else if k.Looks != "" {
		what = fmt.Sprintf("%d values look like %s", k.Rows, looksClass(k.Looks))
	}
	if k.Cut && k.Looks == "" {
		what = "Names were not looked for in all of it"
	} else if k.Cut {
		what += ". Names were not looked for in all of it"
	}
	for _, d := range Detectors() { // Never a word from the report itself.
		if n := k.Later[d.Name]; n > 0 {
			what += fmt.Sprintf(". Further on, a value %s (%d in all)", patternClass(d.Name), n)
		}
	}
	return fmt.Sprintf("%s.%s.%s is kept as it is%s. %s ("+read+" read)", k.Schema, k.Table, k.Column, why, what, k.Read)
}

// looksClass describes a judgement in words, or "" for a detector's name.
func looksClass(looks string) string {
	switch looks {
	case LooksPerson:
		return "names of people"
	case LooksAddress:
		return "street addresses"
	case LooksText:
		return "text with names of people in it"
	}
	return ""
}

const (
	// DefaultTableTime is how long a scan reads the kept columns of one table.
	DefaultTableTime = 5 * time.Second
	// keptRows bounds the read of a kept column in a store without such a limit.
	keptRows = 100_000
)

// judgeKept records what a column with original values looks like, or that only a part of
// it was read, and returns the finding when it looks like people and nobody decided to keep it.
func (r *Report) judgeKept(c Column, s *Shape, read int, all bool, o Original) []Finding {
	looks, rows := s.Judge(c.Table, c.Name)
	cut := s.partly()
	refused := !o.Decided && (looks == LooksPerson || looks == LooksAddress)
	if len(s.later) > 0 || !refused && (looks != "" || !all || cut) {
		r.Kept = append(r.Kept, KeptColumn{Schema: c.Schema, Table: c.Table, Column: c.Name,
			Looks: looks, Rows: rows, Read: read, All: all, Cut: cut, Later: s.later, Decided: o.Decided})
	}
	if !refused {
		return nil
	}
	return []Finding{{Schema: c.Schema, Table: c.Table, Column: c.Name,
		Detector: looks, Example: patternClass(looks), Rows: rows, Read: read, Keep: o.Keep}}
}

// errTimeUp says that a read stopped at its time limit.
var errTimeUp = errors.New("the time limit was reached")

// wholeReader is a source that can read a column to its end within a time limit.
type wholeReader interface {
	readWithin(ctx context.Context, c Column, limit time.Duration, yield func(Row) error) error
}

// readKept reads every value of a column if the time left allows it, and says whether
// it did. It takes what it needed off the time. What it read until the time was up counts
// when it is at least the ordinary sample. For less it returns errTimeUp.
func readKept(ctx context.Context, src Source, c Column, sample int, left *time.Duration, yield func(Row) error) (bool, error) {
	n := 0
	count := func(r Row) error { n++; return yield(r) }
	whole, ok := src.(wholeReader)
	if !ok {
		err := src.Sample(ctx, c, max(sample, keptRows), count)
		return n < max(sample, keptRows), err
	}
	if *left < time.Millisecond {
		return false, errTimeUp
	}
	started := time.Now()
	err := whole.readWithin(ctx, c, *left, count)
	*left -= time.Since(started)
	if errors.Is(err, errTimeUp) && n >= sample {
		return false, nil
	}
	return err == nil, err
}

func (s *postgresSource) readWithin(ctx context.Context, c Column, limit time.Duration, yield func(Row) error) error {
	if s.conn.PgConn().TxStatus() != 'I' {
		return errTimeUp // The limit needs a transaction of its own.
	}
	tx, err := s.conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprint(limit.Milliseconds())); err != nil {
		return err
	}
	until := time.Now().Add(limit)
	err = s.Sample(ctx, c, math.MaxInt64, func(r Row) error {
		if time.Now().After(until) {
			return errTimeUp // Looking at the values takes time as well.
		}
		return cmp.Or(ctx.Err(), yield(r))
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "57014" && ctx.Err() == nil {
		return errTimeUp
	}
	return err
}
