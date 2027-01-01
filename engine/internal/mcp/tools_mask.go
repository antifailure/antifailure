package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// Masking is a privacy boundary, and these two tools sit on opposite sides of
// it in two different ways.
//
// The first way is risk. inspect_data_masking reads and writes nothing;
// apply_data_masking overwrites every masked column of every masked table and
// the original is then gone. They are separate tools with separate names for
// that reason alone: a caller must never arrive at the second believing it is
// the first, and a single tool with a mode argument is exactly how that
// happens.
//
// The second way is what may be REPORTED. Everything under masking is about
// values that are real until the moment they are not, so a tool that showed a
// preview of the values it is deciding about would leak precisely the data the
// feature exists to remove, to a model, into a transcript. So none of these
// returns a value. What they return is the SHAPE of the change: which column,
// which transform, whether the value changed at all, how long it was before
// and after, and which detector still recognises something. That is what
// somebody iterating on a rule actually needs, because the failure being
// hunted is a rule that did nothing, and "changed: false" says that without
// showing what it failed to change.

// maskingReaders are the three read only masking questions.
//
// Grouped rather than passed as three arguments because they are one tool's
// dependencies, and because a constructor with three bare function parameters
// is one call site away from having two of them swapped.
type maskingReaders struct {
	// Plan says what masking would do, column by column, from the live schema.
	Plan func(ctx context.Context) (*env.PlanResult, error)
	// Sample transforms a few rows in memory and writes nothing.
	Sample func(ctx context.Context, table string, rows int) ([][]env.PreviewRow, error)
	// Verify reads the data back and reports anything that still looks real.
	Verify func(ctx context.Context) (verify.Report, error)
	// CrossStore compares what every declared store's rules do to the same
	// identifier. It reads catalogs and no rows.
	CrossStore func(ctx context.Context) (*env.CrossStoreResult, error)
}

// maskingApplier rewrites the environment's data. There is one of these and it
// is reached from one tool.
type maskingApplier func(ctx context.Context) (masking.Result, error)

// The bounds on the masking documents. Each list grows with the schema, which
// in a mature application is hundreds of tables and thousands of columns.
const (
	maxMaskedTablesReported  = 40
	maxMaskedColumnsPerTable = 25
	maxUnclassifiedColumns   = 40
	maxMaskingFindings       = 40
	maxSampledRows           = 10
)

// newInspectMaskingTool builds inspect_data_masking.
func newInspectMaskingTool(p *Project, readers maskingReaders) *Tool {
	return &Tool{
		Name:  "inspect_data_masking",
		Title: "Check how personal details are replaced",
		// Read only in the strongest sense available: the plan reads a
		// catalog, the sample transforms rows in memory, and the scan reads a
		// sample back. None of the three writes anything.
		ReadOnly: true,
		Description: "Check how masking replaces personal details, such as names and email " +
			"addresses, with fake values. It changes no data. Set question to one of " +
			"four. plan lists what masking would do to each column, and which columns no " +
			"rule covers. Some of those would be copied unchanged, so look at them first. " +
			"sample masks a few rows in memory to show whether the rules work. verify " +
			"scans the data for anything that still looks real. cross_store checks that " +
			"one person gets the same fake identity in every database you declare. It " +
			"reads table definitions and NO ROWS, so it is safe to use on production. It " +
			"reports INCONCLUSIVE when it cannot read two databases, or when they share " +
			"no identifier. NO VALUE IS EVER RETURNED. You get the column, the rule, " +
			"whether the value changed, its length before and after, and which kind of " +
			"personal data was still found. To see values, a person can run af mask " +
			"preview. Use af golden refresh to make a new copy. Only an unmasked " +
			"branch can use apply_data_masking, which cannot be undone.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id", "question"},
			Properties: map[string]*Schema{
				"project_id": projectIDSchema(),
				"question": {
					Type: "string", MaxLength: 16, MinLength: 4,
					Enum: []string{"plan", "sample", "verify", "cross_store"},
					Description: "Required. plan: what masking would do to every column. It " +
						"works without an app copy. sample: whether the rules change real " +
						"rows. It needs a running app copy. verify: scan the data for " +
						"anything that still looks real. Only this one can show that " +
						"masking did not work. cross_store: whether one person gets the " +
						"same fake identity in every database. It reads table definitions " +
						"and no rows.",
				},
				"table": {
					Type: "string", MaxLength: 128, MinLength: 1,
					Pattern: `[A-Za-z0-9_.$-]+`,
					Description: "Optional, for sample only. The table to sample, with or without its " +
						"schema. Default: the first table being masked. plan lists the tables.",
				},
				"rows": {
					Type: "integer", HasMin: true, Minimum: 1, HasMax: true, Maximum: maxSampledRows,
					Description: "Optional, for sample only. How many rows to try. Default 3. More rows " +
						"show whether a rule works on every row. No values are returned.",
				},
			},
		},
		Handler: func(ctx context.Context, _ *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			switch question, _ := args["question"].(string); question {
			case "plan":
				return maskingPlan(ctx, readers)
			case "sample":
				return maskingSample(ctx, readers, args)
			case "verify":
				return maskingVerification(ctx, readers)
			case "cross_store":
				return maskingCrossStore(ctx, readers)
			default:
				// Unreachable: the enum refuses anything else before a handler
				// runs. Stated rather than left as a silent nil, because a
				// handler that can return nothing is a handler that will one
				// day return nothing.
				return nil, fieldFault(FaultInvalidArgument, "question",
					"This field must be one of: plan, sample, verify, cross_store.")
			}
		},
	}
}

// -----------------------------------------------------------------------
// the plan
// -----------------------------------------------------------------------

