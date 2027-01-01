package insights_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

// people is filled like an app that people use. Every name is longer than five letters.
const people = `
CREATE TABLE people (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  email text, name text, plan text, code text, short varchar(40), seen timestamptz, amount int, spare text);
INSERT INTO people (email, name, plan, code, short, seen, amount)
  SELECT 'Private' || n || '@shop.test', 'Private Name ' || n, CASE WHEN n % 2 = 0 THEN 'gold' ELSE 'silver' END, '00' || n, 'short', '2024-01-01 10:00', n
  FROM generate_series(1, 20) n;
CREATE TABLE marks (word text);
INSERT INTO marks SELECT 'w' || n FROM generate_series(1, 20) n;
`

// What common tools write when a type is changed, and what fails when anything holds on to
// the old type.
const (
	status = `CREATE TYPE "Status" AS ENUM ('NEW', 'PAID'); CREATE TABLE jobs (id int PRIMARY KEY, status "Status" NOT NULL DEFAULT 'NEW');
INSERT INTO jobs SELECT n, CASE WHEN n % 2 = 0 THEN 'NEW' ELSE 'PAID' END::"Status" FROM generate_series(1, 20) n`
	prisma = `BEGIN;
CREATE TYPE "Status_new" AS ENUM ('NEW', 'PAID', 'SENT');
ALTER TABLE jobs ALTER COLUMN status DROP DEFAULT;
ALTER TABLE jobs ALTER COLUMN status TYPE "Status_new" USING (status::text::"Status_new");
ALTER TYPE "Status" RENAME TO "Status_old";
ALTER TYPE "Status_new" RENAME TO "Status";
DROP TYPE "Status_old";
COMMIT`
	citext = "CREATE EXTENSION citext; CREATE TABLE logins (id int PRIMARY KEY, mail citext); INSERT INTO logins VALUES (1, 'Private@shop.test')"
	domain = "CREATE DOMAIN short_name AS text; CREATE TABLE pets (id int PRIMARY KEY, name short_name); INSERT INTO pets VALUES (1, 'Private')"
)

// refused collects what the server answered to a statement that failed.
type refused struct{ said []string }

func (*refused) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (r *refused) TraceQueryEnd(_ context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	if d.Err != nil {
		r.said = append(r.said, d.Err.Error())
	}
}

