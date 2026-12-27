package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
)

// spends takes an order below zero, and corrects it three seconds later.
const spends = `#!/bin/sh
psql "$DATABASE_URL" -q -c "UPDATE orders SET total_cents = -4711 WHERE id = 7" >&2
sleep 3
psql "$DATABASE_URL" -q -c "UPDATE orders SET total_cents = 107 WHERE id = 7" >&2
printf 'content-type: text/plain\r\n\r\nspent\n'
`

// The application is right again by the time the workflows are over, and the only
// refund there is, an order of nothing, was in the data already. It is a number
// because the copy replaces text that no masking rule names. On main both
// commands passed it.
func TestLive_ABreakThatHealedIsFoundByAfTestAndAfCI(t *testing.T) {
	// Rows are for the person at the machine, and this may itself be a CI job.
	env.InCI(func(k string) string { t.Setenv(k, ""); return "" })
	s := newShop(t)
	s.git("checkout", "-q", "main")
	raw, err := os.ReadFile(filepath.Join(s.dir, "antifailure.yaml"))
	require.NoError(t, err)
	declare := func(always string) {
		s.write("antifailure.yaml", strings.NewReplacer(
			`curl -s $AF_BASE_URL/index.html"`, `curl -s $AF_BASE_URL/cgi-bin/spend"`,
			`the shop is open`, `spent`,
			"policy:\n", "  - name: no-debt\n    sql: SELECT id, total_cents FROM orders WHERE total_cents < 0\n"+always+
				"  - name: refunded\n    sql: SELECT id FROM orders WHERE total_cents = 0\n    must_happen: true\npolicy:\n",
		).Replace(string(raw)))
	}
	declare("")
	s.write("cgi/spend", spends)
	s.write("Dockerfile", orderDockerfile+"COPY cgi /www/cgi-bin\n")
	s.write("seed.sql", orderSeed+"UPDATE orders SET total_cents = 0 WHERE id = 9;\n")
	s.commit("an order that is below zero for a while")
	s.git("checkout", "-qB", "feature")
	s.write("index.html", "a change\n")
	s.commit("a change")

	code, out, errs := s.af(context.Background(), "test", "--runner", s.runner, "-o", "json")
	var doc struct {
		Passed     int
		Invariants []struct {
			Name   string
			Held   bool
			Healed *struct {
				Rows     int
				Evidence [][]string
			}
		}
		MustHappen []struct {
			Name     string
			Happened bool
			WasThere int
		}
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc), out+errs)
	require.Zero(t, code, "a warning: %s", out+errs)
	require.Equal(t, 1, doc.Passed, out)
	require.Len(t, doc.Invariants, 2)
	require.Nil(t, doc.Invariants[0].Healed, "the control: a rule nobody broke")
	require.True(t, doc.Invariants[1].Held, out)
	require.NotNil(t, doc.Invariants[1].Healed, out)
	require.Equal(t, [][]string{{"7", "-4711"}}, doc.Invariants[1].Healed.Evidence)
	require.Len(t, doc.MustHappen, 1)
	require.False(t, doc.MustHappen[0].Happened)
	require.Equal(t, 1, doc.MustHappen[0].WasThere)

	ci := func(row string) (int, map[string]string) {
		file := filepath.Join(t.TempDir(), "report.json")
		code, out, errs := s.af(context.Background(), "ci", "--runner", s.runner, "--report-json", file, "--report", file+".md")
		sent, err := os.ReadFile(file)
		require.NoError(t, err, out+errs)
		require.NotContains(t, string(sent), "-4711", "the report leaves the machine of the run")
		comment, err := os.ReadFile(file + ".md")
		require.NoError(t, err)
		require.Contains(t, string(comment), "no-debt")
		require.NotContains(t, string(comment), "-4711")
		if os.Getenv("CI") == "" {
			require.Contains(t, out, row, "the row is where the report sends its reader")
		} else {
			require.NotContains(t, out+errs, "-4711", "the log of a CI job is read by more people than the machine")
		}
		var rep struct{ Findings []liveFinding }
		require.NoError(t, json.Unmarshal(sent, &rep))
		levels := map[string]string{}
		for _, f := range rep.Findings {
			levels[f.Rule] = f.Level
		}
		return code, levels
	}
	code, levels := ci("| 7  -4711")
	require.Zero(t, code)
	require.Equal(t, "warn", levels["invariant_healed"], "%v", levels)
	require.Equal(t, "warn", levels["must_happen"], "%v", levels)

	declare("    always: true\n")
	s.commit("never below zero")
	code, _ = ci("| 7 | -4711 |")
	require.Equal(t, 8, code, "always: true and one break")
	t.Setenv("CI", "1")
	code, _ = ci("| 7 | -4711 |")
	require.Equal(t, 8, code, "the same answer in CI")
}