type maskingPlanDoc struct {
	Kind    string  `json:"kind"`
	Verdict Verdict `json:"verdict"`
	Summary string  `json:"summary"`
	// Source names the database the schema was read from. A plan is about a
	// schema, and which schema is not obvious when there are two it could
	// have been.
	Source string `json:"schema_read_from,omitempty"`
	// RulesHash identifies the rule set that produced this plan, so a golden
	// records what it was masked with and a changed rule set is visible as a
	// different plan rather than as the same one behaving differently.
	RulesHash string `json:"rules_hash,omitempty"`
	// Runnable is false when the plan has problems. A plan with any is refused
	// rather than partly run, because a half masked table is neither real nor
	// safe and nothing says which rows are which.
	Runnable bool `json:"runnable"`

	Tables []maskedTableDoc `json:"tables"`
	// TablesNotWritten are the tables whose every assigned column is
	// preserved. They get no statement, and they are listed so the review is
	// visible rather than the table simply absent.
	TablesNotWritten []maskedTableDoc `json:"tables_not_written,omitempty"`
	TablesTotal      int              `json:"tables_total"`
	TablesShown      int              `json:"tables_shown"`
	ColumnsTotal     int              `json:"columns_total"`
	RowsEstimate     int64            `json:"rows_estimated"`

	// Unclassified are columns no rule named. They are not a failure on their
	// own; they are the list somebody has to answer.
	Unclassified      []unmaskedColumnDoc `json:"unclassified_columns,omitempty"`
	UnclassifiedTotal int                 `json:"unclassified_total"`
	// CopiedUnchangedTotal is how many of those the default could not empty,
	// so they ship holding exactly what production holds. The other kind is
	// emptied; this kind is the one to answer first.
	CopiedUnchangedTotal int                 `json:"copied_unchanged_total"`
	Problems             []unmaskedColumnDoc `json:"problems,omitempty"`
	ProblemsTotal        int                 `json:"problems_total"`
	// NotReadable are columns that a foreign key fills in a table the login may not read.
	NotReadable  []columnNameDoc `json:"columns_not_readable,omitempty"`
	Metrics      []Metric        `json:"metrics,omitempty"`
	Note         string          `json:"note,omitempty"`
	EvidenceNote string          `json:"evidence_note,omitempty"`
}

type maskedTableDoc struct {
	Table   string            `json:"table"`
	Rows    int64             `json:"rows_estimated"`
	Columns []maskedColumnDoc `json:"columns"`
	Total   int               `json:"columns_total"`
	// Chunked reports whether the rewrite is done in chunks. A table with no
	// primary key is masked in one statement instead, because without a key
	// there is no stable order to page through.
	Chunked bool   `json:"chunked"`
	Skipped string `json:"skipped,omitempty"`
	// Reviewed are the columns a preserve rule covers: decided, reported with
	// the decision, and never written.
	Reviewed []maskedColumnDoc `json:"reviewed_columns,omitempty"`
}

type maskedColumnDoc struct {
	Column    string `json:"column"`
	Type      string `json:"type,omitempty"`
	Transform string `json:"transform"`
	// FromDefault reports that a built in rule decided this, rather than one
	// somebody wrote. Reported separately so it is visible what was decided
	// for you.
	FromDefault bool   `json:"decided_by_a_built_in_rule"`
	Why         string `json:"why,omitempty"`
}

type columnNameDoc struct {
	Table  string `json:"table"`
	Column string `json:"column"`
}

// notReadableNote counts and names nothing: a name comes from the database, and an
// agent reads this text as ours.
func notReadableNote(columns int) string {
	if columns == 0 {
		return ""
	}
	return fmt.Sprintf(" %d %s of tables that this login may not read %s the masked value through a foreign key. "+
		"Nobody could look for rows there that the key leaves out, and those would keep the real value. "+
		"Run masking as a role that can read these tables.",
		columns, plural(columns, "column", "columns"), plural(columns, "gets", "get"))
}

type unmaskedColumnDoc struct {
	Table  string `json:"table"`
	Column string `json:"column"`
	Type   string `json:"type,omitempty"`
	// Because is why this column is on this list: the rule that would have
	// applied and could not, or the fact that no rule named it at all.
	Because string `json:"because,omitempty"`
}

