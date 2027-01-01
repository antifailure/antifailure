package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/migratelive"
)

// The answer is the first line and the last one, with the exit status that a script gets.
func TestInsightsLiveSaysTheAnswerFirstAndLast(t *testing.T) {
	for name, c := range map[string]struct {
		run   migratelive.Result
		word  string
		exit  int
		code  aferrors.Code
		wants []string
	}{
		"held up": {migratelive.Result{LimitMS: 2000, Requests: 90, Release: "abc", Copy: "copy-1",
			Stalled: []migratelive.Page{{Path: "/orders", HeldMS: 3100, Held: 9, Asked: 60, UsualMS: 20, While: []string{"orders"}}},
			Kept:    []migratelive.Page{{Path: "/", UsualMS: 5, SlowestMS: 11}},
			Tables:  []migratelive.Table{{Title: "Nobody can read or change orders.", Detail: "a.sql, line 2: \x1b[2JALTER TABLE", Fix: "Split it."}}},
			"FAILED", 8, aferrors.AFDB054, []string{"/orders  for 3.1 seconds, in 9 of 60 requests. Usually it takes 20 milliseconds",
				"Instead: Split it.", "one run on one computer", "What to do: ", "went there and not to production"}},
		"errors": {migratelive.Result{Failed: []migratelive.Page{{Path: "/orders", Why: "it answers 500"}}},
			"FAILED", 8, aferrors.AFDB056, []string{"Pages that failed:", "look for the first error in its log"}},
		"errors after a column is gone": {migratelive.Result{Removed: true, Failed: []migratelive.Page{{Path: "/orders", Why: "it still answers 500"}}},
			"FAILED", 8, aferrors.AFDB032, []string{"Add the new column and write to both"}},
		"slower": {migratelive.Result{LimitMS: 2000, Requests: 90, Slower: []migratelive.Page{{Path: "/orders", Why: "it takes 1.9 seconds since the migration"}}},
			"PASSED", 0, "", []string{"/orders: it takes 1.9 seconds since the migration.", "Pages that took longer:"}},
		"a migration that fails": {migratelive.Result{Migration: "a.sql statement 1 failed with SQLSTATE 23502."},
			"FAILED", 5, aferrors.AFDB030, []string{"The migration did not finish"}},
		"nobody knows": {migratelive.Result{Reasons: []string{"No copy.", "No page."}},
			"NO RESULT", 7, aferrors.AFDB055, []string{"What nobody can tell:\n  No copy.\n  No page.", "There is one more reason below."}},
		"passed": {migratelive.Result{Kept: []migratelive.Page{{Path: "/"}}, Unknown: []migratelive.Page{{Path: "/me", Why: "it answers 401"}}},
			"PASSED", 0, "", []string{"Pages that still answered:", "1 page still answered while the migration ran. 1 more page could not be judged."}},
		"nothing": {migratelive.Result{Status: migratelive.Nothing, Answer: "This change brings no migration."},
			"NOTHING TO MEASURE", 0, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			c.run.Decide()
			e, out := jsonEnv()
			err := showLive(e, c.run)
			require.Equal(t, c.exit, int(exitOf(err)))
			var doc struct {
				Status, Answer, Code string
				ExitCode             int `json:"exit_code"`
			}
			require.NoError(t, json.Unmarshal(out.Bytes(), &doc))
			require.Equal(t, c.exit, doc.ExitCode)
			require.Equal(t, string(c.code), doc.Code)
			require.Equal(t, c.run.Answer, doc.Answer)

			e, out = jsonEnv()
			e.Out.Format, e.Out.Width = FormatText, 4000
			err = showLive(e, c.run)
			require.Equal(t, c.exit, int(exitOf(err)))
			text := out.String()
			require.NotContains(t, text, "\x1b")
			flat := strings.ReplaceAll(text, "\n  ", " ")
			lines := strings.Split(strings.TrimSpace(flat), "\n")
			require.Equal(t, c.word+": "+c.run.Answer, lines[0])
			require.Truef(t, strings.HasPrefix(lines[len(lines)-1], c.word+", exit status "), "%s", text)
			require.Contains(t, lines[len(lines)-1], c.run.Answer)
			for _, want := range c.wants {
				require.Contains(t, strings.Join(strings.Fields(text), " "), strings.Join(strings.Fields(want), " "))
			}
		})
	}
}

func TestInsightsLiveRefusesARouteThatChangesSomething(t *testing.T) {
	e, _ := jsonEnv()
	cmd := newInsightsLiveCommand(e)
	cmd.SetArgs([]string{"--route", "POST /orders"})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	require.ErrorContains(t, cmd.Execute(), "only GET is sent")
}
