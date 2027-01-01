package masking_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// bossKey makes masking write people in one statement, because the rows of the table
// change behind each other. Without it every row is written by itself.
const bossKey = `ALTER TABLE people ADD FOREIGN KEY (boss) REFERENCES people (email) ON UPDATE CASCADE;`

// A table that is written in one statement sends its values as text and casts them. A
// cast to character, or to bit, means one character and one bit, and cut the rest off
// without an error. So every type with a length or a precision has to hold the same
// values whichever way its row was written.
func TestApply_OneStatementWritesTheSameValuesAsOneForEachRow(t *testing.T) {
	const bits, hours = "matches:1[01]{6}1", `matches:[1-9] days 00:00:0[1-8]\.6`
	const moment = `matches:2019-0[1-9]-1[0-9] 10:00:0[0-9]\.1232`
	columns := []struct{ name, kind, value, transform, whole string }{
		{"c", "character(6)", "'abc12' || i", "string_fpe", "length(c) = 6"},
		{"c_free", "bpchar", "'abc12' || i", "string_fpe", "length(c_free) = 6"},
		{"c_list", "character(6)[]", "ARRAY['abc12' || i, 'xyz98' || i]", "each:string_fpe", "length(c_list[1]) = 6 AND length(c_list[2]) = 6"},
		{"c_named", "six_letters", "'abc12' || i", "string_fpe", "length(c_named) = 6"},
		{"b", "bit(8)", "B'10011001'", bits, "length(b) = 8 AND b::text LIKE '1%1'"},
		{"b_list", "bit(8)[]", "ARRAY[B'10011001']", `matches:\{1[01]{6}1\}`, "b_list[1]::text LIKE '1______1'"},
		{"b_named", "eight_bits", "B'10011001'", bits, "b_named::text LIKE '1______1'"},
		{"b_up_to", "bit varying(8)", "B'10011001'", bits, "b_up_to::text LIKE '1______1'"},
		{"v", "varchar(6)", "'abc12' || i", "string_fpe", "length(v) = 6"},
		{"v_list", "varchar(6)[]", "ARRAY['abc12' || i]", "each:string_fpe", "length(v_list[1]) = 6"},
		{"v_named", "up_to_six", "'abc12' || i", "string_fpe", "length(v_named) = 6"},
		{"v_twice", "up_to_six_again", "'abc12' || i", "string_fpe", "length(v_twice) = 6"},
		{"n", "numeric(6,2)", "1000.25 + i", `matches:9[0-9]{3}\.[0-9][1-8]6`, "n >= 9000 AND n <> trunc(n, 1)"},
		{"n_list", "numeric(6,2)[]", "ARRAY[1000.25 + i]", "each:numeric_noise", "n_list[1] > 800"},
		{"at", "timestamp(3)", "timestamp '2020-01-01 10:00:00.123'", moment, "at = date_trunc('milliseconds', at) AND at <> date_trunc('second', at)"},
		{"at_list", "timestamp(3)[]", "ARRAY[timestamp '2020-01-01 10:00:00.123']", "each:date_shift", "extract(milliseconds FROM at_list[1]) = 123"},
		{"at_zone", "timestamptz(3)", "timestamptz '2020-01-01 10:00:00.123+00'", moment, "at_zone = date_trunc('milliseconds', at_zone) AND at_zone <> date_trunc('second', at_zone)"},
		{"took", "interval(0)", "interval '9 days'", hours, "extract(days FROM took) > 0 AND extract(seconds FROM took) BETWEEN 2 AND 9"},
		{"took_day", "interval day", "interval '9 days'", hours, "extract(days FROM took_day) > 0 AND extract(seconds FROM took_day) = 0"},
	}
	var ddl, values []string
	rules := []masking.Rule{rule("people.email", "email"), rule("people.boss", "email")}
	for _, c := range columns {
		ddl, values = append(ddl, c.name+" "+c.kind), append(values, c.value)
		rules = append(rules, rule("people."+c.name, c.transform))
	}
	schema := `CREATE DOMAIN six_letters AS character(6); CREATE DOMAIN eight_bits AS bit(8); CREATE DOMAIN up_to_six AS varchar(6); CREATE DOMAIN up_to_six_again AS up_to_six;
CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE, boss text, ` + strings.Join(ddl, ", ") + `);
INSERT INTO people SELECT i, 'ann' || i || '@realcorp.com', 'ann3@realcorp.com', ` + strings.Join(values, ", ") + ` FROM generate_series(1, 5) i;`

	written := map[string]map[string][]string{}
	for _, key := range []string{"", bossKey} {
		conn, done := openLiveDatabase(t, schema+key)
		// The planner can refuse a pattern for a column of bits. The write is the same.
		exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
		require.NoError(t, err)
		_, err = exec.Apply(context.Background(), conn, deferredPlan(t, conn, rules, true))
		require.NoError(t, err)
		written[key] = map[string][]string{}
		for _, c := range columns {
			written[key][c.name] = selectAll(t, conn, "SELECT "+c.name+"::text || ' ' || ("+c.whole+")::text FROM people ORDER BY id")
		}
		done()
	}
	for _, c := range columns {
		t.Run(c.name+" "+c.kind, func(t *testing.T) {
			require.Equal(t, written[""][c.name], written[bossKey][c.name], "one statement wrote other values than one for each row")
			for _, v := range written[bossKey][c.name] {
				require.Regexp(t, ` true$`, v, "a value is not whole")
			}
		})
	}
}