func maskingPlan(ctx context.Context, readers maskingReaders) (any, *Fault) {
	res, err := readers.Plan(ctx)
	if err != nil {
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "The masking plan could not be made, so this says nothing about what " +
				"masking would do. A plan reads the tables of this app copy's database " +
				"when one is up, and of your source database when none is.",
			Retryable: true,
			wrapped:   err,
		}
	}

	plan := res.Plan
	out := &maskingPlanDoc{
		Kind: "masking_plan", Source: safeProse(res.Source, 200),
		RulesHash: neutralize(res.RulesHash, 128), Runnable: plan.Runnable(),
		Tables: []maskedTableDoc{}, TablesTotal: len(plan.Tables),
		ColumnsTotal: plan.Columns(), RowsEstimate: plan.Rows(),
		UnclassifiedTotal: len(plan.Unclassified), ProblemsTotal: len(plan.Problems),
		CopiedUnchangedTotal: len(plan.CopiedUnchanged()),
	}

	for i, tp := range plan.Tables {
		if i >= maxMaskedTablesReported {
			out.Note = fmt.Sprintf(
				"%d tables are masked and the first %d are shown. The counts above cover "+
					"all of them; run af mask plan for the rest.",
				len(plan.Tables), maxMaskedTablesReported)
			break
		}
		table, _ := safeIdentifier(tp.Table.String())
		doc := maskedTableDoc{
			Table: table, Rows: tp.Rows(), Total: len(tp.Columns),
			Chunked: tp.ChunkSize > 0, Skipped: safeProse(tp.Skipped, 200),
			Columns: []maskedColumnDoc{},
		}
		doc.Columns = append(doc.Columns, maskedColumnDocs(tp.Columns)...)
		doc.Reviewed = maskedColumnDocs(tp.Reviewed)
		out.Tables = append(out.Tables, doc)
	}
	out.TablesShown = len(out.Tables)
	for i, name := range plan.NotLooked {
		if i >= maxUnclassifiedColumns {
			break
		}
		at := strings.LastIndex(name, ".")
		table, _ := safeIdentifier(name[:max(at, 0)])
		column, _ := safeIdentifier(name[at+1:])
		out.NotReadable = append(out.NotReadable, columnNameDoc{Table: table, Column: column})
	}
	out.Note = strings.TrimSpace(out.Note + notReadableNote(len(plan.NotLooked)))
	for i, tp := range plan.Unreached {
		if i >= maxMaskedTablesReported {
			break
		}
		table, _ := safeIdentifier(tp.Table.String())
		out.Tables = append(out.Tables, maskedTableDoc{
			Table: table, Total: len(tp.Columns), Columns: maskedColumnDocs(tp.Columns),
			Skipped: "only the rows that no foreign key reaches are written",
		})
	}

	// A table whose every column is preserved gets no statement, and is still
	// reported: that it was reviewed and found safe is the decision somebody made.
	for i, tp := range plan.Unwritten {
		if i >= maxMaskedTablesReported {
			break
		}
		table, _ := safeIdentifier(tp.Table.String())
		out.TablesNotWritten = append(out.TablesNotWritten, maskedTableDoc{
			Table: table, Rows: tp.Rows(), Columns: []maskedColumnDoc{},
			Skipped: "every rule for this table keeps the column as it is, so nothing is " +
				"written",
			Reviewed: maskedColumnDocs(tp.Reviewed),
		})
	}

	out.Unclassified = describeUnmasked(plan.Unclassified, maxUnclassifiedColumns)
	out.Problems = describeUnmasked(plan.Problems, maxUnclassifiedColumns)

	// A plan that will not run is not a masking failure found, it is a plan
	// that cannot be carried out, so it is INCONCLUSIVE rather than FAIL.
	// Unclassified columns are a question rather than a verdict, which is why
	// they do not decide this either.
	if plan.Runnable() {
		out.Verdict = VerdictPass
	} else {
		out.Verdict = VerdictInconclusive
	}

	zero := 0.0
	out.Metrics = []Metric{
		{Name: "columns_masked", Value: float64(plan.Columns()), Unit: "columns"},
		{Name: "tables_masked", Value: float64(len(plan.Tables)), Unit: "tables"},
		{Name: "rows_to_rewrite", Value: float64(plan.Rows()), Unit: "rows"},
		{
			Name: "columns_no_rule_covers", Value: float64(len(plan.Unclassified)),
			Unit: "columns",
		},
		{
			Name: "columns_copied_unchanged_with_no_rule", Value: float64(len(plan.CopiedUnchanged())),
			Unit: "columns",
		},
		{
			Name: "columns_that_cannot_be_masked", Value: float64(len(plan.Problems)),
			Unit: "columns", Threshold: &zero, Breached: len(plan.Problems) > 0,
		},
	}
	out.Summary = maskingPlanSummary(out)
	out.EvidenceNote = "Run af mask plan for the whole plan. Neither shows a value from a " +
		"column."
	return out, nil
}

func describeUnmasked(in []masking.Assignment, limit int) []unmaskedColumnDoc {
	out := make([]unmaskedColumnDoc, 0, limit)
	for i, a := range in {
		if i >= limit {
			break
		}
		table, _ := safeIdentifier(a.Table.String())
		column, _ := safeIdentifier(a.Column.Name)
		because := a.Problem
		if because == "" {
			because = a.Why
		}
		out = append(out, unmaskedColumnDoc{
			Table: table, Column: column, Type: neutralize(a.Column.Type, 64),
			Because: safeProse(because, 200),
		})
	}
	return out
}

func maskingPlanSummary(doc *maskingPlanDoc) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Masking would rewrite %d %s across %d %s, about %d %s in total. ",
		doc.ColumnsTotal, plural(doc.ColumnsTotal, "column", "columns"),
		doc.TablesTotal, plural(doc.TablesTotal, "table", "tables"),
		doc.RowsEstimate, plural(int(min64(doc.RowsEstimate, 2)), "row", "rows"))

	if doc.UnclassifiedTotal > 0 {
		// Two outcomes, said apart. This used to say every unclassified
		// column was emptied by the fail closed default, and on this
		// repository 145 of them were not. What is still copied holds no text:
		// a list of numbers, or a shape on a map.
		emptied := doc.UnclassifiedTotal - doc.CopiedUnchangedTotal
		fmt.Fprintf(&b,
			"%d %s covered by no rule. Nobody decided about them, so the default replaces or "+
				"empties %d. %d would be copied unchanged, because the default has no "+
				"replacement for %s. Those hold exactly what production holds, so write "+
				"rules for them first. ",
			doc.UnclassifiedTotal,
			plural(doc.UnclassifiedTotal, "column is", "columns are"),
			emptied, doc.CopiedUnchangedTotal,
			plural(doc.CopiedUnchangedTotal, "it", "them"))
	}
	if !doc.Runnable {
		fmt.Fprintf(&b,
			"This plan will NOT run, because the rules for %d %s cannot work. The whole plan "+
				"is refused, because a table that is only partly masked is not safe. ", doc.ProblemsTotal,
			plural(doc.ProblemsTotal, "column", "columns"))
	}
	fmt.Fprintf(&b, "The list of tables and columns was read from %s. No value from a column "+
		"is shown here.",
		orUnnamedSource(doc.Source))
	return b.String()
}

