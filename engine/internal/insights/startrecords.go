package insights

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Records lost when a change is started on the database of the version before it.
//
// The rehearsal compares records around the migrations of a tool it knows. An app
// that migrates when it starts has no such moment, so there the start itself is it.

// Records is what the tables of one database held after a start.
type Records struct {
	snap *recordSnapshot
	// drops is the most that each table and column lost while it was counted.
	drops map[recordPlace]int64
	// moving are the tables that still changed when the time to count was over.
	moving map[string]bool
	// Emptied is what Antifailure itself removed in the start before this count.
	Emptied Emptied
}

// Emptied is what Antifailure itself removed at a start: Old before the migrations, by the
// names from then, and New after them, by the names from then. None of it is a loss of the
// change that was started.
type Emptied struct{ Old, New map[TakenFrom]Taken }

// TakenFrom is a column of a table, as schema.table, or its records when Column is empty.
type TakenFrom struct{ Table, Column string }

// Taken is how many records or filled values Antifailure removed, and why.
type Taken struct {
	Count int64
	Why   string
}

func (e Emptied) taken(b, a *recordTable, was, is string) Taken {
	out, late := e.Old[TakenFrom{b.schema + "." + b.name, was}], e.New[TakenFrom{a.schema + "." + a.name, is}]
	if out.Why == "" {
		out.Why = late.Why
	}
	out.Count += late.Count
	return out
}

// An app can go on migrating after it answers. So the counts have to stay the same
// for a while, and that has an end.
const (
	settledFor  = 3
	settleLimit = 15 * time.Second
)

