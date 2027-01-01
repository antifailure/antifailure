package insights_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

// oldSeed is a seed as apps have them: ids, tokens and times are new in every run. The
// posts name their author without a foreign key, and the orders have one.
const oldSeed = `
CREATE TYPE state AS ENUM ('open','paid');
CREATE TYPE mood AS ENUM ('happy','calm','tired','angry');
CREATE TABLE users (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), name text, role text DEFAULT 'member', token text, settings jsonb, expires timestamptz, seen timestamptz, mood mood);
CREATE TABLE posts (id uuid DEFAULT gen_random_uuid(), author uuid, title text, at timestamptz);
CREATE TABLE orders (id serial PRIMARY KEY, buyer uuid REFERENCES users, price numeric, tip int, state state);
CREATE FUNCTION vat(numeric) RETURNS numeric LANGUAGE sql AS 'SELECT $1 * 0.2';
CREATE SCHEMA back;
CREATE TABLE plans (name text, price int);
CREATE TABLE marks ();
INSERT INTO marks DEFAULT VALUES;
INSERT INTO plans VALUES ('small',1),('big',2);
CREATE MATERIALIZED VIEW totals AS SELECT 1 AS one;
INSERT INTO users (name,role,token,settings,expires,seen,mood) SELECT 'planted '||i, CASE WHEN i=1 THEN 'admin' ELSE 'member' END,
  md5(random()::text), jsonb_build_object('made', now(), 'key', md5(random()::text)), now()+interval '30 days'*(i%3+1), now()-random()*interval '20 days', (ARRAY['happy','calm','tired'])[1+floor(random()*3)]::mood FROM generate_series(1,600) i;
INSERT INTO posts (author,title,at) SELECT u.id, 'post '||i, now()-i*interval '1 hour' FROM generate_series(1,300) i JOIN users u ON u.name='planted '||(i%7+1);
INSERT INTO orders (buyer,price,tip,state) SELECT u.id, i*10, 5+floor(random()*1000), 'paid' FROM generate_series(1,200) i JOIN users u ON u.name='planted '||(i%5+1);
`

// seededCopies runs three seeds, each in a database of its own. The last one is that of
// the change, and it ran ago before the others.
func seededCopies(t *testing.T, seeds [3]string, ago time.Duration) ([2]insights.SeededCopy, insights.SeededCopy) {
	t.Helper()
	if shared.skip != "" {
		t.Skip("skipped: " + shared.skip)
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, shared.url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close(ctx) })
	var out [3]insights.SeededCopy
	for i, seed := range seeds {
		name := fmt.Sprintf("af_same_data_%d", i)
		_, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		require.NoError(t, err)
		_, err = admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template0")
		require.NoError(t, err)
		conn, err := pgx.Connect(ctx, databaseURL(name))
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = conn.Close(ctx)
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		})
		began := time.Now()
		_, err = conn.Exec(ctx, seed)
		require.NoError(t, err)
		out[i] = insights.SeededCopy{Conn: conn, Seeded: time.Now(), Took: time.Since(began)}
	}
	if strings.HasPrefix(seeds[0], oldSeed) && strings.HasPrefix(seeds[1], oldSeed) && sameMoods(t, out[0].Conn, out[1].Conn) {
		return seededCopies(t, seeds, ago)
	}
	out[2].Seeded = out[2].Seeded.Add(-ago)
	return [2]insights.SeededCopy{out[0], out[1]}, out[2]
}

// sameMoods is whether chance gave each mood to as many users in both copies, which it
// does once in about 1,500 times. Then the column looks as if chance had no part in it,
// and the comparison says that it cannot tell.
func sameMoods(t *testing.T, a, b *pgx.Conn) bool {
	t.Helper()
	var counts [2]string
	for i, conn := range []*pgx.Conn{a, b} {
		require.NoError(t, conn.QueryRow(context.Background(),
			"SELECT string_agg(mood||' '||n, ',' ORDER BY mood) FROM (SELECT mood, count(*) n FROM users GROUP BY mood) m").Scan(&counts[i]))
	}
	return counts[0] == counts[1]
}