func orUnnamedSource(s string) string {
	if s == "" {
		return "an unnamed database"
	}
	return s
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// -----------------------------------------------------------------------
// the sample
// -----------------------------------------------------------------------

type maskingSampleDoc struct {
	Kind    string  `json:"kind"`
	Verdict Verdict `json:"verdict"`
	Summary string  `json:"summary"`
	Table   string  `json:"table,omitempty"`
	Rows    int     `json:"rows_sampled"`
	// ValuesWithheld is always true and is stated rather than implied, so that
	// a caller looking for the before and after values learns why they are not
	// here instead of concluding the transform produced nothing.
	ValuesWithheld bool            `json:"values_withheld"`
	Columns        []sampledColumn `json:"columns"`
	Metrics        []Metric        `json:"metrics,omitempty"`
	EvidenceNote   string          `json:"evidence_note,omitempty"`
}

// sampledColumn is one column across the sampled rows, as shape only.
//
// Unchanged is the field this whole tool exists to produce. A rule that names
// a column and then leaves its value exactly as it was is the failure somebody
// is hunting while they iterate, and it is invisible in a plan, which says
// what was ASSIGNED rather than what happened.
type sampledColumn struct {
	Column string `json:"column"`
	// Changed and Unchanged count the sampled rows in which the value did and
	// did not differ after the transform.
	Changed   int `json:"rows_changed"`
	Unchanged int `json:"rows_unchanged"`
	// EmptiedFromNonEmpty counts rows where a value that was there became
	// empty, which is what a transform failing on a type looks like.
	EmptiedFromNonEmpty int `json:"rows_emptied"`
	// WereEmptyAlready counts rows where there was nothing to mask, so an
	// unchanged value there is not evidence of anything.
	WereEmptyAlready int `json:"rows_already_empty"`
	// BeforeBytes and AfterBytes are the total lengths across the sampled
	// rows. A length is shape rather than content, and it is what distinguishes
	// a transform that produced a plausible replacement from one that produced
	// an empty string.
	BeforeBytes int `json:"total_bytes_before"`
	AfterBytes  int `json:"total_bytes_after"`
}

func maskingSample(ctx context.Context, readers maskingReaders, args map[string]any) (any, *Fault) {
	table, _ := args["table"].(string)
	rows := 3
	if raw, present := args["rows"]; present {
		if n, err := toInt(raw); err == nil {
			rows = n
		}
	}

	sampled, err := readers.Sample(ctx, table, rows)
	if err != nil {
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "The rows could not be read, so this says nothing about whether the rules " +
				"work. This question needs a running app copy. Start one with af up, or " +
				"ask the plan question, which needs none.",
			Retryable: true,
			wrapped:   err,
		}
	}

	out := &maskingSampleDoc{
		Kind: "masking_sample", Rows: len(sampled), ValuesWithheld: true,
		Table: neutralize(table, 128), Columns: []sampledColumn{},
	}
	if len(sampled) == 0 {
		// No rows is a real state and not a failure: an empty table, or a
		// plan that masks nothing. It is not evidence that the rules work, so
		// it is INCONCLUSIVE rather than a pass.
		out.Verdict = VerdictInconclusive
		out.Summary = "No rows were read, so this says nothing about whether the rules work. " +
			"The table is empty, or no table has masking rules. Ask the plan question to " +
			"see which."
		return out, nil
	}

	// Accumulated per column across the rows, in the order the first row
	// presented them, so the output is stable between calls on one schema.
	order := make([]string, 0, 16)
	byColumn := map[string]*sampledColumn{}
	for _, row := range sampled {
		for _, cell := range row {
			name, _ := safeIdentifier(cell.Column)
			col, seen := byColumn[name]
			if !seen {
				col = &sampledColumn{Column: name}
				byColumn[name] = col
				order = append(order, name)
			}
			// The lengths and the comparison, never the values. Nothing below
			// this line writes cell.Before or cell.After anywhere.
			col.BeforeBytes += len(cell.Before)
			col.AfterBytes += len(cell.After)
			switch {
			case cell.Before == "":
				col.WereEmptyAlready++
			case cell.After == cell.Before:
				col.Unchanged++
			case cell.After == "":
				col.EmptiedFromNonEmpty++
				col.Changed++
			default:
				col.Changed++
			}
		}
	}
	for _, name := range order {
		out.Columns = append(out.Columns, *byColumn[name])
	}

	var unchanged, emptied int
	for _, c := range out.Columns {
		if c.Unchanged > 0 {
			unchanged++
		}
		if c.EmptiedFromNonEmpty > 0 {
			emptied++
		}
	}
	zero := 0.0
	out.Metrics = []Metric{
		{
			Name: "columns_a_rule_did_not_change", Value: float64(unchanged), Unit: "columns",
			Threshold: &zero, Breached: unchanged > 0,
		},
		{Name: "columns_emptied", Value: float64(emptied), Unit: "columns"},
		{Name: "columns_sampled", Value: float64(len(out.Columns)), Unit: "columns"},
		{Name: "rows_sampled", Value: float64(len(sampled)), Unit: "rows"},
	}

	// A column a rule named and did not change is the failure this question
	// exists to find, so it decides the verdict. Nothing here is a claim about
	// the whole table: it is a claim about the rows sampled, which the summary
	// says.
	if unchanged > 0 {
		out.Verdict = VerdictFail
	} else {
		out.Verdict = VerdictPass
	}
	out.Summary = maskingSampleSummary(out, unchanged, emptied)
	out.EvidenceNote = "Run af mask preview to see the values. This result leaves them out, " +
		"because they are real until masking runs."
	return out, nil
}

