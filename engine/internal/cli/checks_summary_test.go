package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
)

// The count line reads each number with its noun, singular for one. Before the
// plural helper it said "1 checks passed", which a reader of a green run saw.
func TestPrintChecksSummary_ReadsSingularAndPlural(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		results []check.Result
		want    string
	}{
		{name: "one of each word is singular",
			results: []check.Result{
				{Name: "a", Verdict: check.VerdictPass},
				{Name: "b", Verdict: check.VerdictFail},
				{Name: "c", Verdict: check.VerdictBlocked},
			},
			want: "1 check passed, 1 check failed, 1 check blocked"},
		{name: "several are plural",
			results: []check.Result{
				{Name: "a", Verdict: check.VerdictPass},
				{Name: "b", Verdict: check.VerdictPass},
				{Name: "c", Verdict: check.VerdictFail},
				{Name: "d", Verdict: check.VerdictFail},
				{Name: "e", Verdict: check.VerdictFail},
			},
			want: "2 checks passed, 3 checks failed, 0 checks blocked"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			e := &Env{Out: NewOutput(&buf, &buf)}
			printChecksSummary(e, c.results)
			require.Contains(t, buf.String(), c.want+", in ")
		})
	}
}
