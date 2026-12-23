package verify

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A verification report is attached to pull requests, and the fifth Posthouse
// proof's printed "a********d" for a real value that failed it: the first and
// last character of somebody's data. Nothing derived from a value may appear.
// The scan below reads values that look like a person's address, a card and a
// credential, and every rendering of what it found is searched for them.

type canarySource struct{ values []string }

func (canarySource) Engine() string { return "postgres" }
func (canarySource) Columns(context.Context) ([]Column, error) {
	return []Column{{Schema: "public", Table: "people", Name: "contact", Type: "text", kind: kindText}}, nil
}
func (s canarySource) Sample(_ context.Context, _ Column, _ int, yield func(Row) error) error {
	for _, v := range s.values {
		if err := yield(Row{[]byte(v)}); err != nil {
			return err
		}
	}
	return nil
}

func TestScan_NothingDerivedFromARealValueIsPrinted(t *testing.T) {
	t.Parallel()
	canaries := []string{"zq7canary.person@realcorp-canary.com", "4111111111111111", "zq7ey-canary-key"}
	report, err := ScanSource(context.Background(), canarySource{values: canaries}, Options{})
	require.NoError(t, err)
	require.NotEmpty(t, report.Findings, "the scan found nothing, so this measured no rendering")

	var rendered []string
	for _, f := range report.Findings {
		rendered = append(rendered, f.String(), f.Example)
	}
	// The two clock times are the only text here that is neither the value nor
	// ours, and a time such as 14:47:02.718111161 holds 1111, which is also the
	// end of the card. They are fixed so that only the scan can break this.
	report.StartedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	report.FinishedAt = report.StartedAt
	body, err := json.Marshal(report)
	require.NoError(t, err)
	rendered = append(rendered, string(body))

	for _, out := range rendered {
		for _, forbidden := range []string{"zq7canary", "realcorp-canary", "4111", "1111", "zq7ey", "***"} {
			require.NotContains(t, out, forbidden)
		}
		require.False(t, strings.Contains(out, "for example"), "an example of the value: %s", out)
	}
	var email Finding
	for _, f := range report.Findings {
		if f.Detector == "email" {
			email = f
		}
	}
	require.Equal(t, "looks like an email address", email.Example)
	require.Equal(t, "public.people.contact holds data that looks like an email address (1 of the sampled rows)", email.String())
}

func TestPatternClass_NamesTheClassAndNeverTheValue(t *testing.T) {
	t.Parallel()
	for _, d := range Detectors() {
		got := patternClass(d.Name)
		require.NotEmpty(t, got, d.Name)
		require.NotContains(t, got, "matches the", "every detector has its own sentence: "+d.Name)
	}
	require.Equal(t, "matches the something detector", patternClass("something"))
}

// A text list is read as its text literal, so an address inside one is found
// (public.production_usage.reasons held one, and the verifier caught it on the
// fourth run): the elements are covered by the sample, not only plain columns.
func TestScan_AnAddressInsideATextListIsFound(t *testing.T) {
	t.Parallel()
	src := canarySource{values: []string{`{"quota reached","zq7canary.person@realcorp-canary.com"}`}}
	report, err := ScanSource(context.Background(), src, Options{})
	require.NoError(t, err)
	var detectors []string
	for _, f := range report.Findings {
		detectors = append(detectors, f.Detector)
		require.NotContains(t, f.String(), "zq7canary")
	}
	require.Contains(t, detectors, "email")
}