func maskingSampleSummary(doc *maskingSampleDoc, unchanged, emptied int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Masked %d %s of %d %s in memory and wrote nothing. ",
		len(doc.Columns), plural(len(doc.Columns), "column", "columns"),
		doc.Rows, plural(doc.Rows, "row", "rows"))

	switch {
	case unchanged > 0:
		fmt.Fprintf(&b,
			"%d %s the same value after masking as before. So the rule for it did nothing, "+
				"and real data would stay in the copy. ", unchanged,
			plural(unchanged, "column kept", "columns kept"))
	default:
		b.WriteString("Every column changed in these rows, so the rules work on them. ")
	}
	if emptied > 0 {
		fmt.Fprintf(&b,
			"%d %s emptied a value that was there. Either the rule asks for that, or the rule "+
				"does not work on the column's type. ",
			emptied, plural(emptied, "column", "columns"))
	}
	b.WriteString("This covers the rows that were read and not the whole table. No value is " +
		"shown, before or after. The value before is real data, and the value after can " +
		"be the same when a rule did nothing.")
	return b.String()
}

// -----------------------------------------------------------------------
// the verification
// -----------------------------------------------------------------------

type maskingVerifyDoc struct {
	Kind    string  `json:"kind"`
	Verdict Verdict `json:"verdict"`
	Summary string  `json:"summary"`
	// Clean is the package's own answer, and a skipped column makes it false.
	// A column nobody could read is not a column that passed.
	Clean       bool  `json:"clean"`
	Tables      int   `json:"tables_scanned"`
	Columns     int   `json:"columns_scanned"`
	RowsSampled int64 `json:"rows_sampled"`
	// SampleSize is the per column limit, recorded so a reader knows exactly
	// what clean covered.
	SampleSize int `json:"sample_size_per_column"`

	Findings      []maskingFindingDoc `json:"findings"`
	FindingsTotal int                 `json:"findings_total"`
	// Skipped names columns that could not be read. They are reported apart
	// from findings because they are a different fact: a finding is a column
	// the scan read and disliked, a skip is one it never saw.
	Skipped      []string `json:"skipped,omitempty"`
	SkippedTotal int      `json:"skipped_total"`
	// Unread names columns the scanner could not read as text, by type. A
	// column the scan never opened is not one it can say clean about, and
	// until this list existed the result did not say which those were.
	Unread      []string `json:"unread,omitempty"`
	UnreadTotal int      `json:"unread_total"`
	// Unruled names the columns masking copied unchanged because no rule
	// covered them. They hold exactly what production holds.
	Unruled      []string `json:"unruled,omitempty"`
	UnruledTotal int      `json:"unruled_total"`
	// Definitions names the parts of the schema that hold what looks like real
	// data, and NotLookedAt the places the scan did not look at.
	Definitions []string `json:"definitions_with_real_looking_data,omitempty"`
	NotLookedAt []string `json:"not_looked_at,omitempty"`
	// Kept names the columns that hold real values and are not plainly harmless, with
	// counts.
	Kept    []string `json:"kept,omitempty"`
	Metrics []Metric `json:"metrics,omitempty"`
	// ExamplesWithheld is always true. The scanner no longer keeps any part of
	// a value it recognised (it keeps the kind of pattern, as a sentence), and
	// this result carries neither, so nothing here could be one.
	ExamplesWithheld bool   `json:"examples_withheld"`
	EvidenceNote     string `json:"evidence_note,omitempty"`
}

type maskingFindingDoc struct {
	Table  string `json:"table"`
	Column string `json:"column"`
	// Detector is what recognised the value, such as an email address or a
	// credit card number.
	Detector string `json:"detector"`
	// Rows is how many of the sampled rows matched.
	Rows int `json:"rows_matched"`
	// Keep is for the person to decide on, and not for the agent.
	Keep string `json:"first_rule_if_the_person_wants_to_keep_it,omitempty"`
}

func maskingVerification(ctx context.Context, readers maskingReaders) (any, *Fault) {
	rep, err := readers.Verify(ctx)
	if err != nil {
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "The data could not be read back, so nothing here says whether masking " +
				"worked. That is not a clean result, because the scan looked at nothing. " +
				"It needs a running app copy.",
			Retryable: true,
			wrapped:   err,
		}
	}

	out := &maskingVerifyDoc{
		Kind: "masking_verification", Clean: rep.Clean(),
		Tables: rep.Tables, Columns: rep.Columns, RowsSampled: rep.RowsSampled,
		SampleSize: rep.SampleSize, Findings: []maskingFindingDoc{},
		FindingsTotal: len(rep.Findings), SkippedTotal: len(rep.Skipped),
		UnreadTotal: len(rep.Unread), UnruledTotal: len(rep.Unruled),
		ExamplesWithheld: true,
	}
	for i, k := range rep.Kept {
		if i >= maxMaskingFindings {
			break
		}
		k.Schema, _ = safeIdentifier(k.Schema)
		k.Table, _ = safeIdentifier(k.Table)
		k.Column, _ = safeIdentifier(k.Column)
		out.Kept = append(out.Kept, safeProse(k.String(), 900))
	}
	for i, u := range rep.Unread {
		if i >= maxMaskingFindings {
			break
		}
		out.Unread = append(out.Unread, safeProse(u.String(), 300))
	}
	for i, d := range rep.Definitions {
		if i >= maxMaskingFindings {
			break
		}
		out.Definitions = append(out.Definitions, safeProse(d, 300))
	}
	for i, n := range rep.NotLooked {
		if i >= maxMaskingFindings {
			break
		}
		out.NotLookedAt = append(out.NotLookedAt, safeProse(n, 300))
	}
	for i, u := range rep.Unruled {
		if i >= maxMaskingFindings {
			break
		}
		name, _ := safeIdentifier(u)
		out.Unruled = append(out.Unruled, name)
	}
	for i, f := range rep.Findings {
		if i >= maxMaskingFindings {
			break
		}
		table, _ := safeIdentifier(f.Schema + "." + f.Table)
		column, named := safeIdentifier(f.Column)
		if table == withheldName || !named {
			f.Keep = ""
		}
		out.Findings = append(out.Findings, maskingFindingDoc{
			Table: table, Column: column,
			Detector: neutralize(f.Detector, 64), Rows: f.Rows, Keep: f.Keep,
			// f.Example is deliberately not carried. It is a fixed sentence
			// naming the kind of pattern that matched; the table, column,
			// detector and count already say that.
		})
	}
	for i, s := range rep.Skipped {
		if i >= maxMaskingFindings {
			break
		}
		out.Skipped = append(out.Skipped, safeProse(s, 300))
	}

	zero := 0.0
	out.Metrics = []Metric{
		{
			Name: "columns_that_still_look_real", Value: float64(len(rep.Findings)),
			Unit: "columns", Threshold: &zero, Breached: len(rep.Findings) > 0,
		},
		{
			Name: "columns_that_could_not_be_read", Value: float64(len(rep.Skipped)),
			Unit: "columns", Threshold: &zero, Breached: len(rep.Skipped) > 0,
		},
		{Name: "columns_not_readable_by_the_scanner", Value: float64(len(rep.Unread)), Unit: "columns"},
		{Name: "columns_copied_unchanged_with_no_rule", Value: float64(len(rep.Unruled)), Unit: "columns"},
		{Name: "columns_scanned", Value: float64(rep.Columns), Unit: "columns"},
		{Name: "rows_sampled", Value: float64(rep.RowsSampled), Unit: "rows"},
	}

	// A finding is a fact about the data and outranks a skip, which is a gap
	// in what could be seen. A skip on its own is INCONCLUSIVE rather than a
	// pass, which is the strict direction and the one this package's own Clean
	// takes: a scan that cannot read a column is a scan whose answer is that
	// it does not know.
	switch {
	case len(rep.Findings) > 0:
		out.Verdict = VerdictFail
	case len(rep.Skipped) > 0:
		out.Verdict = VerdictInconclusive
	default:
		out.Verdict = VerdictPass
	}
	out.Summary = maskingVerifySummary(rep, out)
	out.EvidenceNote = "Run af mask verify for the same scan with what each finding looked " +
		"like. This result only has the name of the check that found it."
	return out, nil
}

