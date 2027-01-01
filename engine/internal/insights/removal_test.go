package insights_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	afgate "github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	afreport "github.com/antifailure/antifailure/engine/internal/report"
)

func lossReport(r insights.Rehearsal) afreport.Run {
	found, _ := afgate.MigrationFindings(insights.Full{Rehearsal: &r}, afreport.Configure(nil))
	return afreport.Run{Findings: found}
}

func TestCopiedRemovalNamesTheSameTable(t *testing.T) {
	span := regexp.MustCompile("(?m)^`(-- antifailure: [^`\\n]+)`$")
	for _, c := range []struct{ schema, name, label string }{
		{"public", "order_items", "public.order_items"},
		{"public", "Orders", `public."Orders"`},
		{"public", `order "items"`, `public."order ""items"""`},
		{"sales_data", "orders", "sales_data.orders"},
	} {
		t.Run(c.label, func(t *testing.T) {
			base := []*insights.Records{insights.CountedTable(c.schema, c.name, c.label, 5040)}
			now := insights.CountedTable(c.schema, c.name, c.label, 5000)
			run := lossReport(insights.CompareStarts(base, now, nil, nil))
			for surface, body := range map[string]string{"terminal": run.Markdown(), "comment": run.Comment()} {
				t.Run(surface, func(t *testing.T) {
					match := span.FindStringSubmatch(body)
					require.NotNil(t, match, body)
					line := match[1]
					require.Equal(t, "-- antifailure: removes records from "+c.label+" because <reason>", line)
					again := insights.CompareStarts(base, now, nil, []string{strings.Replace(line, "<reason>", "expired", 1)})
					require.Equal(t, insights.RecordRemoval, again.Records[0].Kind)
				})
			}
		})
	}
}

func lost(name, label string) afreport.Run {
	base := []*insights.Records{insights.CountedTable("public", name, label, 5040)}
	return lossReport(insights.CompareStarts(base, insights.CountedTable("public", name, label, 5000), nil, nil))
}

func TestRecordTitleOnlySaysWhatChanged(t *testing.T) {
	require.Equal(t, "public.customers lost 40 records (5040 before, 5000 after).", lost("customers", "public.customers").Findings[0].Title)
}

func TestRecordFixExplainsCodeComments(t *testing.T) {
	require.Contains(t, lost("customers", "public.customers").Comment(), "- Fix: If this is intended, add this line to the migration (in a code file, behind its comment sign).")
}

func TestRemovalCannotBreakOutOfCode(t *testing.T) {
	const name = "x``@somebody<img>"
	const label = "public.\"" + name + "\""
	body := lost(name, label).Comment()
	span := "\n```-- antifailure: removes records from " + label + " because <reason>```\n"
	require.Contains(t, body, span)
	prose := strings.NewReplacer(span, "", " on `public.\"x''@somebody<img>\"`", "").Replace(body)
	require.NotContains(t, prose, "<img>")
	require.NotContains(t, prose, "@somebody")
}

func TestMultilineRemovalPointsToTheDocs(t *testing.T) {
	body := lost("a\nb", "public.\"a\nb\"").Comment()
	require.Contains(t, body, "https://antifailure.dev/docs/concepts/insights#records-before-and-after-the-migration")
	require.NotContains(t, body, "antifailure: removes")
}