// A masked value that is too long for its column is refused, and not cut, whichever way
// the row is written. A cast to a domain would cut it.
func TestApply_OneStatementCutsNoValueThatIsTooLong(t *testing.T) {
	for _, kind := range []string{"character(6)", "bit(6)", "varchar(6)", "up_to_six", "up_to_six_again", "six_bits"} {
		for name, key := range map[string]string{"one statement for each row": "", "one statement": bossKey} {
			t.Run(kind+", "+name, func(t *testing.T) {
				conn, done := openLiveDatabase(t, `CREATE DOMAIN up_to_six AS varchar(6); CREATE DOMAIN up_to_six_again AS up_to_six; CREATE DOMAIN six_bits AS bit(6);
CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE, boss text, code `+kind+`);
INSERT INTO people SELECT i, 'ann' || i || '@realcorp.com', 'ann3@realcorp.com', '111111' FROM generate_series(1, 5) i;`+key)
				defer done()
				exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
				require.NoError(t, err)
				_, err = exec.Apply(context.Background(), conn, deferredPlan(t, conn,
					[]masking.Rule{rule("people.email", "email"), rule("people.boss", "email"), rule("people.code", "matches:0[01]{8}")}, true))
				require.Error(t, err)
				require.Regexp(t, `22001|22026`, err.Error())
				require.Equal(t, []string{"5"}, selectAll(t, conn, `SELECT count(*)::text FROM people WHERE code::text = '111111'`))
			})
		}
	}
}

// startDetaching leaves a partition as a cancelled ALTER
// TABLE ... DETACH PARTITION ... CONCURRENTLY does: the ALTER waits for everybody who
// has read the table, and here somebody has.
func startDetaching(t *testing.T, conn *pgx.Conn, table, partition string) {
	t.Helper()
	ctx := context.Background()
	reader, err := connectAgain(t, conn, "").Begin(ctx)
	require.NoError(t, err)
	_, err = reader.Exec(ctx, "SELECT count(*) FROM "+table)
	require.NoError(t, err)
	alter := connectAgain(t, conn, "")
	pid, stopped := alter.PgConn().PID(), make(chan error, 1)
	go func() {
		_, err := alter.Exec(ctx, fmt.Sprintf("ALTER TABLE %s DETACH PARTITION %s CONCURRENTLY", table, partition))
		stopped <- err
	}()
	require.Eventually(t, func() bool {
		return selectAll(t, conn, "SELECT count(*)::text FROM pg_inherits WHERE inhdetachpending")[0] == "1"
	}, 30*time.Second, 20*time.Millisecond, "the ALTER never began to detach")
	_, err = conn.Exec(ctx, "SELECT pg_cancel_backend($1)", pid)
	require.NoError(t, err)
	require.ErrorContains(t, <-stopped, "57014")
	require.NoError(t, reader.Rollback(ctx))
	require.Equal(t, []string{"true"}, selectAll(t, conn, "SELECT relispartition::text FROM pg_class WHERE oid = '"+partition+"'::regclass"))
}

