package egress_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestAHostTheTargetBranchAsksForTooDoesNotStopTheChange(t *testing.T) {
	policy := report.Configure(nil)
	e := &report.Egress{Surprises: []string{"feeds.example.test", "new.example.test"}}
	egress.SeenBefore(e, []string{"feeds.example.test", "elsewhere.example.test"})
	f := egress.Finding(e, policy)
	require.Equal(t, report.LevelFail, f.Level)
	require.Equal(t, "new.example.test", f.Where)
	require.Equal(t, 1, f.Count)
	require.Contains(t, f.Detail, "The target branch asks for these as well: feeds.example.test.")

	egress.SeenBefore(e, []string{"new.example.test", "feeds.example.test"})
	f = egress.Finding(e, policy)
	require.Equal(t, report.LevelWarn, f.Level)
	require.Equal(t, "feeds.example.test, new.example.test", f.Where)
	require.Contains(t, f.Detail, "it was there before this change")

	egress.SeenBefore(e, nil)
	f = egress.Finding(e, policy)
	require.Equal(t, report.LevelFail, f.Level)
	require.Equal(t, 2, f.Count)
	e.Unchanged = true
	f = egress.Finding(e, policy)
	require.Equal(t, report.LevelWarn, f.Level, "nothing changed, so nobody has to be asked")
	require.Equal(t, 2, f.Count)
	require.Contains(t, f.Detail, "Nothing differs from the target branch")
	egress.SeenBefore(nil, []string{"a"})
}