func compareSeeds(t *testing.T, old, now string) insights.SameData {
	t.Helper()
	a, b := seededCopies(t, [3]string{old, old, now}, 0)
	got := insights.CompareSeeds(context.Background(), a, b)
	said, err := json.Marshal(got)
	require.NoError(t, err)
	for _, value := range []string{"planted", "member", "happy", "SELECT", "secretword"} {
		require.NotContains(t, string(said), value, "a value of the database is said")
	}
	return got
}

func TestCompareSeeds_TheSameSeedIsTheSame(t *testing.T) {
	got := compareSeeds(t, oldSeed, oldSeed)
	require.Empty(t, got.Unread)
	require.Empty(t, got.Differs)
	require.True(t, got.Same())
	for _, name := range []string{"id", "token", "settings", "expires", "seen", "mood"} {
		require.Contains(t, got.LeftOut, "public.users."+name)
	}
	require.NotContains(t, got.LeftOut, "public.users.role")
	require.NotContains(t, got.LeftOut, "public.orders.price")
}

// The time 12:00:00.120000 is written as 12:00:00.12, so how long it is says nothing.
func TestCompareSeeds_TheZerosOfATimeAreNoDifference(t *testing.T) {
	const seed = `CREATE TABLE t (made jsonb); INSERT INTO t SELECT jsonb_build_object('at', date_trunc('second', now()) + interval '0.%s seconds');`
	a, b := seededCopies(t, [3]string{fmt.Sprintf(seed, "123456"), fmt.Sprintf(seed, "654321"), fmt.Sprintf(seed, "12")}, 0)
	require.True(t, insights.CompareSeeds(context.Background(), a, b).Same())
}

// One random hash in a few million has no letter in it.
func TestCompareSeeds_AHashOfDigitsAlone(t *testing.T) {
	const digits = `UPDATE users SET token=translate(md5(random()::text),'abcdef','012345'), settings=settings||jsonb_build_object('key', translate(md5(random()::text),'abcdef','012345')) WHERE name='planted 3'`
	got := compareSeeds(t, oldSeed, oldSeed+digits)
	require.True(t, got.Same(), "%+v", got)
}

// A seed can run long after the other two.
func TestCompareSeeds_AnOlderCopyIsTheSame(t *testing.T) {
	earlier := strings.ReplaceAll(oldSeed, "now()", "(now()-interval '3 hours')")
	old, now := seededCopies(t, [3]string{oldSeed, oldSeed, earlier}, 3*time.Hour)
	got := insights.CompareSeeds(context.Background(), old, now)
	require.True(t, got.Same(), "%+v", got)
	now.Seeded = now.Seeded.Add(3 * time.Hour)
	require.False(t, insights.CompareSeeds(context.Background(), old, now).Same(), "every time moved by three hours")
}

// How long the seed of the change runs is up to the change. So a seed that was held up is
// never called the same. It is said that running again may tell.
func TestCompareSeeds_ASeedThatWasHeldUpHasToRunAgain(t *testing.T) {
	const heldUp = 40 * time.Second
	old, now := seededCopies(t, [3]string{oldSeed, oldSeed, oldSeed}, 0)
	require.False(t, insights.CompareSeeds(context.Background(), old, now).HeldUp, "nothing differs")
	now.Seeded, now.Took = now.Seeded.Add(heldUp), now.Took+heldUp
	got := insights.CompareSeeds(context.Background(), old, now)
	require.False(t, got.Same(), "%+v", got)
	require.True(t, got.HeldUp, "%+v", got)
	require.Contains(t, got.How, "the times in expires of public.users")

	late, soon := old, now
	for i := range late {
		late[i].Seeded, late[i].Took = late[i].Seeded.Add(heldUp), late[i].Took+heldUp
	}
	soon.Seeded, soon.Took = soon.Seeded.Add(-heldUp), soon.Took-heldUp
	got = insights.CompareSeeds(context.Background(), late, soon)
	require.True(t, got.Same(), "the old seeds were held up: %+v", got)

	const lately = `CREATE TABLE visits (n int, at timestamptz); INSERT INTO visits SELECT i, now()-random()*interval '1 minute' FROM generate_series(1,600) i;`
	random, held := seededCopies(t, [3]string{lately, lately, lately}, 0)
	held.Seeded, held.Took = held.Seeded.Add(heldUp), held.Took+heldUp
	got = insights.CompareSeeds(context.Background(), random, held)
	require.False(t, got.Same(), "random times: %+v", got)
	require.True(t, got.HeldUp, "random times: %+v", got)
}

