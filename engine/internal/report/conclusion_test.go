package report

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConclude_GapsAccepted(t *testing.T) {
	t.Parallel()
	pass, blocked := Check{Name: "unit", Verdict: VerdictPass}, Check{Name: "types", Verdict: VerdictBlocked}
	counted := Finding{Rule: "unevaluated", Level: LevelWarn}
	for name, c := range map[string]struct {
		run   Run
		level Level
		want  bool
	}{
		"a blocked check, warn":          {Run{Checks: []Check{pass, blocked}, Findings: []Finding{counted}}, LevelWarn, true},
		"a blocked check, ignore":        {Run{Checks: []Check{pass, blocked}}, LevelIgnore, true},
		"an invariant not asked, ignore": {Run{Checks: []Check{pass}, Invariants: []Invariant{{Error: "x"}}}, LevelIgnore, true},
		"beside a normal limit":          {Run{Checks: []Check{pass, blocked}, Notes: []string{"turned off in the manifest: load"}}, LevelIgnore, true},
		"a blocked check, fail":          {Run{Checks: []Check{pass, blocked}}, LevelFail, false},
		"no policy was read":             {Run{Checks: []Check{pass, blocked}}, "", false},
		"beside a note":                  {Run{Checks: []Check{pass, blocked}, Notes: []string{"the plan could not be read"}}, LevelIgnore, false},
		"beside another finding":         {Run{Checks: []Check{pass, blocked}, Findings: []Finding{{Rule: "workflows_unverified", Level: LevelWarn}, {Rule: "chaos.fault.refused", Level: LevelWarn}}}, LevelIgnore, false},
		"beside a broken invariant":      {Run{Checks: []Check{pass, blocked}, Invariants: []Invariant{{Name: "x"}}}, LevelIgnore, false},
		"nothing is open":                {Run{Checks: []Check{pass}}, LevelIgnore, false},
	} {
		require.Equal(t, c.want, c.run.Conclude(Policy{Unevaluated: c.level}).GapsAccepted, name)
	}
}