func maskingVerifySummary(rep verify.Report, doc *maskingVerifyDoc) string {
	var b strings.Builder
	empty := rep.NothingToScan()
	if empty != "" {
		b.WriteString(empty + " ")
	} else {
		fmt.Fprintf(&b, "Read up to %d rows of each of %d %s across %d %s, %d rows in all. ",
			rep.SampleSize, rep.Columns, plural(rep.Columns, "column", "columns"),
			rep.Tables, plural(rep.Tables, "table", "tables"), rep.RowsSampled)
	}

	if len(rep.Findings) > 0 {
		var where []string
		for i, f := range doc.Findings {
			if i >= 5 {
				break
			}
			where = append(where, f.Column+" holds "+f.Detector)
		}
		fmt.Fprintf(&b, "%d %s still look real: %s. ",
			len(rep.Findings), plural(len(rep.Findings), "column", "columns"),
			strings.Join(where, ", "))
	}
	if len(rep.Skipped) > 0 {
		fmt.Fprintf(&b,
			"%d %s not read at all, so %s neither passed nor failed. A column that nobody "+
				"could read did not pass, so this is not clean. ",
			len(rep.Skipped), plural(len(rep.Skipped), "column was", "columns were"),
			plural(len(rep.Skipped), "it", "they"))
	}
	if rep.Clean() && empty == "" {
		b.WriteString("In the rows that were read, nothing still looks real, and every column " +
			"could be read. ")
	}
	if len(rep.Unread) > 0 {
		fmt.Fprintf(&b, "%d %s of a type that the scan cannot read, because of %s type, so "+
			"clean says nothing about %s. ",
			len(rep.Unread), plural(len(rep.Unread), "column is", "columns are"),
			plural(len(rep.Unread), "its", "their"), plural(len(rep.Unread), "it", "them"))
	}
	fmt.Fprintf(&b, "%d %s copied unchanged with no masking rule. ",
		len(rep.Unruled), plural(len(rep.Unruled), "column was", "columns were"))
	b.WriteString("No value or part of one is shown here. The scan only keeps the kind of " +
		"data it found.")
	return b.String()
}

// -----------------------------------------------------------------------
// the apply
// -----------------------------------------------------------------------

// applyAcknowledgement is the sentence a caller has to send to run the apply.
//
// One value in an enum, which makes it a deliberate act rather than a default.
// A model that reaches this tool while meaning to preview cannot satisfy it by
// accident: the field is required, its only accepted value says out loud what
// is about to happen, and the schema refuses everything else. That is cheaper
// and harder to get past than any wording in a description, which a caller may
// never read.
const applyAcknowledgement = "yes, overwrite this environment's data irreversibly"

// newApplyMaskingTool builds apply_data_masking.
func newApplyMaskingTool(p *Project, eng *Engine, apply maskingApplier) *Tool {
	return &Tool{
		Name:  "apply_data_masking",
		Title: "Replace personal details for good",
		// Emphatically not read only. It rewrites every masked column of every
		// masked table in place.
		ReadOnly:    false,
		Destructive: true,
		Description: "IRREVERSIBLE. This OVERWRITES personal details in this app copy's " +
			"database with fake values (masking), and the original values are gone. It " +
			"changes the app copy and never production. Anyone working in this app copy " +
			"loses its current data. THIS IS NOT A PREVIEW. To see what masking would do, " +
			"call inspect_data_masking first, which changes nothing. A branch made from a masked copy is refused. " +
			"Use af mask plan and af mask preview to try rules, then af golden refresh to use them. If the plan has " +
			"unresolved problems, this call is refused and nothing is written. It " +
			"rewrites every masked table, so it can take minutes and returns a run_id at " +
			"once. Poll it with get_rehearsal_run. It returns counts only and never a " +
			"value.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id", "acknowledge_irreversible"},
			Properties: map[string]*Schema{
				"project_id":      projectIDSchema(),
				"idempotency_key": idempotencyKeySchema(),
				"acknowledge_irreversible": {
					Type: "string", MaxLength: 64, MinLength: 8,
					Enum: []string{applyAcknowledgement},
					Description: "Required, and there is exactly one accepted value: " +
						`"` + applyAcknowledgement + "\". It exists so that this tool cannot " +
						"be reached by accident by a caller that meant to preview. " +
						"Send it only when you are sure that nobody needs this app " +
						"copy's current data.",
				},
			},
		},
		Handler: func(_ context.Context, call *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			// Checked again here rather than left to the schema alone. The
			// schema does enforce it, and a required irreversible action is
			// the wrong place to depend on exactly one mechanism.
			if ack, _ := args["acknowledge_irreversible"].(string); ack != applyAcknowledgement {
				return nil, fieldFault(FaultInvalidArgument, "acknowledge_irreversible",
					"This field must be exactly %q. Nothing was changed.", applyAcknowledgement)
			}
			return eng.Submit(call, "apply_data_masking", args,
				func(ctx context.Context, runID string) (string, *ResultBody, *Fault) {
					return runMaskApply(ctx, eng, apply, runID)
				})
		},
	}
}