func TestCompareSeeds_TimesThatMovedByMoreThanTheSeedRan(t *testing.T) {
	const heldUp = 40 * time.Second
	old, now := seededCopies(t, [3]string{oldSeed, oldSeed, oldSeed}, 0)
	now.Seeded = now.Seeded.Add(heldUp)
	got := insights.CompareSeeds(context.Background(), old, now)
	require.False(t, got.Same(), "the times moved by more than the seed ran")
	require.False(t, got.HeldUp, "running again cannot help")
	require.Contains(t, got.How, "the times in expires of public.users")
}

// A difference that being held up does not explain is said at once, and nothing runs again
// for it. A time moved by 80 seconds is still 40 newer at the end, and no row gets newer by
// being held up.
func TestCompareSeeds_ASeedThatWasHeldUpHidesNothing(t *testing.T) {
	const heldUp = 40 * time.Second
	for name, c := range map[string]struct{ add, how string }{
		"a role":                 {"UPDATE users SET role='owner' WHERE name='planted 9'", "the values in role of public.users"},
		"a price":                {"UPDATE orders SET price=0 WHERE price=70", "the values in price of public.orders"},
		"a row less":             {"DELETE FROM posts WHERE title='post 8'", "the number of rows of public.posts"},
		"one expiry of many":     {"UPDATE users SET expires=expires-interval '10 minutes' WHERE name='planted 77'", "the times in expires of public.users"},
		"an expiry a bit later":  {"UPDATE users SET expires=expires+interval '80 seconds' WHERE name='planted 77'", "the times in expires of public.users"},
		"a random time to come":  {"UPDATE users SET seen=now()+interval '80 seconds' WHERE name='planted 3'", "the random times in seen of public.users"},
		"a random time too late": {"UPDATE users SET seen=now()+interval '10 minutes' WHERE name='planted 3'", "the random times in seen of public.users"},
	} {
		t.Run(name, func(t *testing.T) {
			old, now := seededCopies(t, [3]string{oldSeed, oldSeed, oldSeed + c.add}, 0)
			now.Seeded, now.Took = now.Seeded.Add(heldUp), now.Took+heldUp
			got := insights.CompareSeeds(context.Background(), old, now)
			require.Empty(t, got.Unread)
			require.False(t, got.Same())
			require.False(t, got.HeldUp, "%+v", got)
			require.Contains(t, got.How, c.how)
		})
	}
}