func TestValuesThatAStartChanged(t *testing.T) {
	const oneLess = "DELETE FROM people WHERE id = (SELECT max(id) FROM people)"
	const joined = "CREATE TABLE roles (person int, role int, PRIMARY KEY (person, role)); INSERT INTO roles VALUES (1, 1), (2, 1)"
	const posts = "CREATE TABLE posts (id int PRIMARY KEY, title text); INSERT INTO posts SELECT n, 'Private ' || n FROM generate_series(1, 20) n"
	const typed = `CREATE TABLE typed (id int PRIMARY KEY, price numeric, rate numeric, words text, said json); INSERT INTO typed VALUES (1, 1.5, 1.555, '{"b":1,  "a":2}', '{"b":1,  "a":2}')`
	const refuses = `
CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no %', NEW.name; END $$;
CREATE TRIGGER refuse BEFORE UPDATE ON people FOR EACH ROW EXECUTE FUNCTION refuse()`
	const history = `
CREATE TABLE people_history (person bigint);
CREATE FUNCTION keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN EXECUTE format('INSERT INTO %I VALUES ($1)', TG_TABLE_NAME || '_history') USING NEW.id; RETURN NULL; END $$;
CREATE TRIGGER keep AFTER UPDATE ON people FOR EACH ROW EXECUTE FUNCTION keep()`
	const touch = "UPDATE people SET seen = clock_timestamp(), amount = amount + 1"
	const stamps = `
CREATE FUNCTION stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.seen = clock_timestamp(); NEW.name = btrim(NEW.name); RETURN NEW; END $$;
UPDATE people SET name = name || '  ';
CREATE TRIGGER stamp BEFORE UPDATE ON people FOR EACH ROW EXECUTE FUNCTION stamp()`
	for name, c := range map[string]struct {
		before string // on top of people
		starts [2]string
		change string
		added  string
		kind   string
		says   string // in the finding, or in the notes
	}{
		"nothing": {},
		"a value for all": {change: "UPDATE people SET plan = 'free'",
			kind: insights.RecordRewrite, says: "20 values in column plan of public.people were changed to another value."},
		"one value": {change: "UPDATE people SET amount = 77 WHERE id = 3",
			kind: insights.RecordRewrite, says: "1 value in column amount of public.people was changed to another value."},
		"cut short": {change: "UPDATE people SET name = left(name, 5) WHERE id < 4",
			kind: insights.RecordRewrite, says: "3 values in column name of public.people were changed to another value."},
		"cut by a shorter type": {change: "ALTER TABLE people ALTER name TYPE varchar(5) USING left(name, 5)",
			kind: insights.RecordLoss, says: "20 values in column name of public.people were cut short."},
		"cut into a type that was as short before": {change: "ALTER TABLE people ALTER short TYPE varchar(90); UPDATE people SET short = 'sho'",
			kind: insights.RecordRewrite, says: "20 values in column short of public.people were changed to another value."},
		"cleaned up": {before: "UPDATE people SET code = 'https://shop.test/' WHERE id < 3; UPDATE people SET plan = 'pro_monthly'", change: "UPDATE people SET code = rtrim(code, '/')",
			kind: insights.RecordRewrite, says: "2 values in column code of public.people were changed to another value."},
		"cleaned up, and a type that is long enough": {before: "UPDATE people SET code = 'https://shop.test/' WHERE id < 3", change: "UPDATE people SET code = rtrim(code, '/'); ALTER TABLE people ALTER code TYPE varchar(255)",
			kind: insights.RecordRewrite, says: "2 values in column code of public.people were changed to another value."},
		"cut by a type that is too short for some": {before: "UPDATE people SET code = 'https://shop.test/' WHERE id < 3", change: "ALTER TABLE people ALTER code TYPE varchar(9) USING left(code, 9)",
			kind: insights.RecordLoss, says: "2 values in column code of public.people were cut short."},
		"emptied": {change: "UPDATE people SET short = '' WHERE id < 5",
			kind: insights.RecordLoss, says: "4 values in column short of public.people were emptied."},
		"emptied, while others were filled": {before: "UPDATE people SET spare = 'a' WHERE id < 5", change: "UPDATE people SET spare = CASE WHEN id < 5 THEN NULL ELSE 'a' END",
			kind: insights.RecordLoss, says: "4 values in column spare of public.people were emptied."},
		"fewer different values": {change: "UPDATE people SET email = 'Private' || id % 5 + 1 || '@shop.test' WHERE id > 5",
			kind: insights.RecordRewrite, says: "15 values in column email of public.people were changed to another value."},
		"all in small letters": {change: "UPDATE people SET email = lower(email)",
			kind: insights.RecordRewrite, says: "20 values in column email"},
		"meant": {change: "UPDATE people SET plan = 'free'", added: "-- antifailure: removes records from people because all plans are free now",
			kind: insights.RecordRemoval, says: "says this is intended"},
		"renamed as well": {change: "ALTER TABLE people RENAME plan TO tariff; UPDATE people SET tariff = 'free'",
			kind: insights.RecordRewrite, says: "column plan (now renamed) of public.people"},
		"built again, and cut": {change: "CREATE TABLE fresh (id bigint PRIMARY KEY, name text); INSERT INTO fresh SELECT id, left(name, 5) FROM people; " +
			"ALTER TABLE people DROP email, DROP plan, DROP code, DROP short, DROP seen, DROP amount, DROP spare; DROP TABLE people; ALTER TABLE fresh RENAME TO people",
			kind: insights.RecordRewrite, says: "20 values in column name of public.people were changed to another value."},
		"a new column gets values": {change: "ALTER TABLE people ADD paid bool; UPDATE people SET paid = true"},
		"empty values get filled":  {change: "UPDATE people SET spare = 'new'"},
		"a type that keeps the value": {change: "ALTER TABLE people ALTER amount TYPE numeric(12,2), ALTER name TYPE varchar(90), ALTER seen TYPE timestamptz(3), " +
			"ALTER short TYPE char(60); ALTER TABLE people ADD wide bigint; UPDATE people SET wide = amount; ALTER TABLE people DROP amount; ALTER TABLE people RENAME wide TO amount"},
		"a type that drops a part": {change: "ALTER TABLE people ALTER code TYPE int USING code::int",
			kind: insights.RecordRewrite, says: "20 values in column code"},
		"a type nobody can turn back": {change: "ALTER TABLE people ALTER amount TYPE bytea USING 'a'::bytea",
			says: "Not checked: changed values in column amount of public.people, because the type is another one now."},
		"the old version writes there too": {starts: [2]string{touch, touch}, change: touch},
		"the old version wrote there once": {starts: [2]string{touch, ""}, change: "UPDATE people SET amount = amount + 1",
			kind: insights.RecordRewrite, says: "20 values in column amount"},
		"many more than the old version": {starts: [2]string{"UPDATE people SET plan = plan || 1 WHERE id < 4", "UPDATE people SET plan = 'p' || plan WHERE id < 4"}, change: "UPDATE people SET plan = 'free'",
			kind: insights.RecordRewrite, says: "20 values in column plan"},
		"the old version writes, the new one empties": {starts: [2]string{"UPDATE people SET code = md5(code)", "UPDATE people SET code = md5(code)"}, change: "UPDATE people SET code = ''",
			kind: insights.RecordLoss, says: "20 values in column code of public.people were emptied."},
		"a trigger of the table": {before: stamps, change: "ALTER TABLE people ADD paid bool; UPDATE people SET paid = true",
			says: "Not checked: changed values in column name of public.people, column seen of public.people, because a trigger of the table writes it."},
		"a trigger of the table, and nothing changed": {before: stamps, change: "ALTER TABLE people ADD paid bool"},
		"a trigger of a table with a capital letter": {before: stamps + `; ALTER TABLE people RENAME TO "People"`,
			change: `UPDATE "People" SET amount = amount`,
			says:   "Not checked: changed values in column name of public.\"People\", column seen of public.\"People\", because a trigger of the table writes it."},
		"not what the trigger writes": {before: stamps, change: "ALTER TABLE people DISABLE TRIGGER stamp; UPDATE people SET plan = 'free'",
			kind: insights.RecordRewrite, says: "20 values in column plan of public.people"},
		"a trigger that refuses": {before: refuses, change: "DROP TRIGGER refuse ON people; UPDATE people SET plan = 'free'",
			says: "Not checked: changed values in public.people, because its triggers could not be tried."},
		"a trigger that writes a history": {before: history, change: "UPDATE people SET short = ''",
			kind: insights.RecordLoss, says: "20 values in column short of public.people were emptied."},
		"a key with one more column": {before: posts, change: "ALTER TABLE posts ADD locale text DEFAULT 'en'; ALTER TABLE posts DROP CONSTRAINT posts_pkey, ADD PRIMARY KEY (id, locale); " +
			"INSERT INTO posts SELECT id, '', 'de' FROM posts"},
		"a key with one more column, and other values": {before: posts, change: "ALTER TABLE posts ADD locale text DEFAULT 'en'; ALTER TABLE posts DROP CONSTRAINT posts_pkey, ADD PRIMARY KEY (id, locale); " +
			"INSERT INTO posts SELECT id, '', 'de' FROM posts; UPDATE posts SET title = 'x' WHERE locale = 'en'",
			says: "Not checked: changed values in public.posts, because the primary key is another one now.\nNot checked: lost records in public.posts, because new records could hide a lost one."},
		"the same numbers and the same JSON": {before: typed, change: "ALTER TABLE typed ALTER price TYPE numeric(12,2), ALTER words TYPE jsonb USING words::jsonb, ALTER said TYPE jsonb"},
		"another number": {before: typed, change: "ALTER TABLE typed ALTER price TYPE numeric(12,1), ALTER rate TYPE numeric(12,2)",
			kind: insights.RecordRewrite, says: "1 value in column rate of public.typed was changed to another value."},
		"text that is no JSON": {change: "ALTER TABLE people ALTER name TYPE jsonb USING to_jsonb(name)",
			kind: insights.RecordRewrite, says: "20 values in column name of public.people were changed to another value."},
		"JSON that the new type cannot hold": {before: typed + `; UPDATE typed SET said = '"Private\\u0000"'`, change: "ALTER TABLE typed ALTER said TYPE jsonb USING '1'::jsonb",
			kind: insights.RecordRewrite, says: "1 value in column said of public.typed was changed to another value."},
		"a number that became a word": {change: "ALTER TABLE people ALTER amount TYPE text USING 'Private ' || amount",
			kind: insights.RecordRewrite, says: "20 values in column amount of public.people were changed to another value."},
		"a list of words, as Prisma changes it": {before: status, change: prisma},
		"a word of the list has another name": {before: status, change: strings.Replace(strings.Replace(prisma, "('NEW'", "('FRESH'", 1), "status::text::", "replace(status::text, 'NEW', 'FRESH')::", 1),
			kind: insights.RecordRewrite, says: "10 values in column status of public.jobs were changed to another value."},
		"an extension that is not needed any more": {before: citext, change: "ALTER TABLE logins ALTER mail TYPE text; DROP EXTENSION citext"},
		"a rule for a domain":                      {before: domain, change: "ALTER DOMAIN short_name ADD CONSTRAINT filled CHECK (VALUE <> '')"},
		"another table has the name": {change: "ALTER TABLE people RENAME TO people_old; CREATE TABLE people (id bigint PRIMARY KEY)",
			says: "The old public.people is called public.people_old now, and that one was compared."},
		"emptied, and a record goes at every start": {starts: [2]string{oneLess, oneLess}, change: oneLess + "; UPDATE people SET short = NULL",
			kind: insights.RecordLoss, says: "17 values in column short of public.people were emptied."},
		"no primary key":                      {change: "UPDATE marks SET word = 'x'", says: "Not checked: changed values in public.marks, because there is no primary key."},
		"no primary key, and nothing changed": {change: "ALTER TABLE marks ALTER word TYPE varchar(9); CREATE TABLE fresh AS SELECT * FROM marks ORDER BY word DESC; DROP TABLE marks; ALTER TABLE fresh RENAME TO marks"},
		"no primary key, and one of two is another now": {before: "INSERT INTO marks VALUES ('w1')", change: "UPDATE marks SET word = 'w2' WHERE ctid = (SELECT max(ctid) FROM marks)",
			says: "Not checked: changed values in public.marks, because there is no primary key."},
		"only the keys are new": {change: "ALTER TABLE people ALTER id SET GENERATED BY DEFAULT; UPDATE people SET id = id + 1000"},
		"values exchanged between two records": {before: "CREATE TABLE levels (id int PRIMARY KEY, level text); INSERT INTO levels VALUES (1, 'admin'), (2, 'user')",
			change: "UPDATE levels SET level = CASE id WHEN 1 THEN 'user' ELSE 'admin' END",
			kind:   insights.RecordRewrite, says: "2 values in column level of public.levels were changed to another value."},
		"a record of nothing but keys was replaced": {before: joined, change: "UPDATE roles SET role = 9 WHERE person = 1",
			says: "Not checked: changed values in 1 of the records of public.roles, because no record has their key now."},
		"records of nothing but keys stay": {before: joined, change: "INSERT INTO roles VALUES (3, 1); ALTER TABLE roles ALTER role TYPE bigint"},
		"other keys": {change: "ALTER TABLE people ALTER id SET GENERATED BY DEFAULT; UPDATE people SET id = id + 1000, short = short || 1 WHERE id < 4",
			says: "Not checked: changed values in 3 of the records of public.people, because no record has their key now."},
		"another primary key": {change: "ALTER TABLE people DROP id; ALTER TABLE people ADD id2 serial PRIMARY KEY",
			kind: insights.RecordLoss, says: "column id of public.people is gone"},
		"more records": {change: "INSERT INTO people (email) VALUES ('Private new')"},
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "values")
			defer done()
			ctx := context.Background()
			run := func(sql string) {
				t.Helper()
				if sql != "" {
					_, err := db.watch.Exec(ctx, sql)
					require.NoError(t, err)
				}
			}
			run(people)
			run(c.before)
			cfg, err := pgx.ParseConfig(db.url.Reveal())
			require.NoError(t, err)
			failed := &refused{}
			cfg.Tracer = failed
			conn, err := pgx.ConnectConfig(ctx, cfg)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			values := insights.NewValues(conn)
			base := []*insights.Records{insights.CountForTest(ctx, db.watch)}
			values.Keep(ctx, base[0])
			for _, sql := range c.starts {
				run(sql)
				base = append(base, insights.CountForTest(ctx, db.watch))
				values.Again(ctx, base[len(base)-1])
			}
			values.Triggers(ctx)
			run(c.change)
			after := insights.CountForTest(ctx, db.watch)
			values.Compare(ctx, after)
			r := insights.CompareStarts(base, after, values, strings.Split(c.added, "\n"))
			require.NotContains(t, r.RecordSummary(), "Private")
			require.Empty(t, failed.said, "no statement of ours may fail")
			if c.kind == "" {
				require.Empty(t, r.Records)
				if c.says == "" {
					require.Empty(t, r.RecordNotes)
				} else {
					require.Equal(t, strings.Split(c.says, "\n"), r.RecordNotes)
				}
				return
			}
			require.Len(t, r.Records, 1, "%+v", r.Records)
			require.Equal(t, c.kind, r.Records[0].Kind)
			require.Contains(t, r.Records[0].Detail, c.says)
		})
	}
}

