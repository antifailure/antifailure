package verify_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

// Every kind of column that can hold a name, on a real Postgres. The only name stands
// after the first 3000 rows, where a sample does not reach.
const keptSchema = `
CREATE EXTENSION IF NOT EXISTS citext;
CREATE DOMAIN person_label AS varchar(80);
CREATE TYPE lid AS ENUM ('Maria Quennel', 'Peter Marrable');
CREATE TABLE kept (
  id int PRIMARY KEY, a_jsons jsonb[], a_plain text, a_citext citext, a_domain person_label, a_list text[], a_json jsonb,
  a_char char(40), a_note text, a_state text, a_enum lid,
  a_made text GENERATED ALWAYS AS (upper(a_plain)) STORED
);
INSERT INTO kept (id, a_jsons, a_plain, a_citext, a_domain, a_list, a_json, a_char, a_note, a_state, a_enum)
SELECT i, ARRAY[jsonb_build_object('name', v), '7'], v, v, v, ARRAY['lid', v], jsonb_build_object('seen', jsonb_build_array(v)), v,
       CASE WHEN i > 3000 THEN 'please call ' || v || ' about it' ELSE 'closed with nothing left to do ' || i END,
       CASE WHEN i % 2 = 0 THEN 'In Progress' ELSE 'Not Started' END, 'Maria Quennel'
FROM (SELECT i, CASE WHEN i <= 3000 THEN 'k' || i ELSE (ARRAY['Maria','Peter','Anna','Tilda'])[1 + i % 4] || ' Quennel' || translate((i % 97)::text, '0123456789', 'abcdefghij') END AS v
      FROM generate_series(1, 6000) i) s;
CREATE TABLE kept_parts (id int, who text) PARTITION BY RANGE (id);
CREATE TABLE kept_parts_1 PARTITION OF kept_parts FOR VALUES FROM (0) TO (10);
CREATE TABLE kept_parts_2 PARTITION OF kept_parts FOR VALUES FROM (10) TO (20);
INSERT INTO kept_parts VALUES (1, 'Maria Quennel'), (12, 'Peter Marrable');
`

func keptColumns(decided bool, names ...string) *verify.Masked {
	m := &verify.Masked{Kept: map[string]verify.Original{}}
	for _, n := range names {
		m.Kept["public."+n] = verify.Original{Decided: decided, Keep: "- {rule}"}
	}
	return m
}

func TestScan_ReadsEveryRowOfAKeptColumn(t *testing.T) {
	conn := vaultDatabase(t)
	ctx := context.Background()
	_, err := conn.Exec(ctx, keptSchema)
	require.NoError(t, err)
	looks := map[string]string{"a_plain": "person-name", "a_citext": "person-name", "a_domain": "person-name", "a_list": "person-name",
		"a_json": "person-name", "a_jsons": "person-name", "a_char": "person-name"}
	names := []string{"kept.a_state", "kept.a_note", "kept_parts.who"}
	for c := range looks {
		names = append(names, "kept."+c)
	}

	// A slow machine needs more than the usual time to read every row of ten columns.
	report, err := verify.Scan(ctx, conn, verify.Options{TableTime: time.Minute, Masked: keptColumns(false, names...)})
	require.NoError(t, err)
	found := map[string]verify.Finding{}
	for _, f := range report.Findings {
		if strings.HasPrefix(f.Table, "kept") {
			found[f.Table+"."+f.Column] = f
		}
	}
	for c, want := range looks {
		require.Equal(t, want, found["kept."+c].Detector, c)
		require.GreaterOrEqual(t, found["kept."+c].Read, 6000, "%s: every row, not the first 2000", c)
	}
	require.Equal(t, "person-name", found["kept_parts.who"].Detector)
	require.Equal(t, 2, found["kept_parts.who"].Read, "the rows of both partitions, once")
	require.Equal(t, []verify.KeptColumn{{Schema: "public", Table: "kept", Column: "a_note", Looks: "personal-text", Rows: 3000, Read: 6000, All: true}},
		report.Kept, "free text is named")
	require.Len(t, found, len(looks)+1, "neither a state, nor a column masking replaced, nor a computed one")

	// No value, and no part of one, leaves in the report.
	body, err := json.Marshal(report)
	require.NoError(t, err)
	for _, secret := range []string{"Maria", "Quennel", "Marrable", "please call"} {
		require.NotContains(t, string(body), secret)
	}

	// A rule for exactly this column is somebody's answer: it is named, not refused.
	report, err = verify.Scan(ctx, conn, verify.Options{TableTime: time.Minute, Masked: keptColumns(true, names...)})
	require.NoError(t, err)
	for _, f := range report.Findings {
		require.False(t, strings.HasPrefix(f.Table, "kept"), f.String())
	}
	require.Len(t, report.Kept, len(looks)+2)
	for _, k := range report.Kept {
		require.True(t, k.All, k.String())
		require.True(t, k.Decided)
	}
}

// The time limit is the server's. The rows that came before it count, the report says
// that they are not all, and the connection still works.
func TestScan_StopsReadingAKeptColumnAtItsTimeLimit(t *testing.T) {
	conn := vaultDatabase(t)
	ctx := context.Background()
	_, err := conn.Exec(ctx, `CREATE TABLE slow (id int, who text);
INSERT INTO slow SELECT i, 'Maria Quennel ' || repeat('x', 900) || i FROM generate_series(1, 400000) i`)
	require.NoError(t, err)
	started := time.Now()
	report, err := verify.Scan(ctx, conn, verify.Options{TableTime: 200 * time.Millisecond, Masked: keptColumns(true, "slow.who")})
	require.NoError(t, err)
	require.Less(t, time.Since(started), 10*time.Second)
	require.Len(t, report.Kept, 1)
	require.False(t, report.Kept[0].All)
	require.Less(t, report.Kept[0].Read, 400000)
	require.Contains(t, report.Kept[0].String(), "the first")
	require.Empty(t, report.Skipped, "a time limit is not a column that could not be read")
	var one int
	require.NoError(t, conn.QueryRow(ctx, "SELECT 1").Scan(&one))
}

// Looking at the rows takes time too, and the server does not count that.
func TestReadWithin_CountsTheTimeOfLooking(t *testing.T) {
	conn := vaultDatabase(t)
	_, err := conn.Exec(context.Background(), `CREATE TABLE few (who text); INSERT INTO few SELECT 'k' || i FROM generate_series(1, 200) i`)
	require.NoError(t, err)
	n := 0
	err = verify.ReadWithin(context.Background(), conn, verify.Column{Schema: "public", Table: "few", Name: "who"}, 100*time.Millisecond, func(verify.Row) error {
		n++
		time.Sleep(5 * time.Millisecond)
		return nil
	})
	require.ErrorIs(t, err, verify.ErrTimeUp)
	require.Less(t, n, 100)
}