// Each of these is a way in which a defect of the change could pass as an old one.
func TestCompareSeeds_WhatTheChangeDoesToTheDataIsSeen(t *testing.T) {
	const users, posts, orders = "public.users", "public.posts", "public.orders"
	for name, c := range map[string]struct{ add, where string }{
		"a role":                              {"UPDATE users SET role='owner' WHERE name='planted 9'", users},
		"two roles that change places":        {"UPDATE users SET role=CASE name WHEN 'planted 1' THEN 'member' ELSE 'admin' END WHERE name IN ('planted 1','planted 2')", users},
		"a price":                             {"UPDATE orders SET price=0 WHERE price=70", orders},
		"two prices that change places":       {"UPDATE plans SET price=3-price", "public.plans"},
		"no word where chance chose one":      {"UPDATE users SET mood=NULL WHERE name='planted 3'", users},
		"a row without columns":               {"INSERT INTO marks DEFAULT VALUES", "public.marks"},
		"a row less":                          {"DELETE FROM posts WHERE title='post 8'", posts},
		"a row more":                          {"INSERT INTO posts (title) VALUES ('secretword')", posts},
		"a new column with a default":         {"ALTER TABLE users ADD COLUMN plan text DEFAULT 'free'", users},
		"a new default":                       {"ALTER TABLE users ALTER COLUMN role SET DEFAULT 'guest'", users},
		"another type":                        {"ALTER TABLE orders ALTER COLUMN price TYPE float8", orders},
		"a new table":                         {"CREATE TABLE extra (id int)", "public.extra"},
		"an index":                            {"CREATE UNIQUE INDEX ON posts (id)", posts},
		"a policy":                            {"CREATE POLICY own ON users USING (role='secretword')", users},
		"a trigger":                           {"CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NULL; END'; CREATE TRIGGER t BEFORE INSERT ON users FOR EACH ROW EXECUTE FUNCTION f()", users},
		"a function":                          {"CREATE OR REPLACE FUNCTION vat(numeric) RETURNS numeric LANGUAGE sql AS 'SELECT 0.0'", "function public.vat"},
		"a word of an enum":                   {"ALTER TYPE state ADD VALUE 'lost'", "type public.state"},
		"a right":                             {"GRANT SELECT ON users TO PUBLIC", users},
		"another owner":                       {"ALTER TABLE users OWNER TO pg_monitor", users},
		"another owner of a function":         {"ALTER FUNCTION vat(numeric) OWNER TO pg_monitor", "function public.vat"},
		"another owner of a type":             {"ALTER TYPE state OWNER TO pg_monitor", "type public.state"},
		"another owner of a schema":           {"ALTER SCHEMA back OWNER TO pg_monitor", "schema back"},
		"a default right":                     {"ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC", "the default rights"},
		"a setting of a role":                 {"DO $$ BEGIN EXECUTE format('ALTER ROLE %I IN DATABASE %I SET row_security=off', current_user, current_database()); END $$", "the settings of the database"},
		"every expiry in the past":            {"UPDATE users SET expires=expires-interval '1 year'", users},
		"one expiry of many":                  {"UPDATE users SET expires=expires-interval '40 days' WHERE name='planted 77'", users},
		"one time a day later":                {"UPDATE posts SET at=at+interval '1 day' WHERE title='post 200'", posts},
		"a random time in the future":         {"UPDATE users SET seen=now()+interval '1 hour' WHERE name='planted 3'", users},
		"a random time long ago":              {"UPDATE users SET seen='2001-01-01' WHERE name='planted 3'", users},
		"no time":                             {"UPDATE users SET seen=NULL WHERE name='planted 3'", users},
		"a time inside a document":            {"UPDATE users SET settings=settings||jsonb_build_object('made', now()-interval '2 years') WHERE name='planted 3'", users},
		"no token":                            {"UPDATE users SET token=NULL WHERE name='planted 3'", users},
		"an empty token":                      {"UPDATE users SET token='' WHERE name='planted 3'", users},
		"a longer token":                      {"UPDATE users SET token=token||token WHERE name='planted 3'", users},
		"a token of another kind":             {"UPDATE users SET token='<secretword>'||left(token,20) WHERE name='planted 3'", users},
		"a word that chance never chose":      {"UPDATE users SET mood='angry' WHERE name='planted 3'", users},
		"a random number below zero":          {"UPDATE orders SET tip=-1 WHERE price=70", orders},
		"no tip where all have one":           {"UPDATE orders SET tip=0 WHERE price=70", orders},
		"a random number far too large":       {"UPDATE orders SET tip=900000 WHERE price=70", orders},
		"another author, without foreign key": {"UPDATE posts SET author=(SELECT id FROM users WHERE name='planted 8') WHERE title='post 8'", posts},
		"no author":                           {"UPDATE posts SET author=NULL WHERE title='post 8'", posts},
		"an author who is not there":          {"UPDATE posts p SET author=n.id FROM (SELECT author,gen_random_uuid() id FROM (SELECT DISTINCT author FROM posts) d) n WHERE n.author=p.author", "which rows belong together"},
		"another buyer, by foreign key":       {"UPDATE orders SET buyer=(SELECT id FROM users WHERE name='planted 8') WHERE price=70", orders},
	} {
		t.Run(name, func(t *testing.T) {
			got := compareSeeds(t, oldSeed, oldSeed+c.add)
			require.Empty(t, got.Unread)
			require.False(t, got.Same())
			require.Contains(t, got.Differs, c.where)
		})
	}
}