// A project whose tool is recognised is not started again, so the rehearsal looks itself.
func TestRehearsalFindsChangedValues(t *testing.T) {
	db, done := requireDatabase(t, "values_rehearsal")
	defer done()
	_, err := db.watch.Exec(context.Background(), people)
	require.NoError(t, err)
	r := rehearse(t, db, map[string]string{"001_free.sql": "UPDATE people SET plan = 'free';\nALTER TABLE people ALTER name TYPE varchar(5) USING left(name, 5);\nINSERT INTO people (email) VALUES ('Private new');"})
	require.Len(t, r.Records, 2)
	require.Equal(t, insights.RecordLoss, r.Records[0].Kind)
	require.Contains(t, r.Records[0].Detail, "20 values in column name of public.people were cut short.")
	require.Equal(t, insights.RecordRewrite, r.Records[1].Kind)
	require.Len(t, r.Statements, 3, "what the comparison does is no statement of the migration")
}

// A table that takes too long is looked at in part, and that is said.
func TestValuesOfALargeTable(t *testing.T) {
	db, done := requireDatabase(t, "values_large")
	defer done()
	ctx := context.Background()
	values := insights.NewValues(db.conn)
	values.CopyInTime(time.Millisecond, 10)
	before := insights.CountForTest(ctx, db.watch)
	values.Keep(ctx, before)
	_, err := db.watch.Exec(ctx, "UPDATE orders SET status = 'x'")
	require.NoError(t, err)
	after := insights.CountForTest(ctx, db.watch)
	values.Compare(ctx, after)
	r := insights.CompareStarts([]*insights.Records{before}, after, values, nil)
	require.Len(t, r.Records, 1, "%q", r.RecordNotes)
	require.Contains(t, r.Records[0].Detail, "10 values in column status of public.orders were changed")
	require.Contains(t, r.RecordNotes, "Only the first 10 of 50000 records of public.orders were looked at for changed values.")
}