// ReadRecords counts every second until nothing changes any more and nobody else is
// writing, and at least for so long. Nil means that nobody could count. After the
// limit it returns the last count, which says what was still changing.
func ReadRecords(ctx context.Context, conn *pgx.Conn, atLeast time.Duration) *Records {
	r := &Records{drops: map[recordPlace]int64{}, moving: map[string]bool{}}
	most, changed, same := map[recordPlace]int64{}, map[string]int{}, 0
	least := time.Now().Add(atLeast)
	until := least.Add(settleLimit)
	for n := 1; ; n++ {
		if now := snapshotRecords(ctx, conn, nil, recordShare, recordTime); now != nil {
			for at, rows := range now.places() {
				most[at] = max(most[at], rows)
				r.drops[at] = max(r.drops[at], most[at]-rows)
			}
			for _, t := range differing(r.snap, now) {
				changed[t] = n
			}
			if same++; now.busy || !sameRecords(r.snap, now) {
				same = 0
			}
			r.snap = now
		}
		if r.snap != nil && same >= settledFor && !time.Now().Before(least) {
			return r
		}
		if time.Now().After(until) {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
	if r.snap == nil {
		return nil
	}
	last := 0
	for _, n := range changed {
		last = max(last, n)
	}
	for t, n := range changed {
		r.moving[t] = n > last-settledFor
	}
	return r
}

// differing are the tables that two counts do not agree about.
func differing(a, b *recordSnapshot) []string {
	if a == nil || b == nil {
		return nil
	}
	was, is, out := a.contents(), b.contents(), []string(nil)
	for k, n := range is {
		if m, ok := was[k]; !ok || m != n {
			out = append(out, strings.SplitN(k, "\x00", 2)[0])
		}
	}
	return out
}

// Same reports whether a copy holds the same tables and columns as the one of the old
// version, with as many values in each. What could not be counted is not the same. Of a
// table that is Moving in the old one, only the tables and columns are compared.
func (r *Records) Same(old *Records) bool {
	if r == nil || old == nil || r == old {
		return r != nil && old != nil
	}
	if r.snap == nil || old.snap == nil {
		return false
	}
	is, was := r.snap.contents(), old.snap.contents()
	for _, held := range []map[string]int64{is, was} {
		for place := range held {
			if table, _, _ := strings.Cut(place, "\x00"); old.moving[table] {
				held[place] = 0
			}
		}
	}
	return maps.Equal(is, was)
}

// Moving are the tables that the app went on changing by itself, so that their counts
// never agree.
func (r *Records) Moving() []string {
	var out []string
	for table, moves := range r.moving {
		if moves {
			out = append(out, table)
		}
	}
	slices.Sort(out)
	return out
}

func sameRecords(a, b *recordSnapshot) bool {
	return a != nil && b != nil && maps.Equal(a.contents(), b.contents())
}

func (s *recordSnapshot) contents() map[string]int64 {
	out := map[string]int64{}
	for _, t := range s.tables {
		out[t.label+"\x00"+t.gap] = t.count
		for _, c := range t.columns {
			out[t.label+"\x00"+t.gap+"\x00"+c.name] = c.filled
		}
	}
	return out
}

func (s *recordSnapshot) rows() (n int64) {
	for _, t := range s.tables {
		n += t.count
	}
	return n
}

// CompareStarts compares the last count of the version before the change with the
// count after the change was started on the same database. base holds a count after
// each start of the old version, oldest first. added are the lines the change adds,
// where an intended removal is declared. values looked at the same starts, or is nil.
func CompareStarts(base []*Records, after *Records, values *Values, added []string) Rehearsal {
	r := Rehearsal{started: true, values: values}
	var old, now *recordSnapshot
	if n := len(base); n > 0 && base[n-1] != nil {
		old = base[n-1].snap
		r.usual, r.moving = usualLosses(base), maps.Clone(base[n-1].moving)
	}
	if after != nil {
		now = after.snap
		if r.moving == nil {
			r.moving = map[string]bool{}
		}
		maps.Copy(r.moving, after.moving)
		r.emptied = after.Emptied
	}
	var declared StatementTiming
	for _, line := range added {
		if m := declaredInCode.FindStringSubmatch(line); m != nil {
			if n, ok := parseRemoval(m[1]); ok {
				declared.removals = append(declared.removals, n)
			}
		}
	}
	r.Statements = []StatementTiming{declared}
	r.compareRecords(old, now)
	r.Statements = nil
	if old != nil && old.rows() == 0 {
		r.RecordNotes = append(r.RecordNotes, "Not checked: lost records, because the version before this change left none in its database.")
	}
	return r
}

// declaredInCode is the line of an SQL migration behind the comment sign of a code file.
var declaredInCode = regexp.MustCompile(`^\s*(?:(?://+|#+|/?\*+)\s*)?(-- antifailure: .+)$`)

// usualLosses is what the old version loses by itself, by table and by column: from
// one start to the next, or while it runs. A loss that was seen once may be chance,
// so it takes the last two starts, and the larger of the two is the most that is excused.
func usualLosses(base []*Records) map[recordPlace]int64 {
	usual := map[recordPlace]int64{}
	if len(base) < 3 {
		return usual
	}
	last := base[len(base)-3:]
	if last[0] == nil || last[1] == nil || last[2] == nil {
		return usual
	}
	lost := func(from, to *Records, at recordPlace) int64 {
		return max(to.drops[at], from.snap.places()[at]-to.snap.places()[at])
	}
	for at := range last[2].snap.places() {
		if a, b := lost(last[0], last[1], at), lost(last[1], last[2], at); a > 0 && b > 0 {
			usual[at] = max(a, b)
		}
	}
	return usual
}

// recordPlace is a table, or one of its columns when the number is not zero.
type recordPlace struct {
	label  string
	column int16
}

func (s *recordSnapshot) places() map[recordPlace]int64 {
	out := map[recordPlace]int64{}
	for _, t := range s.tables {
		if t.partition || t.gap != "" {
			continue
		}
		out[recordPlace{t.label, 0}] = t.count
		for _, c := range t.columns {
			out[recordPlace{t.label, c.number}] = c.filled
		}
	}
	return out
}