// Rows written side by side get their numbers in any order.
func TestCompareSeeds_NumbersInAnyOrder(t *testing.T) {
	const seed = `CREATE TABLE people (id serial PRIMARY KEY, name text, stock int);
CREATE TABLE pets (id serial PRIMARY KEY, owner int REFERENCES people, name text);
INSERT INTO people (name,stock) SELECT 'p'||i,i FROM generate_series(1,80) i ORDER BY random();
INSERT INTO pets (owner,name) SELECT p.id,'pet of '||p.name FROM people p ORDER BY random();`
	require.True(t, compareSeeds(t, seed, seed).Same())
	got := compareSeeds(t, seed, seed+`UPDATE pets SET owner=CASE owner WHEN 1 THEN 2 ELSE 1 END WHERE owner IN (1,2)`)
	require.Equal(t, []string{"public.pets"}, got.Differs)
	// An amount is no number of a row.
	got = compareSeeds(t, seed, seed+`UPDATE people SET stock=81-stock`)
	require.Equal(t, []string{"public.people"}, got.Differs)
}

func TestCompareSeeds_InDoubtThereIsNoAnswer(t *testing.T) {
	for name, c := range map[string]struct{ seed, says string }{
		"a random number of rows":    {"CREATE TABLE t (id int); INSERT INTO t SELECT i FROM generate_series(1,(random()*1000000)::int) i", "a different number of rows in public.t"},
		"values dealt out":           {"CREATE TABLE t (id text, w text); INSERT INTO t SELECT a.i, b.i FROM (SELECT i, row_number() OVER () n FROM generate_series(1,99) i) a JOIN (SELECT i, row_number() OVER (ORDER BY random()) n FROM generate_series(1,99) i) b USING (n)", "into different rows"},
		"numbers the seed deals out": {"CREATE TABLE t (id int, w text); INSERT INTO t SELECT row_number() OVER (ORDER BY random()), i FROM generate_series(1,99) i", "into different rows"},
		"a short code in a document": {"CREATE TABLE t (d jsonb); INSERT INTO t SELECT jsonb_build_object('role','admin','code',floor(random()*1000000000))", "different words into public.t.d"},
		"more keys than are read":    {"CREATE TABLE t (w text); INSERT INTO t SELECT md5(random()::text) FROM generate_series(1,100000)", "public.t.w holds too many values"},
		"an aggregate":               {"CREATE AGGREGATE total(int) (sfunc=int4pl, stype=int)", "an aggregate function of its own"},
		"a random table":             {"DO $$ BEGIN EXECUTE format('CREATE TABLE %I (id int)', 't'||floor(random()*1000000000)); END $$", "did not make the same"},
		"a large object":             {"SELECT lo_from_bytea(0, 'x')", "large objects"},
		"a row that cannot be read": {"CREATE TABLE t (id int); INSERT INTO t VALUES (1); CREATE FUNCTION bad(int) RETURNS int IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RETURN $1; END'; " +
			"CREATE MATERIALIZED VIEW v AS SELECT id FROM t WITH NO DATA", "public.v could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			got := compareSeeds(t, c.seed, c.seed)
			require.Contains(t, got.Unread, c.says)
			require.False(t, got.Same())
		})
	}
	// These are fixed. When chance chooses 99 times among three words, two runs have each
	// word equally often once in 240 times, and then the column looks like a fixed one.
	t.Run("words of chance", func(t *testing.T) {
		const words = "CREATE TABLE t (w text); INSERT INTO t VALUES "
		old, now := seededCopies(t, [3]string{words + "('happy'),('calm'),('calm')", words + "('tired'),('happy'),('happy')", words + "('calm'),('tired'),('happy')"}, 0)
		got := insights.CompareSeeds(t.Context(), old, now)
		require.Contains(t, got.Unread, "different words into public.t.w")
		require.False(t, got.Same())
	})
	old, now := seededCopies(t, [3]string{oldSeed, oldSeed, oldSeed}, 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	got := insights.CompareSeeds(ctx, old, now)
	require.NotEmpty(t, got.Unread)
	require.False(t, got.Same())
}