// ends collects the time limit that each COMMIT and ROLLBACK of a working transaction has.
type ends struct {
	t     *testing.T
	limit map[string][]string
}

func (e *ends) TraceQueryStart(ctx context.Context, conn *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if (d.SQL == "commit" || d.SQL == "rollback") && conn.PgConn().TxStatus() == 'T' {
		got, err := conn.PgConn().Exec(ctx, "SHOW statement_timeout").ReadAll()
		require.NoError(e.t, err)
		e.limit[d.SQL] = append(e.limit[d.SQL], string(got[0].Rows[0][0]))
	}
	return ctx
}

func (*ends) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A COMMIT or a ROLLBACK that runs out of time costs the connection, and with it the copies
// of all tables.
func TestTheEndOfACopyHasNoTimeLimit(t *testing.T) {
	db, done := requireDatabase(t, "values_ends")
	defer done()
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(db.url.Reveal())
	require.NoError(t, err)
	seen := &ends{t: t, limit: map[string][]string{}}
	cfg.Tracer = seen
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	values := insights.NewValues(conn)
	values.Keep(ctx, insights.CountForTest(ctx, db.watch))
	values.Compare(ctx, insights.CountForTest(ctx, db.watch))
	require.Equal(t, []string{"0", "0", "0"}, seen.limit["commit"], "the function and the copies of two tables")
	require.Equal(t, []string{"0", "0"}, seen.limit["rollback"], "the comparisons of two tables")
}

