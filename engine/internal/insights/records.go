package insights

import (
	"fmt"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
)

type RecordChange struct {
	Table  string `json:"table,omitempty"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

const (
	RecordLoss    = "loss"
	RecordRemoval = "removal"
	// RecordMoving is a loss in a table that was still changing.
	RecordMoving = "moving"
	// RecordRewrite is filled values that are others now. Somebody has to say if that was meant.
	RecordRewrite = "rewrite"
)

func (r Rehearsal) RecordSummary() string {
	var b strings.Builder
	for _, n := range r.RecordNotes {
		fmt.Fprintln(&b, coverage.Flatten(n))
	}
	for _, c := range r.Records {
		prefix := "Failure"
		if c.Kind != RecordLoss {
			prefix = "Warning"
		}
		fmt.Fprintf(&b, "%s: %s\n", prefix, coverage.Flatten(c.Detail))
	}
	return b.String()
}

// unread notes a comparison that should have run and did not.
func (r *Rehearsal) unread(line string) {
	r.RecordNotes = append(r.RecordNotes, line)
	r.RecordsUnread = append(r.RecordsUnread, line)
}

func (r *Rehearsal) compareRecords(old, now *recordSnapshot) {
	note := func(table, kind, detail string) { r.Records = append(r.Records, RecordChange{table, kind, detail}) }
	if old == nil || now == nil {
		r.unread("Not checked: lost records, because a database snapshot was unavailable.")
		return
	}
	if len(old.tables) == 0 {
		if r.Tool == ToolCommand {
			r.RecordNotes = append(r.RecordNotes, "There were no tables on the copy before the migration, so we could not check for lost records.")
		}
		return
	}
	partial := r.Failed && r.CommittedFiles == 0
	declared := r.declaredRemovals()
	names := map[string]int{}
	for _, t := range old.tables {
		names[t.name]++
	}
	compared, excused, grown := 0, false, []string(nil)
	busy := false
	for _, b := range old.tables {
		whole := b.count > 0
		a := now.find(b)
		skipPart := func(part, why string) {
			whole = false
			r.RecordNotes = append(r.RecordNotes, "Not checked: "+part+b.label+", because "+why+".")
		}
		skip := func(why string) { skipPart("", why) }
		missed := func(why string) {
			whole = false
			r.unread("Not checked: " + b.label + ", because " + why + ".")
		}
		intended := declared[removal{schema: b.schema, table: b.name}] || declared[removal{table: b.name}] && names[b.name] == 1
		// drifts is that the old version loses some in this very place by itself, but fewer.
		report := func(kind string, drifts bool, detail string) {
			bare := declared[removal{table: b.name}]
			// A migration that moves the table names it by its new place.
			moved := a != nil && declared[removal{schema: a.schema, table: a.name}]
			if declared[removal{schema: b.schema, table: b.name}] || moved || bare && names[b.name] == 1 {
				note(b.label, RecordRemoval, strings.TrimSuffix(detail, ".")+" (the migration file says this is intended).")
				return
			}
			if r.External && kind == RecordLoss {
				note(b.label, kind, detail+" If this is intended, set policy.migration_failed to warn for this change.")
				return
			}
			if r.moving[b.label] {
				note(b.label, RecordMoving, detail+" The table was still changing when it was counted, so this may be a cleanup of the app itself.")
				return
			}
			if drifts {
				note(b.label, RecordMoving, detail+" The version before this change loses records there at every start too, but fewer.")
				return
			}
			if bare {
				detail += " Several tables have this name. Please write the schema in the comment."
			}
			if r.External {
				note(b.label, kind, detail)
				return
			}
			detail += " If intentional, add this line to the migration: -- antifailure: removes records from " + b.label + " because <reason>"
			if r.started {
				detail += " (in a code file, behind its comment sign)"
			}
			note(b.label, kind, detail)
		}
		loss := func(drifts bool, detail string) { report(RecordLoss, drifts, detail) }
		usual := func(column int16, lost int64) bool { return lost <= r.usual[recordPlace{b.label, column}] }
		// filled is that the filled values were counted, and not only the records.
		filled, rebuilt := false, a != nil && a.oid != b.oid
		const everyStart = "the version before this change loses as many there by itself"
		// A limit of the project has the same answer on every run. A table that can only be
		// counted before or after does not.
		always := b.always || b.slow && (a == nil || a.slow)
		switch {
		case a == nil && !partial && (b.partition || b.gap != "") && !intended:
			missed("the migration removed it and nobody knows what it held")
		case b.partition || a != nil && a.partition:
			skip("it is or was a partition or a partitioned table")
		case b.gap != "" && always:
			skip(b.gap)
		case b.gap != "":
			missed(b.gap)
		case old.busy || now.busy:
			whole, busy = false, true
		case a == nil:
			if partial {
				skip("the migration run stopped before it finished")
			} else if b.count > 0 {
				loss(false, fmt.Sprintf("The migration removed the table %s, which had %s.", b.label, count(int(b.count), "row")))
			}
		case a.always:
			// It was counted before, so the migration did this and not the project.
			missed("since the migration, " + a.gap + ". If this is intended, set policy.unevaluated to warn for this change")
		case a.gap != "":
			missed(a.gap)
		case a.count < b.count && usual(0, b.count-a.count):
			excused = true
			skip(everyStart)
		case a.count < b.count:
			loss(r.usual[recordPlace{b.label, 0}] > 0, fmt.Sprintf("%s lost %s (%d before, %d after).", b.label, count(int(b.count-a.count), "record"), b.count, a.count))
		case !r.started && (a.oid != b.oid || a.count != b.count):
			whole = false
		default:
			filled = true
			if a.count > b.count && !r.values.complete(b) {
				whole, grown = false, append(grown, b.label)
			}
			for _, c := range b.columns {
				d := a.column(c, rebuilt)
				part := "column " + c.name + " of "
				switch {
				case c.filled == 0 || d == nil && !r.started:
				case d == nil && rebuilt:
					skipPart(part, "the table was built again and has no column of that name")
				case d == nil:
					loss(false, fmt.Sprintf("%s%s is gone, and it had %s.", part, b.label, count(int(c.filled), "filled value")))
				case d.filled < c.filled && usual(c.number, c.filled-d.filled):
					excused = true
					skip(everyStart)
				case d.filled < c.filled:
					// A migration can build the new name out of a row, so only
					// the old one is printed.
					name := "column " + c.name
					if d.name != c.name {
						name += " (now renamed)"
					}
					loss(r.usual[recordPlace{b.label, c.number}] > 0, fmt.Sprintf("%s of %s has %s.", name, b.label, count(int(c.filled-d.filled), "fewer filled value")))
				}
			}
		}
		if a != nil && !a.partition && !b.partition && a.gap == "" && b.gap == "" && !old.busy && !now.busy {
			if a.label != b.label && slices.ContainsFunc(now.tables, func(t *recordTable) bool { return t.label == b.label }) {
				r.RecordNotes = append(r.RecordNotes, "The old "+b.label+" is called "+a.label+" now, and that one was compared.")
			}
			for _, c := range b.columns {
				if d := a.column(c, rebuilt); d != nil {
					r.values.report(b, c, d, filled && d.filled < c.filled, report)
				}
			}
		}
		if whole {
			compared++
		}
	}
	r.RecordNotes = append(r.RecordNotes, r.values.notes()...)
	if len(grown) > 0 {
		r.RecordNotes = append(r.RecordNotes, "Not checked: lost records in "+strings.Join(grown, ", ")+", because new records could hide a lost one.")
	}
	if !excused && (r.started || len(r.Pending) > 0 || !sameRecords(old, now)) {
		r.RecordsCompared = compared
	}
	if busy {
		r.unread("Not checked: lost records, because another session had an open transaction on this copy.")
	}
}
