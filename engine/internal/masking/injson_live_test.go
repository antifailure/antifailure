package masking_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// The database parses every value again, in a text column with a check, in jsonb and in a
// column with little room.
func TestInPlaceTransforms_JSONInARealDatabase(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE people (id integer PRIMARY KEY,
  phones text NOT NULL CHECK (phones::jsonb ? 'home'),
  phone_numbers jsonb NOT NULL,
  codes varchar(60) NOT NULL,
  contacts text NOT NULL, prefs jsonb NOT NULL);
INSERT INTO people SELECT i,
  '{"home": "+1415555' || (1000 + i) || '", "fax": null}',
  ('{"home": {"number": "+1415555' || (1000 + i) || '", "who": "Tilda \"Q\" Quennel"}, "verified": true}')::jsonb,
  '["AB12 3CD", {"zip": 90210, "old": null}]',
  '{"tilda-' || (i % 5) || '": "07700 900' || (100 + i) || '"}', '{"fillColor": "Tilda", "positionX": 7}' FROM generate_series(1, 200) i;`)
	defer done()
	rules := []masking.Rule{
		{Table: "people", Column: "phones", Transform: "phone", Why: "decided", SatisfiesChecks: true},
		{Table: "people", Column: "phone_numbers", Transform: "phone", Why: "decided"},
		{Table: "people", Column: "codes", Transform: "postcode", Why: "decided"},
		{Table: "people", Column: "contacts", Transform: "phone", Why: "decided"},
		{Table: "people", Column: "prefs", Transform: "string_fpe", Why: "decided", KeepKeys: true},
	}
	res, err := applyRules(t, conn, rules)
	require.NoError(t, err)
	require.EqualValues(t, 200, res.Rows)
	var good, old int
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT
  count(*) FILTER (WHERE phones::jsonb->>'home' LIKE '+1000%' AND phones::jsonb->'fax' = 'null'
    AND phone_numbers->'home'->>'number' LIKE '+1000%' AND phone_numbers->'verified' = 'true'
    AND codes::jsonb->1->'old' = 'null' AND jsonb_typeof(codes::jsonb->1->'zip') = 'number'
    AND prefs ?& ARRAY['fillColor', 'positionX'] AND jsonb_typeof(contacts::jsonb) = 'object'),
  count(*) FILTER (WHERE phones || phone_numbers::text || codes || contacts || prefs::text ~ '415555|[Tt]ilda|Quennel|AB12|90210|07700 900') FROM people`).Scan(&good, &old))
	require.Equal(t, 200, good)
	require.Zero(t, old)
}