type maskApplyDoc struct {
	Tables int   `json:"tables_rewritten"`
	Rows   int64 `json:"rows_rewritten"`
	// Resumed reports that the run picked up from a checkpoint left by an
	// earlier attempt, so these counts are this attempt's and not the total.
	Resumed    bool  `json:"resumed_from_a_checkpoint"`
	DurationMS int64 `json:"duration_ms"`
	// Irreversible is stated in the result as well as in the description,
	// because a result is what gets read back later.
	Irreversible bool `json:"irreversible"`
}

func runMaskApply(
	ctx context.Context, eng *Engine, apply maskingApplier, runID string,
) (string, *ResultBody, *Fault) {
	if eng.Cancelled(ctx, runID) {
		return "", nil, faultf(FaultRunNotCancellable, "This run was cancelled before it started.")
	}
	eng.Phase(ctx, runID, "replacing this app copy's data as the plan says")

	res, err := apply(ctx)
	if errors.Is(err, env.ErrAlreadyMasked) {
		return "", nil, &Fault{Code: FaultSafetyUnavailable, Detail: env.ErrAlreadyMasked.Error(), wrapped: err}
	}
	if err != nil {
		// The executor commits chunks independently. A returned error can follow
		// committed writes, so never promise that the branch is unchanged.
		detail := ""
		if res.Refused {
			detail = "The masking plan was refused before any data was changed. Ask " +
				"inspect_data_masking the plan question to see which rules cannot work."
		} else if res.Rows > 0 || res.Tables > 0 {
			detail = fmt.Sprintf("Masking stopped after %d saved rows and %d finished tables. ", res.Rows, res.Tables)
			detail += "The app copy's database is only partly masked. Ask " +
				"inspect_data_masking the verify question before you use it or try again."
		} else {
			detail = "Masking did not finish. It reported no saved rows, but it may have " +
				"stopped in the middle of writing. Ask inspect_data_masking the verify " +
				"question before you use this database."
		}
		return "", nil, &Fault{
			Code:      FaultSafetyUnavailable,
			Detail:    detail,
			Retryable: res.Refused,
			wrapped:   err,
		}
	}

	body := &ResultBody{
		Metrics: []Metric{
			{Name: "tables_rewritten", Value: float64(res.Tables), Unit: "tables"},
			{Name: "rows_rewritten", Value: float64(res.Rows), Unit: "rows"},
			{Name: "duration_ms", Value: float64(res.Duration.Milliseconds()), Unit: "ms"},
		},
		Evidence: []Evidence{{
			URI: "af://mask/verify", Kind: "next_step",
			Note: "Nothing has checked yet whether the masking worked. Ask " +
				"inspect_data_masking the verify question now. It scans the data and " +
				"reports anything that still looks real.",
		}},
		Detail: &maskApplyDoc{
			Tables: res.Tables, Rows: res.Rows, Resumed: res.Resumed,
			DurationMS: res.Duration.Milliseconds(), Irreversible: true,
		},
		Findings: boundFindings(nil),
	}
	body.Summary = fmt.Sprintf(
		"Replaced data in %d %s across %d %s in %dms. This cannot be undone and the values "+
			"from before are gone. It does NOT prove that the data is safe now. Ask "+
			"inspect_data_masking the verify question, which scans the data for anything "+
			"that still looks real.%s",
		res.Rows, plural(int(min64(res.Rows, 2)), "row", "rows"),
		res.Tables, plural(res.Tables, "table", "tables"),
		res.Duration.Milliseconds(), resumedNote(res.Resumed)+notReadableNote(len(res.NotLooked)))
	return report.VerdictPass, body, nil
}

func resumedNote(resumed bool) string {
	if !resumed {
		return ""
	}
	return " This run went on where an earlier one stopped, so these counts cover this run " +
		"and not the whole table."
}

// maskingReaders builds the three read only masking questions.
//
// An orchestrator per call rather than one held open, for the reason the
// factory's own comment gives: it holds no connection until something asks it
// to, and the branch can change under a long lived server.
func (f *orchestratorFactory) maskingReaders() maskingReaders {
	return maskingReaders{
		Plan: func(ctx context.Context) (*env.PlanResult, error) {
			o, err := f.build()
			if err != nil {
				return nil, err
			}
			return o.MaskPlan(ctx)
		},
		Sample: func(ctx context.Context, table string, rows int) ([][]env.PreviewRow, error) {
			o, err := f.build()
			if err != nil {
				return nil, err
			}
			return o.MaskPreview(ctx, table, rows)
		},
		Verify: func(ctx context.Context) (verify.Report, error) {
			o, err := f.build()
			if err != nil {
				return verify.Report{}, err
			}
			return o.MaskVerify(ctx)
		},
		CrossStore: func(ctx context.Context) (*env.CrossStoreResult, error) {
			o, err := f.build()
			if err != nil {
				return nil, err
			}
			return o.CrossStoreCheck(ctx)
		},
	}
}

