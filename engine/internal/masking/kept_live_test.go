package masking_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

const keptDDL = `
CREATE TYPE mood_word AS ENUM ('Maria Quennel');
CREATE TABLE people_a (
  id int PRIMARY KEY, name text NOT NULL, photo bytea, vip text, plan text, mood mood_word,
  sender text CHECK (sender IN ('Maria Quennel', 'Peter Marrable')),
  loud text GENERATED ALWAYS AS (upper(name)) STORED
);
CREATE TABLE people_b (id int PRIMARY KEY, a_id int REFERENCES people_a(id), who text);
INSERT INTO people_a (id, name, vip, plan, mood) SELECT i, 'Maria Quennel' || chr(97 + i % 26), 'Peter Marrable' || chr(97 + i % 26), 'pro', 'Maria Quennel' FROM generate_series(1, 2500) i;
INSERT INTO people_b SELECT id, id, name FROM people_a;`

func maskedBy(t *testing.T, conn *pgx.Conn, rules ...masking.Rule) *verify.Masked {
	t.Helper()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	set, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, set.WithDeferredKeys().Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	return plan.Masked("")
}

func TestPlanMasked_NamesTheColumnsThatHoldOriginalText(t *testing.T) {
	conn, done := openLiveDatabase(t, keptDDL)
	defer done()
	masked := maskedBy(t, conn,
		masking.Rule{Column: "name", Transform: "preserve", Why: "somebody's shortcut"},
		masking.Rule{Column: "photo", Transform: "preserve", Why: "somebody's shortcut"},
		masking.Rule{Table: "people_a", Column: "vip", Transform: "preserve", Why: "they agreed"},
		masking.Rule{Table: "people_*", Column: "plan", Transform: "preserve", Why: "a plan"})
	decided := map[string]bool{}
	for name, o := range masked.Kept {
		decided[name] = o.Decided
	}
	require.Equal(t, map[string]bool{"public.people_a.name": false, "public.people_a.photo": false, "public.people_a.vip": true, "public.people_a.plan": false}, decided,
		"not the enum and the CHECK, whose words are in the schema, and not the computed column, which follows name")
}

// A rule for "people" says nothing about which people when two schemas have some.
func TestPlanMasked_ARuleForOneTableIsNotAnAnswerForAnother(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE SCHEMA shop; CREATE SCHEMA staff;
CREATE TABLE shop.people (id int, name text); CREATE TABLE staff.people (id int, name text); CREATE TABLE staff.teams (id int, name text)`)
	defer done()
	keep := func(table string) masking.Rule {
		return masking.Rule{Table: table, Column: "name", Transform: "preserve", Why: "they agreed"}
	}
	masked := maskedBy(t, conn, keep("people"), keep("teams"))
	require.False(t, masked.Kept["shop.people.name"].Decided)
	require.False(t, masked.Kept["staff.people.name"].Decided)
	require.True(t, masked.Kept["staff.teams.name"].Decided)
	require.Contains(t, masked.Kept["shop.people.name"].Keep, `table: "shop.people"`)
	masked = maskedBy(t, conn, keep("shop.people"), keep("people"))
	require.True(t, masked.Kept["shop.people.name"].Decided)
	require.False(t, masked.Kept["staff.people.name"].Decided)
}