// In a column of a JSON type a bare word, number or string is JSON as well, and the
// database takes nothing else back.
func TestInPlaceTransforms_EveryValueOfAJSONColumnStaysJSON(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE DOMAIN extra AS jsonb;
CREATE TABLE people (id integer PRIMARY KEY, a json, b jsonb, c extra);
INSERT INTO people SELECT i, v::json, v::jsonb, v::jsonb FROM unnest(ARRAY[
  'null', 'true', '7700900123', '"Tilda 07700 900123"', '{"home": "Tilda"}', '["Tilda", null]']) WITH ORDINALITY x(v, i);
INSERT INTO people VALUES (7, NULL, NULL, NULL);`)
	defer done()
	for _, transform := range []string{"phone", "string_fpe", "postcode"} {
		var rules []masking.Rule
		for _, c := range []string{"a", "b", "c"} {
			rules = append(rules, masking.Rule{Table: "people", Column: c, Transform: transform, Why: "decided"})
		}
		_, err := applyRules(t, conn, rules)
		require.NoError(t, err, transform)
		var same, old int
		require.NoError(t, conn.QueryRow(t.Context(), `SELECT
  count(*) FILTER (WHERE id = 7 AND num_nulls(a, b, c) = 3 OR id < 7 AND
    ARRAY[json_typeof(a), jsonb_typeof(b), jsonb_typeof(c)] = array_fill((ARRAY['null', 'boolean', 'number', 'string', 'object', 'array'])[id], ARRAY[3])
    AND (id <> 2 OR b = 'true')),
  count(*) FILTER (WHERE people::text ~ 'Tilda|7700900123|07700 900') FROM people`).Scan(&same, &old))
		require.Equal(t, 7, same, transform)
		require.Zero(t, old, transform)
	}
}

// The scan of the finished copy reads "phone" beside a number, and must not take a made-up
// one for a real one.
func TestInPlaceTransforms_APhoneNumberInJSONPassesTheScan(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE people (id integer PRIMARY KEY, a text, b jsonb);
INSERT INTO people SELECT i, v, v::jsonb FROM (SELECT i, format((ARRAY['{"phone":"415-555-%s"}', '{"phone":"+1415555%s"}', '{"contact":{"mobile":"(415) 555 %s, home"}}',
  '{"fax":["0415.555.%s"]}', '{"phone":"+44 415 555 %s"}', '{"phone":"011 1 415 555 %s"}', '{"phone":"Room 1234 415-555-%s"}', '{"phone":"2024 (415) 555-%s"}',
  '{"phone":"Room 1234 415-555-0132, Room 1235 415-555-%s"}', '{"phone":"12 345 678 0415 555 %s"}'])[1 + i % 10], 1000 + i) v FROM generate_series(1, 2000) i) x;`)
	defer done()
	for _, transform := range []string{"phone", "string_fpe", "postcode"} {
		_, err := applyRules(t, conn, []masking.Rule{
			{Table: "people", Column: "a", Transform: transform, Why: "decided"}, {Table: "people", Column: "b", Transform: transform, Why: "decided"}})
		require.NoError(t, err)
		report, err := verify.Scan(t.Context(), conn, verify.Options{})
		require.NoError(t, err)
		require.Empty(t, report.Findings, transform)
		require.EqualValues(t, 4000, report.RowsSampled)
		var old int
		require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(*) FROM people WHERE a || b::text ~ '415[).]?[-. ]?555|home"'`).Scan(&old))
		require.Zero(t, old, transform)
	}
}

// An encoding with few characters holds the others only as \u.
func TestInPlaceTransforms_AnEscapedCharacterStaysEscaped(t *testing.T) {
	admin, done := openLiveDatabase(t, "")
	defer done()
	_, err := admin.Exec(t.Context(), "DROP DATABASE IF EXISTS af_injson_latin1")
	require.NoError(t, err)
	_, err = admin.Exec(t.Context(), "CREATE DATABASE af_injson_latin1 ENCODING 'LATIN1' LC_COLLATE 'C' LC_CTYPE 'C' TEMPLATE template0")
	require.NoError(t, err)
	defer func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE af_injson_latin1 WITH (FORCE)") }()
	config := admin.Config().Copy()
	config.Database = "af_injson_latin1"
	conn, err := pgx.ConnectConfig(t.Context(), config)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), `CREATE TABLE people (id integer PRIMARY KEY, a varchar(90), b json);
INSERT INTO people SELECT i, v, v::json FROM (SELECT i, '{"home":"\u0422\u0438\u043b Zo\u00eb Zoë 0770 \ud83d\ude00©"}' v FROM generate_series(1, 200) i) x`)
	require.NoError(t, err)
	for _, transform := range []string{"phone", "string_fpe", "postcode"} {
		_, err := applyRules(t, conn, []masking.Rule{
			{Table: "people", Column: "a", Transform: transform, Why: "decided"}, {Table: "people", Column: "b", Transform: transform, Why: "decided"}})
		require.NoError(t, err, transform)
		var good int
		require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(*) FROM people WHERE a ~ '^\{"home":"(\\u04..){3} ' AND a ~ '\\ud83d\\ude00©"}$'
  AND a = b::text AND a !~ '0422.u0438.u043b|Zo|0770'`).Scan(&good))
		require.Equal(t, 200, good, transform)
	}
}

// No rule names this column. An application tells null from an empty object, and the
// column can refuse the null of the database.
func TestEmptyJSON_LeavesABareNull(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE people (id integer PRIMARY KEY, extra jsonb NOT NULL);
INSERT INTO people VALUES (1, 'null'), (2, '{"a": 1}'), (3, '[1]'), (4, '"x"');`)
	defer done()
	_, err := applyRules(t, conn, nil)
	require.NoError(t, err)
	var got string
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT string_agg(extra::text, ' ' ORDER BY id) FROM people").Scan(&got))
	require.Equal(t, "null {} [] {}", got)
}

// Each key counts once however many rows have it, and no key is in what is reported.
func TestKeys_CountsDifferentKeysOfEachColumn(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE people (id integer PRIMARY KEY, few text NOT NULL, many text NOT NULL, plain text NOT NULL, same text NOT NULL, named text NOT NULL);
INSERT INTO people SELECT i, '{"tilda-' || (i % 5) || '": 1}', '{"person ' || i || '": 1}', '{"home": 1}', '{"whatsapp": 1}', '{"tilda": 1}' FROM generate_series(1, 1500) i;`)
	defer done()
	tables, err := masking.ReadCatalog(t.Context(), conn)
	require.NoError(t, err)
	var rules []masking.Rule
	for _, c := range []string{"few", "many", "plain", "same", "named"} {
		rules = append(rules, masking.Rule{Table: "people", Column: c, Transform: "string_fpe", Why: "decided", KeepKeys: c == "named"})
		if c == "same" {
			rules[len(rules)-1].Transform = "phone"
		}
	}
	set, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t)})
	require.NoError(t, err)
	_, err = exec.Apply(t.Context(), conn, masking.BuildPlan(tables, set.Assign(tables), "test"))
	require.NoError(t, err)
	got := exec.Replaced()
	require.Equal(t, []verify.ReplacedKeys{
		{Column: "public.people.few", Keys: 5, Keep: "keep_keys: true"},
		{Column: "public.people.many", Keys: 1000, More: true, Keep: "keep_keys: true"},
	}, got)
	require.Contains(t, got[1].String(), "1000 or more")
	require.NotContains(t, got[0].String(), "tilda")
}