// An account beside the rows that are there already. Its id is new in every run, and most
// ids are not, which is no list that an id is chosen from.
func TestCompareSeeds_RowsThatCameWithTheCopy(t *testing.T) {
	const table = "CREATE TABLE t (id text, made timestamptz); INSERT INTO t SELECT md5(i::text), '2026-01-01' FROM generate_series(1,50) i;"
	for name, c := range map[string]struct {
		now  string
		same bool
	}{
		"the same":     {"INSERT INTO t VALUES (md5(random()::text), now())", true},
		"another kind": {"INSERT INTO t VALUES ('shop:' || md5(random()::text), now())", false},
		"another time": {"INSERT INTO t VALUES (md5(random()::text), '2026-01-02')", false},
	} {
		t.Run(name, func(t *testing.T) {
			old, now := seededCopies(t, [3]string{table, table, table}, 0)
			sides := []*insights.SeededCopy{&old[0], &old[1], &now}
			for i, side := range sides {
				var after int64
				require.NoError(t, side.Conn.QueryRow(t.Context(), "SELECT pg_snapshot_xmax(pg_current_snapshot())::text::bigint").Scan(&after))
				command := "INSERT INTO t VALUES (md5(random()::text), now())"
				if i == 2 {
					command = c.now
				}
				_, err := side.Conn.Exec(t.Context(), command)
				require.NoError(t, err)
				side.Seeded, side.After = time.Now(), uint32(after)
			}
			got := insights.CompareSeeds(t.Context(), old, now)
			require.Empty(t, got.Unread)
			require.Equal(t, c.same, got.Same(), "%+v", got)
		})
	}
}

// A text that is new in every run has parts that are not, and they decide what a user sees.
func TestCompareSeeds_WhatStandsBesideSomethingNew(t *testing.T) {
	const (
		plan  = `SELECT jsonb_build_object('seats',5,'createdAt',now(),'trialEndsAt',now()+interval '14 days')::text`
		role  = `SELECT 'admin '||gen_random_uuid()`
		key   = `SELECT 'live 0123456789abcdef0123456789abcdef '||now()`
		login = `SELECT '{"hash":"$2b$12$'||translate(encode(sha512(random()::text::bytea),'base64'),E'+\n=','./')||'","api":"'||translate(encode(sha256(random()::text::bytea),'base64'),'+/=','-_')||'"}'`
	)
	for name, c := range map[string]struct {
		old, now string
		same     bool
	}{
		"a plan":                    {plan, plan, true},
		"no seats":                  {plan, strings.Replace(plan, "5", "0", 1), false},
		"a trial that is over":      {plan, strings.Replace(plan, "now()+", "now()-", 1), false},
		"a role":                    {role, role, true},
		"another role":              {role, strings.Replace(role, "admin", "owner", 1), false},
		"a key":                     {key, key, true},
		"another key":               {key, strings.Replace(key, "0123", "3210", 1), false},
		"a hash of a password":      {login, login, true},
		"another sort of hash":      {login, strings.Replace(login, "$12$", "$04$", 1), false},
		"another name for the hash": {login, strings.Replace(login, "api", "app", 1), false},
	} {
		t.Run(name, func(t *testing.T) {
			got := compareSeeds(t, "CREATE TABLE t AS "+c.old+" AS v", "CREATE TABLE t AS "+c.now+" AS v")
			require.Empty(t, got.Unread)
			require.Equal(t, c.same, got.Same(), "%+v", got)
		})
	}
}

