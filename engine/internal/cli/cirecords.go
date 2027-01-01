package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/env"
	gates "github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// recordCheck finds records that are lost when the change is started on the database
// of the version before it. The rehearsal cannot see an app that migrates by itself,
// or a database that its seed command migrated already.
type recordCheck struct {
	wanted bool
	// schema is that the change touches a migration or a schema file.
	schema bool
	seeded bool
	// counting ends when started is there: what the database of the change held
	// right after its start.
	counting chan struct{}
	started  *insights.Records
	// took is how many seconds the run of this version took.
	took float64
	// leftover is what the copy of this check left behind.
	leftover []env.Leftover
}

// newRecordCheck begins to count beside what comes next, which only reads.
func newRecordCheck(
	ctx context.Context, o copyTarget, opts env.ChangeOptions, wantsBase bool, m *schema.Manifest, gate report.Policy,
) *recordCheck {
	c := &recordCheck{wanted: wantsBase && o.CountsRecords() && gate.MigrationFailed != report.LevelIgnore}
	if !c.wanted {
		return c
	}
	c.seeded = m.Database != nil && m.Database.Seed != ""
	if p, err := o.Change(ctx, opts); err == nil {
		for _, f := range p.Facts {
			c.schema = c.schema || f.Surface == change.SurfaceSchema
		}
	}
	c.counting = make(chan struct{})
	go func() {
		defer close(c.counting)
		c.started = o.CountRecords(ctx, c.schema)
	}()
	return c
}

// counted returns when the records are counted, before anything uses the app.
func (c *recordCheck) counted() {
	if c != nil && c.counting != nil {
		<-c.counting
	}
}

func (c *recordCheck) findings(
	ctx context.Context, o copyTarget, run *report.Run, gate report.Policy, held *heldBaseline, ttl time.Duration,
	rehearsed []report.Finding, clean func(string) string,
) []report.Finding {
	if errors.Is(held.err, env.ErrBaselineSameCommit) {
		return nil
	}
	compared := run.Migration != nil && run.Migration.RecordsCompared
	base := held.tried
	counted := c.started != nil && held.twin != nil && held.twin.Records != nil
	same := counted && c.started.Same(held.twin.Records)
	moved := c.schema || counted && !same
	note := func(notes ...string) {
		if run.Migration == nil {
			run.Migration = &report.Migration{Pending: -1}
		}
		for _, n := range notes {
			if !slices.Contains(run.Migration.RecordNotes, n) {
				run.Migration.RecordNotes = append(run.Migration.RecordNotes, n)
			}
		}
	}
	if same {
		if left := held.twin.Records.Moving(); len(left) > 0 {
			note("Not checked: lost records in " + strings.Join(left, ", ") + ", because the version before this change goes on changing them by itself.")
		}
	}
	// A seed that migrates leaves nothing for the rehearsal, and the two alike.
	if compared && same && !c.seeded {
		return nil
	}
	why := ""
	switch {
	case base == nil && held.skipped != "":
		why = held.skipped
	case base == nil || held.err != nil && (!c.schema || base.Rev == ""):
		why = "the version before this change could not be measured (" + env.ShortCause(held.err) + ")"
	case base.RecordSettings != "":
		why = base.RecordSettings
	case !counted && !moved:
		why = "the records in the database could not be counted"
	case moved && !timeFor(ctx, c.took):
		why = "less time was left than this version took"
	case moved:
		got, err := o.CompareStartRecords(ctx, base.Rev, run.Golden, ttl)
		c.leftover = got.Leftover
		if err == nil {
			if len(base.Published) > 0 {
				note("Not checked: what " + strings.Join(base.Published, ", ") + " does to the records, because both versions ran the same published image of it.")
			}
			// An app that runs has a transaction open now and then. That is no fault of the
			// change, so it is no finding, but the question stays open.
			unread := got.Rehearsal.RecordsUnread
			got.Rehearsal.RecordsUnread = nil
			if len(unread) > 0 {
				run.Unfinished = append(run.Unfinished, report.Unfinished{
					Check:  "Some records before and after this change were not compared",
					Reason: clean(strings.ReplaceAll(strings.Join(unread, " "), "Not checked: ", ""))})
			}
			findings, _ := migrationFindings(insights.Full{Rehearsal: &got.Rehearsal}, gate)
			note(slices.DeleteFunc(got.Rehearsal.RecordNotes, func(n string) bool { return slices.Contains(unread, n) })...)
			if n := got.Rehearsal.RecordsCompared; len(findings) == 0 && n > 0 {
				note("This change was started on the database of the version before it. No lost record was found in " +
					plural(n, "table", "tables") + ".")
			}
			return slices.DeleteFunc(findings, func(f report.Finding) bool {
				return alreadySaid(rehearsed, f)
			})
		}
		why = env.ShortCause(err)
	}
	switch {
	case why == "":
	case moved && !compared:
		run.Unfinished = append(run.Unfinished, report.Unfinished{
			Check: "The records before and after this change were not compared", Reason: clean(why)})
	default:
		note("Not compared: the records before and after a start of this change, because " + clean(why) + ".")
	}
	return nil
}

// alreadySaid is that the migration test found the same in that table. A question about
// changed values does not hide a loss. Keep the instructions from startup when the
// rehearsal saw the loss but did not know how to declare it in code.
func alreadySaid(rehearsed []report.Finding, f report.Finding) bool {
	i := slices.IndexFunc(rehearsed, func(r report.Finding) bool {
		return r.Where == f.Where && (r.Rule == gates.RuleRecordLoss || r.Rule == gates.RuleRecordRemoval || r.Rule == gates.RuleRecordRewrite && f.Rule == r.Rule)
	})
	if i < 0 {
		return false
	}
	if r := &rehearsed[i]; r.Rule != gates.RuleRecordRemoval && f.FixLine != "" {
		r.Fix, r.FixLine = f.Fix, f.FixLine
	}
	return true
}
