package cli

import (
	"bytes"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestAFileNobodyReadKeepsTheChangeFromBeingReady(t *testing.T) {
	r := redact.New()
	r.Register("hunter2-hunter2")
	e := &Env{Redactor: r}
	run := report.Run{Workflows: []report.Workflow{{Name: "x", Verdict: report.VerdictPass}}, Declared: 1}
	require.NotContains(t, run.Markdown(), "Could not tell", "the control")

	run.Unfinished = env.Unfinished(e.Redactor.String, []env.UnreadFile{{Path: "a.txt", Why: "the file is too large"}, {Path: "hunter2-hunter2.txt", Why: "x"}})
	got := run.Markdown()
	require.Contains(t, got, "Could not tell if this is ready to merge")
	require.Contains(t, got, "a.txt")
	require.Contains(t, got, "the file is too large")
	require.NotContains(t, got, "hunter2")
	require.Nil(t, env.Unfinished(e.Redactor.String, nil))

	f := newFakeCopy("app/main.go")
	f.unread = []env.UnreadFile{{Path: "a.txt", Why: "the file is too large"}}
	out, err := afCI(t, t.Context(), f)
	require.NoError(t, err)
	require.Contains(t, out.Run.Markdown(), "What this change does in a.txt was not read by any check")
}

// The branch may be a tag as well, or not exist here at all, so every reader is
// handed the commit.
func TestEveryReaderOfTheChangeIsHandedTheCommit(t *testing.T) {
	// The copy of the base starts early only where processors are free, and a limit
	// of its own keeps the load of this machine out of that.
	if runtime.NumCPU() > overlapCPUs {
		defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(overlapCPUs))
	}
	f := newFakeCopy("app/main.go")
	e := checkEnv(t, &bytes.Buffer{})
	out := runChangeCheck(t.Context(), e, f, f.m, checkOptions{
		command: "af ci", plan: everything(f.m, false), throwaway: true, fresh: true, attempts: defaultAttempts,
	})
	require.NoError(t, ciEnd(e, out))
	require.NotEmpty(t, f.heads)
	for _, head := range f.heads {
		require.Equal(t, "the commit of ", head)
	}

	// The files on disk are in no commit.
	f = newFakeCopy("app/main.go")
	_, _, err := afTest(t, t.Context(), f, CheckOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, f.heads)
	for _, head := range f.heads {
		require.Empty(t, head)
	}
}

// What was left out on purpose is in the report of af ci, and holds nothing.
func TestWhatIsLeftOutOnPurposeIsInTheReport(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.leftOut = []string{"not read by the code review, because the name says test: a_test.go"}
	out, err := afCI(t, t.Context(), f)
	require.NoError(t, err)
	require.Subset(t, out.Run.Notes, f.leftOut)
}