// maskApply rewrites the environment's data.
//
// The one write in this whole domain, reached from one tool, which requires an
// acknowledgement the schema will not let a caller omit.
func (f *orchestratorFactory) maskApply(ctx context.Context) (masking.Result, error) {
	o, err := f.build()
	if err != nil {
		return masking.Result{}, err
	}
	return o.MaskApply(ctx)
}

// -----------------------------------------------------------------------
// the cross store check
// -----------------------------------------------------------------------

// maxCrossStoreMismatches bounds the list of pairs that disagreed. A schema
// with one bad link usually has one bad link in many tables, and the first
// several name the fix.
const maxCrossStoreMismatches = 25

type maskingCrossStoreDoc struct {
	Kind    string  `json:"kind"`
	Verdict Verdict `json:"verdict"`
	Summary string  `json:"summary"`

	// Stores are the stores whose catalogs were read, and Unread are the ones
	// that were declared and could not be. NoSource are the ones that name no
	// source_url_env, so nothing could read them at all.
	Stores   []string `json:"stores_read"`
	Unread   []string `json:"stores_unread,omitempty"`
	NoSource []string `json:"stores_without_source_url_env,omitempty"`

	// Checked and Identical are the denominator and the numerator, and
	// Percent is absent rather than zero when nothing was compared: zero
	// percent and no comparison are different facts.
	Checked   int      `json:"join_keys_checked"`
	Identical int      `json:"join_keys_identical"`
	Percent   *float64 `json:"percent"`

	// Mismatches name the pairs that did not agree, with the reason for each.
	Mismatches      []crossStoreMismatchDoc `json:"mismatches,omitempty"`
	MismatchesTotal int                     `json:"mismatches_total"`

	// RowsRead is always zero, and it is a field rather than a sentence so
	// that a caller deciding whether this is safe to run against production
	// can read the answer rather than trust the description.
	RowsRead int `json:"rows_read"`
	// Tables and Columns are how much schema was read, and SkippedTables
	// names the tables a reader deliberately did not return. A number over
	// the tables a reader felt like returning is a true answer to a smaller
	// question.
	Tables        int      `json:"tables_read"`
	Columns       int      `json:"columns_read"`
	SkippedTables []string `json:"tables_not_compared,omitempty"`
}

type crossStoreMismatchDoc struct {
	Key    string `json:"key"`
	A      string `json:"a"`
	B      string `json:"b"`
	Reason string `json:"reason"`
}

// maskingCrossStore answers whether one identity masks to one person in every
// store.
//
// The verdict has three values and the middle one is why this tool is worth
// having. PASS is every candidate join key verified identical. FAIL is a pair
// that disagreed, which means one identity became two people and every join
// across the two stores now returns the wrong one. INCONCLUSIVE is fewer than
// two stores read, or two stores that share no identifier: nothing was
// compared, and reporting that as a pass is the exact defect this whole
// surface was added to remove.
func maskingCrossStore(ctx context.Context, readers maskingReaders) (any, *Fault) {
	if readers.CrossStore == nil {
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "This server was built without this check, so nothing compared the " +
				"databases. That does not mean that they agree.",
		}
	}
	res, err := readers.CrossStore(ctx)
	if err != nil {
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "The databases could not be compared, so this says nothing about whether " +
				"one person gets the same fake identity in all of them. The check reads " +
				"the table definitions of each database, at the address in the variable " +
				"that its source_url_env names.",
			Retryable: true,
			wrapped:   err,
		}
	}

	r := res.Report
	out := &maskingCrossStoreDoc{
		Kind: "masking_cross_store", Summary: strings.TrimSpace(oneLineOf(r.Summary())),
		Stores: r.Read, NoSource: res.WithoutSource,
		Checked: r.Cross.Checked, Identical: r.Cross.Identical,
		RowsRead: 0, Tables: r.Tables, Columns: r.Columns,
		SkippedTables: r.SkippedTables,
	}
	for _, u := range r.Unread {
		out.Unread = append(out.Unread, u.Store+" ("+u.Engine+"): "+u.Why)
	}
	mismatches := r.Cross.Mismatches()
	out.MismatchesTotal = len(mismatches)
	for i, p := range mismatches {
		if i >= maxCrossStoreMismatches {
			break
		}
		out.Mismatches = append(out.Mismatches, crossStoreMismatchDoc{
			Key: p.Key, A: p.A.String(), B: p.B.String(), Reason: p.Reason,
		})
	}

	switch {
	case len(r.Read) < 2 || r.Cross.Checked == 0:
		out.Verdict = VerdictInconclusive
	case r.Cross.Identical == r.Cross.Checked:
		out.Verdict = VerdictPass
		pct := r.Cross.Percent()
		out.Percent = &pct
	default:
		out.Verdict = VerdictFail
		pct := r.Cross.Percent()
		out.Percent = &pct
	}
	return out, nil
}

// oneLineOf takes the verdict line out of a multi line summary.
func oneLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// maskedColumnDocs describes a table's columns for the plan document, up to the
// per table limit.
func maskedColumnDocs(assignments []masking.Assignment) []maskedColumnDoc {
	out := []maskedColumnDoc{}
	for j, a := range assignments {
		if j >= maxMaskedColumnsPerTable {
			break
		}
		column, _ := safeIdentifier(a.Column.Name)
		out = append(out, maskedColumnDoc{
			Column: column, Type: neutralize(a.Column.Type, 64),
			Transform: neutralize(a.Transform, 64), FromDefault: a.FromDefault,
			Why: safeProse(a.Why, 200),
		})
	}
	return out
}