// Random tokens often have no digit. These are fixed, so that no run of this test is lucky.
func TestCompareSeeds_ATokenOfLettersAlone(t *testing.T) {
	const (
		ids     = `CREATE TABLE t AS SELECT v FROM (VALUES ('%s'),('%s'),('%s')) l(v)`
		beside  = `CREATE TABLE t AS SELECT '{"job":"%s","id":"%s"}' v`
		named   = `CREATE TABLE t AS SELECT * FROM (VALUES ('one','%s'),('two','%s')) l(n,v)`
		login   = `CREATE TABLE t AS SELECT '{"hash":"$2b$12$%s","api":"%s"}' v`
		many    = `CREATE TABLE t AS SELECT translate(md5(i||'%s'),'0123456789abcdef','bqxjvwkzfcgyhpmd') v FROM generate_series(1,%s) i`
		manyIDs = `CREATE TABLE t AS SELECT left(translate(md5(i||'%s'),'0123456789abcdef','bqxjvwkzfcgyhpmd'),21) v FROM generate_series(1,20) i UNION ALL SELECT '%s'`
		mixedA  = "NqVwYS-VPHb-DXpPdkhxE"
		mixedB  = "pyIgKpaUnArlXykWZeiNN"
		mixedC  = "tbxAkjqevt_MLaMRTvetw"
		digits  = "V1StGXR8_Z5jdHi6B-myT"
		digitsB = "x7Kq_2mPzR9sLw4nTb-Vc"
		lowerA  = "tixjpinakjpjepadvtohj"
		lowerB  = "bzemaprrihpzbhpiexjjp"
		lowerC  = "tpqutxdayejjrwktjxqao"
		lowerD  = "llvxsebairovdvrganyzn"
		// Fewer capitals than chance gives most ids.
		fewer = "tarbKtzwPesRfgkdhalxt"
		// Half of its pairs are such as words have.
		like  = "prsohseiaraxmehpvwbaa"
		hash  = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY"
		keyA  = "DgLVXZxscBfnvGNxjvrSIftRutlZfOjUStEkUdfMIzc"
		keyB  = "ErsEzjhy_IlOFvlfFrGYJGxeYYXwSLQcWtxJTQr-FqX"
		key9  = "9gLVXZxscBfnvGNxjvrSIftRutlZfOjUStEkUdfMIz4"
		camel = "sendWelcomeMessageToNewUser"
	)
	old, now := seededCopies(t, [3]string{"SELECT 1", "SELECT 1", "SELECT 1"}, 0)
	set := func(of string, with ...any) string { return fmt.Sprintf(of, with...) }
	for name, c := range map[string]struct {
		a, b, now string
		same      bool
		unread    string
	}{
		"in the first old run":       {a: set(ids, mixedA, digits, "x"), b: set(ids, digitsB, digits, "x"), now: set(ids, digitsB, digits, "x"), same: true},
		"in the second old run":      {a: set(ids, digits, digitsB, "x"), b: set(ids, digits, mixedA, "x"), now: set(ids, digitsB, digits, "x"), same: true},
		"after the change":           {a: set(ids, digits, "", ""), b: set(ids, digitsB, "", ""), now: set(ids, mixedC, "", ""), same: true},
		"in every run":               {a: set(ids, mixedA, "", ""), b: set(ids, mixedB, "", ""), now: set(ids, mixedC, "", ""), same: true},
		"a key in the first run":     {a: set(login, hash, keyA), b: set(login, "c"+hash[1:], key9), now: set(login, "d"+hash[1:], key9), same: true},
		"a key after the change":     {a: set(login, hash, key9), b: set(login, "c"+hash[1:], "8"+key9[1:]), now: set(login, "d"+hash[1:], keyB), same: true},
		"small letters":              {a: set(ids, lowerA, "", ""), b: set(ids, lowerB, "", ""), now: set(ids, lowerC, "", ""), same: true},
		"capitals":                   {a: set(ids, strings.ToUpper(lowerA), "", ""), b: set(ids, strings.ToUpper(lowerB), "", ""), now: set(ids, strings.ToUpper(lowerC), "", ""), same: true},
		"sixteen letters":            {a: set(ids, "u_dkstrkvsmnnhpjpw", "", ""), b: set(ids, "u_zbhpqxjjpbzmfprr", "", ""), now: set(ids, "u_tpqxtxdjyjjrwktj", "", ""), same: true},
		"like a word":                {a: set(ids, like, "", ""), b: set(ids, lowerB, "", ""), now: set(ids, lowerC, "", ""), unread: "different words into public.t.v"},
		"like a word, among others":  {a: set(manyIDs, "a", like), b: set(manyIDs, "b", lowerA), now: set(manyIDs, "c", lowerB), same: true},
		"like a name, among others":  {a: set(ids, digits, "", ""), b: set(ids, digitsB, "", ""), now: set(ids, fewer, "", ""), same: true},
		"like a name, alone":         {a: set(ids, fewer, "", ""), b: set(ids, digits, "", ""), now: set(ids, digitsB, "", ""), unread: "different words into public.t.v"},
		"a name for a token":         {a: set(ids, digits+"abcdef", "", ""), b: set(ids, digitsB+"abcdef", "", ""), now: set(ids, camel, "", "")},
		"names that chance chose":    {a: set(ids, "SubjectPublicKeyInfo", "", ""), b: set(ids, "analyticsSubjectDays", "", ""), now: set(ids, "invoiceSubscriptionOf", "", ""), unread: "different words into public.t.v"},
		"more like words than not":   {a: set(ids, "qzxvbnmkwrtpsdfghjklz", like, "ktgocelcunotqumfgepfv"), b: set(ids, lowerA, lowerB, lowerC), now: set(ids, lowerA, lowerB, lowerC), unread: "different words into public.t.v"},
		"single letters":             {a: set(ids, "QX-W-e-R-T-Y-U-I-O-PQ", "", ""), b: set(ids, "ZX-c-V-B-N-M-L-K-J-HQ", "", ""), now: set(ids, "AQ-d-F-G-H-J-K-L-Q-WQ", "", ""), unread: "different words into public.t.v"},
		"like one, of other length":  {a: set(manyIDs, "a", like+"q"), b: set(manyIDs, "b", lowerA+"q"), now: set(manyIDs, "c", lowerB+"q"), unread: "different words into public.t.v"},
		"no more than are looked at": {a: set(many, "a", "500"), b: set(many, "b", "500"), now: set(many, "c", "500"), same: true},
		"more than are looked at":    {a: set(many, "a", "100000"), b: set(many, "b", "100000"), now: set(many, "c", "100000"), unread: "different words into public.t.v"},

		// A word counts, also beside a token and where a token stood.
		"a name of words":            {a: set(beside, camel, mixedA), b: set(beside, camel, mixedB), now: set(beside, camel, mixedC), same: true},
		"another name of words":      {a: set(beside, camel, mixedA), b: set(beside, camel, mixedB), now: set(beside, "sendGoodbyeMessageToOldUser", mixedC)},
		"another name in capitals":   {a: set(beside, "SCREAMING_WORDS_WITH_LINES", mixedA), b: set(beside, "SCREAMING_WORDS_WITH_LINES", mixedB), now: set(beside, "WHISPERED_WORDS_WITH_LINES", mixedC)},
		"another long word":          {a: set(beside, "Krankenversicherungskarte", mixedA), b: set(beside, "Krankenversicherungskarte", mixedB), now: set(beside, "Rentenversicherungsnummer", mixedC)},
		"another role":               {a: set(beside, "admin", mixedA), b: set(beside, "admin", mixedB), now: set(beside, "owner", mixedC)},
		"a word for a token":         {a: set(ids, mixedA, "", ""), b: set(ids, mixedB, "", ""), now: set(ids, "administratorAccounts", "", "")},
		"a word among small letters": {a: set(manyIDs, "a", lowerA), b: set(manyIDs, "b", lowerB), now: set(manyIDs, "c", "krankenversicherungen")},
		"no token":                   {a: set(beside, camel, mixedA), b: set(beside, camel, mixedB), now: set(beside, camel, "")},
		"capitals that chance chose": {a: set(ids, "ADMINISTRATORACCOUNTS", "", ""), b: set(ids, "INTERNATIONALISATIONS", "", ""), now: set(ids, "CONFIGURATIONCHANGES", "", ""), unread: "different words into public.t.v"},
		"words that chance chose":    {a: set(ids, camel, "", ""), b: set(ids, "sendGoodbyeMessageToOldUser", "", ""), now: set(ids, "deleteEveryAccountOfTheUser", "", ""), unread: "different words into public.t.v"},

		// Such a token that both old runs wrote is not random.
		"a fixed key":       {a: set(beside, mixedA, mixedB), b: set(beside, mixedA, mixedC), now: set(beside, mixedA, digits), same: true},
		"another fixed key": {a: set(beside, mixedA, mixedB), b: set(beside, mixedA, mixedC), now: set(beside, "yL-aCcTlNmhWp_DwGwHqX", digits)},
		"fixed keys that changed places": {
			a: set(named, mixedA+" "+digits, mixedB+" "+digits), b: set(named, mixedA+" "+digitsB, mixedB+" "+digitsB), now: set(named, mixedB+" "+digits, mixedA+" "+digits)},
	} {
		t.Run(name, func(t *testing.T) {
			for i, side := range []*insights.SeededCopy{&old[0], &old[1], &now} {
				_, err := side.Conn.Exec(t.Context(), "DROP TABLE IF EXISTS t;"+[]string{c.a, c.b, c.now}[i])
				require.NoError(t, err)
				side.Seeded = time.Now()
			}
			got := insights.CompareSeeds(t.Context(), old, now)
			if c.unread != "" {
				require.Contains(t, got.Unread, c.unread)
			} else {
				require.Empty(t, got.Unread)
			}
			require.Equal(t, c.same, got.Same(), "%+v", got)
		})
	}
}