// A migration must be able to drop what the old columns were made of, also while the copies
// for the comparison are there.
func TestRehearsalLetsGoOfTheOldTypes(t *testing.T) {
	for name, c := range map[string][2]string{
		"enum":      {status, prisma + ";"},
		"extension": {citext, "ALTER TABLE logins ALTER mail TYPE text; DROP EXTENSION citext;"},
		"domain":    {domain, "ALTER DOMAIN short_name ADD CONSTRAINT filled CHECK (VALUE <> '');"},
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "values_types")
			defer done()
			_, err := db.watch.Exec(context.Background(), c[0])
			require.NoError(t, err)
			r := rehearse(t, db, map[string]string{"001_change.sql": c[1]})
			require.False(t, r.Failed, r.Error)
			require.Empty(t, r.RecordSummary())
		})
	}
}

// A table that is written grows, and then its queries look slower than before.
func TestTriggersAreTriedOnACopy(t *testing.T) {
	db, done := requireDatabase(t, "values_triggers")
	defer done()
	ctx := context.Background()
	_, err := db.watch.Exec(ctx, `CREATE FUNCTION stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.note = 'stamped'; RETURN NEW; END $$;
CREATE TRIGGER stamp BEFORE UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION stamp()`)
	require.NoError(t, err)
	size := func() (n int64) {
		require.NoError(t, db.watch.QueryRow(ctx, "SELECT pg_total_relation_size('orders')").Scan(&n))
		return n
	}
	was := size()
	values := insights.NewValues(db.conn)
	before := insights.CountForTest(ctx, db.watch)
	values.Keep(ctx, before)
	values.Triggers(ctx)
	require.Equal(t, was, size())
	_, err = db.watch.Exec(ctx, "UPDATE orders SET total_cents = total_cents WHERE id < 9")
	require.NoError(t, err)
	after := insights.CountForTest(ctx, db.watch)
	values.Compare(ctx, after)
	r := insights.CompareStarts([]*insights.Records{before}, after, values, nil)
	require.Empty(t, r.Records)
	require.Equal(t, []string{"Not checked: changed values in column note of public.orders, because a trigger of the table writes it."}, r.RecordNotes)
}

