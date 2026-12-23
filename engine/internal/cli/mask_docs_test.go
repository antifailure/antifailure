package cli

// WHAT THE MASKING PAGES SHOW IS WHAT af mask plan PRINTS.
//
// The transform reference used to show AF-MSK-004 for a check constraint and
// AF-MSK-007 for a unique one. Nothing raises either. The plan refuses both
// cases with a problem line per column and AF-MSK-010, so a person searching
// the docs for what their terminal said found nothing.
//
// Each example below was pasted from a real run of af mask plan against
// Postgres 17. These render the same plan the way the command does and
// compare it to the page line for line, so a change to the wording fails here
// until the page is pasted again.

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

const transformsDocPath = "../../../docs/src/content/docs/reference/transforms.md"

// docExample returns the one fenced block under a heading of a page.
func docExample(t *testing.T, path, heading string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	page := string(raw)
	i := strings.Index(page, "\n"+heading+"\n")
	require.GreaterOrEqual(t, i, 0, "%s has no %q section", path, heading)
	page = page[i+len(heading)+2:]
	if j := strings.Index(page, "\n## "); j >= 0 {
		page = page[:j]
	}
	open := strings.Index(page, "```\n")
	require.GreaterOrEqual(t, open, 0, "the %q section of %s shows no output", heading, path)
	body := page[open+4:]
	end := strings.Index(body, "```")
	require.GreaterOrEqual(t, end, 0, "the %q example in %s is never closed", heading, path)
	return strings.TrimRight(body[:end], "\n") + "\n"
}

// planOutput renders a plan the way af mask plan does, error included, at
// the width a pipe gets, which is how the examples were captured.
func planOutput(t *testing.T, plan masking.Plan) string {
	t.Helper()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}
	e.Out.Error(renderMaskPlan(e, plan, "h", "the source named by AF_SOURCE_DATABASE_URL"))
	return buf.String()
}

// from returns the output from the line that starts a section to the end,
// without the blank line the plan leaves after its last section.
func from(t *testing.T, out, line string) string {
	t.Helper()
	i := strings.Index(out, "\n"+line+"\n")
	require.GreaterOrEqual(t, i, 0, "the plan printed no %q:\n%s", line, out)
	return strings.TrimRight(out[i+1:], "\n") + "\n"
}

func refusedPlan(t *testing.T, table masking.Table, rules []masking.Rule, prober masking.CheckProber) masking.Plan {
	t.Helper()
	set, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	if prober != nil {
		set = set.Probing(prober)
	}
	tables := []masking.Table{table}
	plan := masking.BuildPlan(tables, set.Assign(tables), "h")
	require.Len(t, plan.Problems, 1, "the plan no longer refuses this rule")
	return plan
}

func TestTheMaskingPagesShowWhatAfMaskPlanPrints_Uniqueness(t *testing.T) {
	t.Parallel()
	plan := refusedPlan(t, masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"}, Rows: 2,
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "bigint"},
			{Name: "email", Type: "text", Unique: true},
		},
	}, []masking.Rule{
		{Table: "users", Column: "id", Transform: "preserve", Why: "a surrogate key"},
		{Table: "users", Column: "email", Transform: "name", Why: "deliberately wrong"},
	}, nil)

	require.Equal(t, from(t, planOutput(t, plan), "Problems"),
		docExample(t, transformsDocPath, "## Uniqueness"),
		"the Uniqueness example is not what af mask plan prints for a unique column "+
			"given name. Run it and paste the output from Problems down")
}

// rejectingProber answers the way Postgres did for string_fpe on a status
// column whose CHECK allows three words: every value written is rejected.
type rejectingProber struct{}

func (rejectingProber) Sample(context.Context, masking.Table, masking.ColumnInfo, int) ([]*string, error) {
	// One row, as in the run the example came from. Its value is never
	// printed, so what it holds does not matter here.
	v := "new"
	return []*string{&v}, nil
}

func (rejectingProber) Evaluate(_ context.Context, _ masking.Table, _ masking.ColumnInfo, _ []masking.Check, values []*string, _ bool) (masking.CheckResult, error) {
	return masking.CheckResult{OK: false, Rejected: len(values), Total: len(values)}, nil
}

func (rejectingProber) Admissible(_ context.Context, _ masking.Table, _ masking.ColumnInfo, _ []masking.Check, values []*string) ([]*string, error) {
	return values, nil
}

func TestTheMaskingPagesShowWhatAfMaskPlanPrints_CheckConstraint(t *testing.T) {
	t.Parallel()
	// The constraint exactly as Postgres 17 prints it for
	// CHECK (status IN ('new', 'paid', 'shipped')).
	const expr = "(status = ANY (ARRAY['new'::text, 'paid'::text, 'shipped'::text]))"
	plan := refusedPlan(t, masking.Table{
		Schema: "public", Name: "orders", PrimaryKey: []string{"id"}, Rows: 1,
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "bigint"},
			{Name: "status", Type: "text"},
		},
		Checks: []masking.Check{{
			Name: "orders_status_known", Definition: "CHECK (" + expr + ")",
			Columns: []string{"status"}, Expr: expr,
		}},
	}, []masking.Rule{
		{Table: "orders", Column: "id", Transform: "preserve", Why: "a surrogate key"},
		{Table: "orders", Column: "status", Transform: "string_fpe", Why: "deliberately wrong"},
	}, rejectingProber{})

	require.Equal(t, from(t, planOutput(t, plan), "Problems"),
		docExample(t, transformsDocPath, "## Check constraints"),
		"the Check constraints example is not what af mask plan prints for a rule "+
			"whose output the column's CHECK rejects. Run it and paste the output from "+
			"Problems down")
}
