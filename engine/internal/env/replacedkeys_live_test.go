package env

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// A person follows what the refresh says about JSON: the line goes into the rules file,
// and then the keys stay and what is under them is still masked.
func TestReplacedKeys_TheLineInTheMessageKeepsThem(t *testing.T) {
	const schema = `
CREATE TABLE people (id int PRIMARY KEY, phone text NOT NULL, mobile text NOT NULL);
INSERT INTO people SELECT i, '{"fillColor":"+1415555'||(1000+i)||'","positionX":"Tilda"}', '{"home":"+1415555'||(1000+i)||'"}' FROM generate_series(1, 50) i;`
	const keys = `SELECT count(*) FROM people WHERE phone::jsonb ?& ARRAY['fillColor','positionX']`
	const values = `SELECT count(*) FROM people WHERE phone || mobile ~ '415555|Tilda'`

	refresh := func(rules []masking.Rule) (string, verify.Report, verify.Attestation, int, int) {
		url := maskEventsDatabase(t, schema)
		set, err := masking.NewRuleSet(rules)
		require.NoError(t, err)
		o := maskEventsOrchestrator(t)
		var said strings.Builder
		o.progress = func(line string) { said.WriteString(line + "\n") }
		s := maskPolicySession(t, o)
		_, _, err = o.maskDatabase(t.Context(), s, url, maskEventsKey(t), set, "h", nil)
		require.NoError(t, err)
		require.Zero(t, askDB[int](t, url, values), "a value stands there as it was")
		report := verify.Report{ReplacedKeys: o.replacedKeys}
		_, body, _ := o.verifyDatabase(t.Context(), s, url, "h", "p")
		var att verify.Attestation
		require.NoError(t, json.Unmarshal([]byte(body), &att))
		return said.String(), report, att, askDB[int](t, url, keys), len(report.ReplacedKeys)
	}

	said, report, att, kept, columns := refresh(nil)
	require.Zero(t, kept)
	require.Equal(t, 1, columns, "mobile has only field names")
	require.Contains(t, said, "public.people.phone holds JSON")
	require.Contains(t, said, "replaced, because they could be names of people: 2.")
	require.Contains(t, said, "The app may not be able to read this column.")
	require.NotContains(t, said, "fillColor", "a key can be a name")
	require.Equal(t, report.ReplacedKeys, att.Report.ReplacedKeys, "the report of the copy says it too")

	line := report.ReplacedKeys[0].Keep
	require.Contains(t, said, line)
	var added []masking.Rule
	require.NoError(t, yaml.Unmarshal([]byte(line), &added), line)
	said, _, att, kept, columns = refresh(added)
	require.Equal(t, 50, kept)
	require.Zero(t, columns)
	require.NotContains(t, said, "holds JSON")
	require.Empty(t, att.Report.ReplacedKeys)
}

// The two old seeds of one check share its session. What masking says about one
// must not end up in the report of the other.
func TestReplacedKeys_TwoSeedsInOneSessionKeepTheirOwn(t *testing.T) {
	const withJSON = `
CREATE TABLE people (id int PRIMARY KEY, phone text NOT NULL);
INSERT INTO people SELECT i, '{"fillColor":"+1415555'||(1000+i)||'"}' FROM generate_series(1, 50) i;`
	const without = `
CREATE TABLE people (id int PRIMARY KEY, phone text NOT NULL);
INSERT INTO people SELECT i, '+1415555'||(1000+i) FROM generate_series(1, 50) i;`

	shared := maskPolicySession(t, maskEventsOrchestrator(t))
	seeds := [2]*Orchestrator{maskEventsOrchestrator(t), maskEventsOrchestrator(t)}
	urls := [2]secrets.Value{maskEventsDatabase(t, withJSON), maskEventsDatabase(t, without)}
	key, rules := maskEventsKey(t), maskEventsRules(t)
	var failed [2]error
	var masked sync.WaitGroup
	for i, o := range seeds {
		masked.Go(func() {
			_, _, failed[i] = o.maskDatabase(t.Context(), shared, urls[i], key, rules, "h", nil)
		})
	}
	masked.Wait()

	for i, o := range seeds {
		require.NoError(t, failed[i])
		report, _, _ := o.verifyDatabase(t.Context(), shared, urls[i], "h", "p")
		require.Len(t, report.ReplacedKeys, 1-i)
	}
}
