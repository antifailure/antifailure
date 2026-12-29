package cli

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestAfCI_AnUnreachableDatabaseLeavesTheChangeUnverified(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.upErr = pgcopy.Unreachable("the app copy's database",
		aferrors.New("dial postgres://test:test-password@db.invalid/app: connection refused"))
	out, err := afCI(t, t.Context(), f)
	require.Error(t, err)
	for _, text := range []string{out.Run.Comment(), out.Run.Markdown()} {
		require.Contains(t, text, "Could not tell if this is ready to merge")
		require.NotContains(t, text, "Not ready to merge")
		require.NotContains(t, text, "test-password")
	}
	require.Contains(t, out.Run.Stopped, "AF-DB-052")
	require.Contains(t, out.Run.Stopped, "connection refused")
	doc := ErrorDocument(f.upErr)
	require.NotContains(t, doc.Message, "test-password")
	require.NotContains(t, doc.Cause, "test-password")
}

// Some errors hold a database's own words without a log around them.
func TestAfCI_AnErrorDoesNotQuoteARow(t *testing.T) {
	quotes := func() error {
		said := `invalid input syntax for type integer: "zedekiah"`
		return aferrors.Wrap(fmt.Errorf("the cause: %s", said), aferrors.AFRUN040, "detail", said)
	}
	for name, arrange := range map[string]func(*fakeCopy) *error{
		"the copy does not start": func(f *fakeCopy) *error { return &f.upErr },
		"the runner breaks":       func(f *fakeCopy) *error { return &f.testErr },
		"the checks do not run":   func(f *fakeCopy) *error { return &f.checksErr },
	} {
		for _, format := range []Format{FormatText, FormatJSON} {
			for _, ci := range []string{"true", ""} {
				t.Run(fmt.Sprint(name, " ", format, " ci=", ci), func(t *testing.T) {
					f := newFakeCopy("app/main.go")
					f.m.Checks = []schema.Check{{Name: "lint"}}
					*arrange(f) = quotes()
					var printed bytes.Buffer
					e := checkEnv(t, &printed)
					e.Out.Format, e.Out.Verbose = format, true
					e.Getenv = func(name string) string { return map[string]string{"CI": ci}[name] }
					out := runChangeCheck(context.Background(), e, f, f.m, checkOptions{command: "af ci", plan: everything(f.m, false),
						throwaway: true, fresh: true, oneAtATime: true, report: func(r report.Run) { writeReport(e, r, "", "") }})
					// The report is shared wherever it was made.
					require.NotContains(t, out.Run.Comment(), "zedekiah")
					if ci == "" {
						require.Contains(t, couldNotCheck(out).Error(), "zedekiah", "the person at the terminal reads it")
						return
					}
					for _, err := range []error{ciEnd(e, out), couldNotCheck(out)} {
						if err != nil {
							e.Out.Error(err)
							require.NoError(t, e.Out.JSON(ErrorDocument(err)))
						}
					}
					require.Contains(t, printed.String(), "invalid input syntax")
					require.NotContains(t, printed.String(), "zedekiah")
				})
			}
		}
	}
}