func TestTriggersInTheRehearsal(t *testing.T) {
	db, done := requireDatabase(t, "values_rehearsal_triggers")
	defer done()
	_, err := db.watch.Exec(context.Background(), `CREATE FUNCTION stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.note = 'stamped'; RETURN NEW; END $$;
CREATE TRIGGER stamp BEFORE UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION stamp()`)
	require.NoError(t, err)
	r := rehearse(t, db, map[string]string{"001_touch.sql": "UPDATE orders SET total_cents = total_cents WHERE id < 9;"})
	require.Empty(t, r.Records)
	require.Equal(t, []string{"Not checked: changed values in column note of public.orders, because a trigger of the table writes it."}, r.RecordNotes)
}

// Two casts for each value took so long on a large table that nothing in it was compared.
func TestNewJSONIsCastOnce(t *testing.T) {
	db, done := requireDatabase(t, "values_json")
	defer done()
	ctx := context.Background()
	_, err := db.conn.Exec(ctx, `SET track_functions = 'all'; CREATE TABLE words (id int PRIMARY KEY, said text); INSERT INTO words SELECT n, '{"b":1,  "a":2}' FROM generate_series(1, 20) n`)
	require.NoError(t, err)
	values := insights.NewValues(db.conn)
	before := insights.CountForTest(ctx, db.watch)
	values.Keep(ctx, before)
	_, err = db.watch.Exec(ctx, "ALTER TABLE words ALTER said TYPE jsonb USING said::jsonb")
	require.NoError(t, err)
	after := insights.CountForTest(ctx, db.watch)
	values.Compare(ctx, after)
	require.Empty(t, insights.CompareStarts([]*insights.Records{before}, after, values, nil).RecordSummary())
	_, err = db.conn.Exec(ctx, "SELECT pg_stat_force_next_flush()")
	require.NoError(t, err)
	var calls int
	require.NoError(t, db.conn.QueryRow(ctx, "SELECT pg_stat_get_function_calls('pg_temp.af_cast'::regproc)").Scan(&calls))
	require.Equal(t, 20, calls)
}