// Postgres lists a partition that it has not finished detaching as one still, and a
// statement on the partitioned table does not reach its rows. They were not masked and
// not counted, and the run reported success.
func TestApply_APartitionThatIsBeingDetachedIsNotPassedOver(t *testing.T) {
	const email = `SELECT count(*)::text FROM %s WHERE email LIKE '%%realcorp%%'`
	const people = `CREATE TABLE people (id int, email text) PARTITION BY RANGE (id);
CREATE TABLE people_1 PARTITION OF people FOR VALUES FROM (0) TO (3); CREATE TABLE people_2 PARTITION OF people FOR VALUES FROM (3) TO (100); INSERT INTO people` + people5
	const kids = `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + `
CREATE TABLE kids (id int, email text REFERENCES people (email) ON UPDATE CASCADE) PARTITION BY RANGE (id);
CREATE TABLE kids_1 PARTITION OF kids FOR VALUES FROM (0) TO (3); CREATE TABLE kids_2 PARTITION OF kids FOR VALUES FROM (3) TO (100); INSERT INTO kids SELECT * FROM people;`
	const deep = `CREATE TABLE people (id int, email text) PARTITION BY RANGE (id); CREATE TABLE low PARTITION OF people FOR VALUES FROM (0) TO (100) PARTITION BY RANGE (id);
CREATE TABLE low_1 PARTITION OF low FOR VALUES FROM (0) TO (3); CREATE TABLE low_2 PARTITION OF low FOR VALUES FROM (3) TO (100); INSERT INTO people` + people5
	for name, c := range map[string]struct {
		ddl, table, partition string
		rules                 []masking.Rule
		refused               bool
	}{
		"a table that is masked":            {people, "people", "people_2", []masking.Rule{rule("people.email", "email")}, true},
		"a partition below another one":     {deep, "low", "low_2", []masking.Rule{rule("people.email", "email")}, true},
		"a table that a foreign key fills":  {kids, "kids", "kids_2", []masking.Rule{rule("people.email", "email"), rule("kids.email", "preserve")}, true},
		"a table that keeps all its values": {people + `CREATE TABLE pets (id int PRIMARY KEY, email text); INSERT INTO pets SELECT * FROM people;`, "people", "people_2", []masking.Rule{rule("people.email", "preserve"), rule("pets.email", "email")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			conn, done := openLiveDatabase(t, c.ddl)
			defer done()
			startDetaching(t, conn, c.table, c.partition)
			apply := func(forced bool) (masking.Plan, masking.Result, error) {
				plan := deferredPlan(t, conn, c.rules, forced)
				exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
				require.NoError(t, err)
				res, err := exec.Apply(ctx, conn, plan)
				return plan, res, err
			}
			if !c.refused {
				plan, _, err := apply(false)
				require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
				require.NoError(t, err)
				return
			}
			finish := fmt.Sprintf("ALTER TABLE public.%s DETACH PARTITION public.%s FINALIZE", c.table, c.partition)
			plan := deferredPlan(t, conn, c.rules, false)
			require.Contains(t, masking.DescribeProblems(plan.Problems), finish)

			// The plan can come from before the ALTER, so the run has to answer by itself.
			_, res, err := apply(true)
			require.ErrorContains(t, err, finish)
			require.True(t, res.Refused, "the run stopped after it had started: %s", err)
			require.Equal(t, []string{"2"}, selectAll(t, conn, fmt.Sprintf(email, c.table)), "something was written")
			require.Equal(t, []string{"3"}, selectAll(t, conn, fmt.Sprintf(email, c.partition)))

			// What the message says to do is enough.
			_, err = conn.Exec(ctx, finish)
			require.NoError(t, err)
			c.rules = append(c.rules, rule(c.partition+".email", "email"))
			_, _, err = apply(false)
			require.NoError(t, err)
			require.Equal(t, []string{"0"}, selectAll(t, conn, fmt.Sprintf(email, c.table)))
			require.Equal(t, []string{"0"}, selectAll(t, conn, fmt.Sprintf(email, c.partition)))
		})
	}
}
