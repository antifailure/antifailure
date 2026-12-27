package insights

import (
	"fmt"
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
)

func (r Rehearsal) RecordSummary() string {
	var b strings.Builder
	for _, n := range r.RecordNotes {
		fmt.Fprintln(&b, coverage.Flatten(n))
	}
	for _, c := range r.Records {
		prefix := "Failure"
		if c.Kind == RecordRemoval {
			prefix = "Warning"
		}
		fmt.Fprintf(&b, "%s: %s\n", prefix, coverage.Flatten(c.Detail))
	}
	return b.String()
}

func (r *Rehearsal) compareRecords(old, now *recordSnapshot) {
	note := func(table, kind, detail string) { r.Records = append(r.Records, RecordChange{table, kind, detail}) }
	if old == nil || now == nil {
		r.RecordNotes = append(r.RecordNotes, "Not checked: a database snapshot was unavailable.")
		return
	}
	if len(old.tables) == 0 {
		return
	}
	declared := r.declaredRemovals()
	names := map[string]int{}
	byOID := map[uint32]*recordTable{}
	byLabel := map[string]*recordTable{}
	for _, t := range now.tables {
		byOID[t.oid] = t
		byLabel[t.label] = t
	}
	for _, t := range old.tables {
		names[t.name]++
	}
	for _, b := range old.tables {
		a := byOID[b.oid]
		if a == nil {
			// Rebuilt or swapped for another table under the same name.
			a = byLabel[b.label]
		}
		skip := func(why string) { r.RecordNotes = append(r.RecordNotes, "Not checked: "+b.label+", because "+why+".") }
		loss := func(detail string) {
			bare := declared[removal{table: b.name}]
			// A migration that moves the table names it by its new place.
			moved := a != nil && declared[removal{schema: a.schema, table: a.name}]
			if declared[removal{schema: b.schema, table: b.name}] || moved || bare && names[b.name] == 1 {
				note(b.label, RecordRemoval, strings.TrimSuffix(detail, ".")+" (the migration file says this is intended).")
				return
			}
			if r.External {
				note(b.label, RecordLoss, detail+" If this is intended, set policy.migration_failed to warn for this change.")
				return
			}
			if bare {
				detail += " Several tables have this name. Please write the schema in the comment."
			}
			note(b.label, RecordLoss, detail+" If intentional, add this line to the migration: -- antifailure: removes records from "+b.label+" because <reason>")
		}
		switch {
		case b.partition || a != nil && a.partition:
			skip("it is or was a partition or a partitioned table")
		case b.gap != "":
			skip(b.gap)
		case old.busy || now.busy:
			skip("another session had an open transaction on this copy")
		case a == nil:
			if r.Failed {
				skip("the migration run stopped before it finished")
			} else if b.count > 0 {
				loss(fmt.Sprintf("The migration removed the table %s, which had %s.", b.label, count(int(b.count), "row")))
			}
		case a.gap != "":
			skip(a.gap)
		case a.count < b.count:
			loss(fmt.Sprintf("%s lost %s (%d before, %d after).", b.label, count(int(b.count-a.count), "record"), b.count, a.count))
		case a.oid != b.oid || a.count != b.count:
			continue
		default:
			after := map[int16]*recordColumn{}
			for _, c := range a.columns {
				after[c.number] = c
			}
			for _, c := range b.columns {
				if d := after[c.number]; d != nil && d.filled < c.filled {
					// A migration can build the new name out of a row, so only
					// the old one is printed.
					name := "column " + c.name
					if d.name != c.name {
						name += " (now renamed)"
					}
					loss(fmt.Sprintf("%s of %s has %s.", name, b.label, count(int(c.filled-d.filled), "fewer filled value")))
				}
			}
		}
	}
}
