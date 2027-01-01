package masking_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// keySchema is a schema whose keys, partitions and computed columns meet in one
// table. Every real value in it holds the word realcorp or starts with realID.
type keySchema struct {
	name  string
	ddl   string
	rules []masking.Rule
	// from is the first version that masks it, and never says that none does.
	from int
}

const (
	never  = 1000
	always = 0
	realID = "11111111-1111-4111-8111-1"
	// people5 fills a table (id, email) or one that starts with these columns.
	people5 = ` SELECT i, 'ann' || i || '@realcorp.com' FROM generate_series(1, 5) i;`
	// asLogin ends a schema that a login masks which owns people and nothing else.
	asLogin = `DROP ROLE IF EXISTS af_masker_keys; CREATE ROLE af_masker_keys NOLOGIN; GRANT CREATE, USAGE ON SCHEMA public TO af_masker_keys;
ALTER TABLE people OWNER TO af_masker_keys;`
)

// emptiedKey has a key over two columns, and another key empties one of them.
const emptiedKey = `CREATE TABLE orgs (name text PRIMARY KEY); INSERT INTO orgs VALUES ('north');
CREATE TABLE sites (name text PRIMARY KEY REFERENCES orgs (name) ON UPDATE CASCADE); INSERT INTO sites VALUES ('north');
CREATE TABLE people (org text, ref uuid, PRIMARY KEY (org, ref)); INSERT INTO people SELECT 'north', ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE tickets (id int PRIMARY KEY, org text REFERENCES sites (name) ON UPDATE SET NULL, person_id uuid, FOREIGN KEY (org, person_id) REFERENCES people (org, ref) ON UPDATE CASCADE);
INSERT INTO tickets SELECT row_number() OVER (), org, ref FROM people;`

func rule(column, transform string) masking.Rule {
	table, column, _ := strings.Cut(column, ".")
	return masking.Rule{Table: table, Column: column, Transform: transform, Link: map[bool]string{true: "", false: "one"}[transform == "nullify" || transform == "preserve"], Why: "decided"}
}

func keySchemas() []keySchema {
	const cities = `CREATE TABLE cities (name text PRIMARY KEY); INSERT INTO cities VALUES ('Zanzibar');`
	const lowKids = `CREATE TABLE kids (id int PRIMARY KEY, person int, low text%s); INSERT INTO kids SELECT id, id, low FROM people;`
	const parts = `CREATE TABLE people_1 PARTITION OF people FOR VALUES FROM (0) TO (100); CREATE TABLE people_2 PARTITION OF people FOR VALUES FROM (100) TO (200);`
	const byID = `CREATE TABLE people (id int, email text) PARTITION BY RANGE (id);` + parts + `INSERT INTO people` + people5
	city := []masking.Rule{rule("cities.name", "preserve"), rule("people.city", "nullify"), rule("people.email", "email"), rule("kids.low", "preserve")}
	const hashed = `CREATE TABLE people (ref uuid, id int) PARTITION BY HASH (ref);
CREATE TABLE people_a PARTITION OF people FOR VALUES WITH (MODULUS 2, REMAINDER 0); CREATE TABLE people_b PARTITION OF people FOR VALUES WITH (MODULUS 2, REMAINDER 1);
INSERT INTO people SELECT ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid, i FROM generate_series(1, 40) i;`
	refs := []masking.Rule{rule("people.ref", "uuid_remap"), rule("kids.ref", "uuid_remap")}
	emails := []masking.Rule{rule("people.email", "email"), rule("kids.email", "email"), rule("z_kids.email", "email")}
	const peopleRefs = `CREATE TABLE people (id int PRIMARY KEY, ref uuid UNIQUE); INSERT INTO people SELECT i, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE kids (id int PRIMARY KEY, `
	const heirs = ` INSERT INTO kids SELECT * FROM people;
CREATE TABLE old_kids () INHERITS (kids); INSERT INTO old_kids SELECT id + 10, ref FROM people; CREATE TABLE older_kids () INHERITS (old_kids); INSERT INTO older_kids SELECT id + 20, ref FROM people;`
	const loose = `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + `
CREATE TABLE kids (id int PRIMARY KEY, email text); INSERT INTO kids SELECT * FROM people; INSERT INTO kids VALUES (9, 'gone@realcorp.com');
ALTER TABLE kids ADD CONSTRAINT held FOREIGN KEY (email) REFERENCES people (email) `
	const tenants = `CREATE TABLE people (tenant_id int, ref uuid UNIQUE, PRIMARY KEY (tenant_id, ref)); INSERT INTO people SELECT 1, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE tickets (id int PRIMARY KEY, tenant_id int, person_id uuid, FOREIGN KEY `
	const tickets = ` INSERT INTO tickets SELECT row_number() OVER (), tenant_id, ref FROM people; INSERT INTO tickets SELECT id + 10, NULL, person_id FROM tickets;`
	const part = `(tenant_id, person_id) REFERENCES people (tenant_id, ref) ON UPDATE CASCADE);` + tickets
	const twoKids = ` CREATE TABLE kids (id int, email text) PARTITION BY RANGE (id); CREATE TABLE kids_1 PARTITION OF kids FOR VALUES FROM (0) TO (3);
CREATE TABLE "Kids 2" PARTITION OF kids FOR VALUES FROM (3) TO (100); INSERT INTO kids SELECT * FROM people;`
	keep := []masking.Rule{rule("people.email", "email"), rule("kids.email", "preserve")}
	// A partition has triggers of its own for a key of the whole table.
	const split = `CREATE TABLE people (id int, ref uuid, PRIMARY KEY (id, ref)) PARTITION BY RANGE (id);
CREATE TABLE people_1 PARTITION OF people FOR VALUES FROM (0) TO (3); CREATE TABLE people_2 PARTITION OF people FOR VALUES FROM (3) TO (100);
INSERT INTO people SELECT i, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE kids (id int PRIMARY KEY, person int NOT NULL, ref uuid NOT NULL, FOREIGN KEY (person, ref) REFERENCES people (id, ref) ON UPDATE CASCADE);
INSERT INTO kids SELECT id, id, ref FROM people;`
	const splitKids = `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + twoKids + `
ALTER TABLE kids ADD FOREIGN KEY (email) REFERENCES people (email) ON UPDATE CASCADE; ALTER TABLE "Kids 2" DISABLE TRIGGER ALL;`
	keepRef := []masking.Rule{refs[0], rule("kids.ref", "preserve")}
	const low = ` low text GENERATED ALWAYS AS (lower(email)) STORED`

	return []keySchema{
		// A computed column that a key points at.
		{"a key at a computed column, beside a key of a partition", cities + `
CREATE TABLE people (id int, email text, city text,` + low + `) PARTITION BY RANGE (id);` + parts + `
ALTER TABLE people_1 ADD FOREIGN KEY (city) REFERENCES cities (name); ALTER TABLE people ADD UNIQUE (id, low);
INSERT INTO people (id, email, city) SELECT i, 'ann' || i || '@realcorp.com', 'Zanzibar' FROM generate_series(1, 5) i;` +
			fmt.Sprintf(lowKids, `, FOREIGN KEY (person, low) REFERENCES people (id, low)`), city, never},
		{"a key at a computed column, beside a key of the table", cities + `
CREATE TABLE people (id int PRIMARY KEY, email text, city text REFERENCES cities (name),` + low + `, UNIQUE (id, low));
INSERT INTO people (id, email, city) SELECT i, 'ann' || i || '@realcorp.com', 'Zanzibar' FROM generate_series(1, 5) i;` +
			fmt.Sprintf(lowKids, `, FOREIGN KEY (person, low) REFERENCES people (id, low)`), city, never},
		{"a key at a computed column that follows", cities + `
CREATE TABLE people (id int PRIMARY KEY, email text, city text REFERENCES cities (name),` + low + `, UNIQUE (id, low));
INSERT INTO people (id, email, city) SELECT i, 'ann' || i || '@realcorp.com', 'Zanzibar' FROM generate_series(1, 5) i;` +
			fmt.Sprintf(lowKids, `, FOREIGN KEY (person, low) REFERENCES people (id, low) ON UPDATE CASCADE`), city, always},
		{"a key without an action at a column that another key fills", `
CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + `
CREATE TABLE a_mid (id int PRIMARY KEY, email text UNIQUE REFERENCES people (email) ON UPDATE CASCADE); INSERT INTO a_mid SELECT * FROM people;
CREATE TABLE kids (id int PRIMARY KEY, email text REFERENCES a_mid (email)); INSERT INTO kids SELECT * FROM people;`,
			[]masking.Rule{rule("people.email", "email"), rule("a_mid.email", "preserve"), rule("kids.email", "preserve")}, never},

		// Both sides masked alike.
		{"a key at one partition, the child first", byID + `ALTER TABLE people_1 ADD UNIQUE (email);
CREATE TABLE kids (id int PRIMARY KEY, email text REFERENCES people_1 (email)); INSERT INTO kids SELECT * FROM people;`, emails, always},
		{"a key at one partition, the child last", byID + `ALTER TABLE people_1 ADD UNIQUE (email);
CREATE TABLE z_kids (id int PRIMARY KEY, email text REFERENCES people_1 (email)); INSERT INTO z_kids SELECT * FROM people;`, emails, always},
		{"a key at one partition, no rule written", byID + `ALTER TABLE people_1 ADD UNIQUE (email);
CREATE TABLE kids (id int PRIMARY KEY, email text REFERENCES people_1 (email)); INSERT INTO kids SELECT * FROM people;`, nil, always},
		{"a key that a partition holds at another one", byID + `ALTER TABLE people_1 ADD UNIQUE (email);
CREATE TABLE kids (id int, email text) PARTITION BY RANGE (id); CREATE TABLE "Kids 1" PARTITION OF kids FOR VALUES FROM (0) TO (100);
ALTER TABLE "Kids 1" ADD CONSTRAINT "At one" FOREIGN KEY (email) REFERENCES people_1 (email); INSERT INTO kids SELECT * FROM people;`, emails, always},
		{"a key at the whole table, whose rows move", hashed + `ALTER TABLE people ADD PRIMARY KEY (ref);
CREATE TABLE kids (id int PRIMARY KEY, ref uuid REFERENCES people (ref)); INSERT INTO kids SELECT id, ref FROM people;`, refs, 15},
		{"a key at one partition, whose rows move", hashed + `ALTER TABLE people_a ADD PRIMARY KEY (ref);
CREATE TABLE kids (id int PRIMARY KEY, ref uuid REFERENCES people_a (ref)); INSERT INTO kids SELECT id, ref FROM people_a;`, refs, never},

		// The value reaches the column that decides the partition on its way through others.
		{"moved through a computed column and a key", `
CREATE TABLE owners (id int PRIMARY KEY, email text,` + low + ` UNIQUE); INSERT INTO owners (id, email) SELECT i, 'ann' || i || '@realcorp.com' FROM generate_series(1, 20) i;
CREATE TABLE people (id int, low text REFERENCES owners (low) ON UPDATE CASCADE) PARTITION BY HASH (low);
CREATE TABLE people_a PARTITION OF people FOR VALUES WITH (MODULUS 2, REMAINDER 0); CREATE TABLE people_b PARTITION OF people FOR VALUES WITH (MODULUS 2, REMAINDER 1);
INSERT INTO people SELECT id, low FROM owners; ALTER TABLE people_a ADD UNIQUE (id);
CREATE TABLE kids (id int REFERENCES people_a (id) ON DELETE CASCADE); INSERT INTO kids SELECT id FROM people_a;`,
			[]masking.Rule{rule("owners.email", "email"), rule("people.low", "preserve")}, never},
		{"moved by a key that empties two columns", `
CREATE TABLE owners (email text PRIMARY KEY); INSERT INTO owners SELECT 'ann' || i || '@realcorp.com' FROM generate_series(1, 10) i;
CREATE TABLE homes (email text REFERENCES owners (email) ON UPDATE CASCADE, area text, UNIQUE (email, area)); INSERT INTO homes SELECT email, 'north' FROM owners;
CREATE TABLE people (id int, email text, area text, FOREIGN KEY (email, area) REFERENCES homes (email, area) ON UPDATE SET NULL) PARTITION BY LIST (area);
CREATE TABLE people_north PARTITION OF people FOR VALUES IN ('north'); CREATE TABLE people_rest PARTITION OF people DEFAULT;
INSERT INTO people SELECT row_number() OVER (), email, area FROM homes; ALTER TABLE people_north ADD UNIQUE (id);
CREATE TABLE kids (id int REFERENCES people_north (id) ON DELETE CASCADE); INSERT INTO kids SELECT id FROM people_north;`,
			[]masking.Rule{rule("owners.email", "email"), rule("homes.*", "preserve"), rule("people.*", "preserve")}, never},

		// A foreign key says nothing about the rows of a table that inherits.
		{"rows without a parent in a table that inherits from the child", `
CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + `
CREATE TABLE kids (id int PRIMARY KEY, email text REFERENCES people (email)); INSERT INTO kids SELECT * FROM people;
CREATE TABLE old_kids (PRIMARY KEY (id)) INHERITS (kids); INSERT INTO old_kids VALUES (9, 'gone@realcorp.com');`,
			append([]masking.Rule{rule("old_kids.email", "email")}, emails...), always},

		{"a table that inherits from the child of a key that follows", peopleRefs + `ref uuid REFERENCES people (ref) ON UPDATE CASCADE);` + heirs,
			refs[:1], always},
		{"a table that inherits from the child of a key without an action", peopleRefs + `ref uuid REFERENCES people (ref));` + heirs,
			refs[:1], always},
		{"a table that inherits from the child and is kept", peopleRefs + `ref uuid REFERENCES people (ref) ON UPDATE CASCADE);` + heirs,
			append([]masking.Rule{rule("older_kids.ref", "preserve")}, refs[:1]...), never},
		{"a table that inherits from the child of a key at a computed column", `
CREATE TABLE people (id int PRIMARY KEY, email text,` + low + ` UNIQUE); INSERT INTO people (id, email)` + people5 + `
CREATE TABLE kids (id int PRIMARY KEY, low text REFERENCES people (low) ON UPDATE CASCADE); INSERT INTO kids SELECT id, low FROM people;
CREATE TABLE old_kids () INHERITS (kids); INSERT INTO old_kids SELECT id + 10, low FROM people;`,
			[]masking.Rule{rule("people.email", "email"), rule("kids.low", "preserve"), rule("old_kids.low", "preserve")}, never},

		// A key that does not hold for every row.
		{"a key that is not valid, with rows without a parent", loose + `ON UPDATE CASCADE NOT VALID;`, keep, never},
		{"a key that is not valid and holds", loose + `ON UPDATE CASCADE NOT VALID; DELETE FROM kids WHERE id = 9;`, keep, always},
		{"a key that is not valid, both sides masked", loose + `ON UPDATE CASCADE NOT VALID;`, emails, always},
		{"a key that is switched off", loose + `ON UPDATE CASCADE NOT VALID; DELETE FROM kids WHERE id = 9; ALTER TABLE kids VALIDATE CONSTRAINT held; ALTER TABLE people DISABLE TRIGGER ALL;`, keep, never},

		{"a key that is switched off at one partition of its parent", split + `ALTER TABLE people_1 DISABLE TRIGGER ALL;`, keepRef, never},
		{"a key that is switched off at a partition below another one", split + `CREATE TABLE people_deep PARTITION OF people FOR VALUES FROM (100) TO (200) PARTITION BY RANGE (id);
CREATE TABLE people_deep_1 PARTITION OF people_deep FOR VALUES FROM (100) TO (200); INSERT INTO people SELECT id + 100, ref FROM people; ALTER TABLE people_deep_1 DISABLE TRIGGER ALL;`, keepRef, never},
		{"a key at a partitioned table that holds", split, keepRef, always},
		{"a key that is switched off at one partition of its parent, and a child that the login cannot read", split + asLogin +
			`ALTER TABLE people_1 OWNER TO af_masker_keys; ALTER TABLE people_2 OWNER TO af_masker_keys; ALTER TABLE people_1 DISABLE TRIGGER ALL;`, keepRef, never},
		{"a key at a partitioned table that holds, and a child that the login cannot read", split + asLogin +
			`ALTER TABLE people_1 OWNER TO af_masker_keys; ALTER TABLE people_2 OWNER TO af_masker_keys;`, keepRef, always},
		{"a key that one partition of the child does not check, with a row without a parent", splitKids + `INSERT INTO kids VALUES (9, 'gone@realcorp.com');`, keep, never},
		{"a key that one partition of the child does not check and that holds", splitKids, keep, always},

		{"a key that follows, both sides masked, the child last", `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + `
CREATE TABLE z_kids (id int PRIMARY KEY, email text REFERENCES people (email) ON UPDATE CASCADE); INSERT INTO z_kids SELECT * FROM people;`, emails, always},
		{"a key that one partition holds and follows, with rows in another", `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + twoKids +
			`ALTER TABLE kids_1 ADD FOREIGN KEY (email) REFERENCES people (email) ON UPDATE CASCADE;`, keep, never},
		{"a key that one partition holds and follows, both sides masked", `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + twoKids +
			`ALTER TABLE kids_1 ADD FOREIGN KEY (email) REFERENCES people (email) ON UPDATE CASCADE;`, emails, always},
		{"a key that every partition holds by itself and follows", `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people` + people5 + twoKids +
			`ALTER TABLE kids_1 ADD FOREIGN KEY (email) REFERENCES people (email) ON UPDATE CASCADE; ALTER TABLE "Kids 2" ADD FOREIGN KEY (email) REFERENCES people (email) ON UPDATE CASCADE;`, keep, always},

		// The database leaves a row alone when one column of its key is NULL.
		{"a key that is NULL in part", tenants + `(tenant_id, person_id) REFERENCES people (tenant_id, ref) ON UPDATE CASCADE);` + tickets, refs[:1], always},
		{"a key that is NULL in part, in a table with rows behind it and no primary key", tenants + `(tenant_id, person_id) REFERENCES people (tenant_id, ref) ON UPDATE CASCADE);` + tickets +
			`ALTER TABLE tickets DROP CONSTRAINT tickets_pkey; ALTER TABLE tickets ADD UNIQUE (id); CREATE TABLE notes (id int REFERENCES tickets (id) ON DELETE CASCADE); INSERT INTO notes SELECT id FROM tickets;`, refs[:1], always},
		{"a key that is NULL in part, and is kept", tenants + `(tenant_id, person_id) REFERENCES people (tenant_id, ref) ON UPDATE CASCADE);` + tickets,
			[]masking.Rule{refs[0], rule("tickets.person_id", "preserve")}, never},
		{"a key that may be NULL in part and never is, and is kept", tenants + `(tenant_id, person_id) REFERENCES people (tenant_id, ref) ON UPDATE CASCADE);` + tickets + `DELETE FROM tickets WHERE tenant_id IS NULL;`,
			[]masking.Rule{refs[0], rule("tickets.person_id", "preserve")}, always},
		{"a key that is NULL in part, of a partitioned table", `CREATE TABLE people (tenant_id int, ref uuid, PRIMARY KEY (tenant_id, ref)); INSERT INTO people SELECT 1, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE kids (id int, tenant_id int, ref uuid, FOREIGN KEY (tenant_id, ref) REFERENCES people (tenant_id, ref) ON UPDATE CASCADE) PARTITION BY RANGE (id);
CREATE TABLE kids_1 PARTITION OF kids FOR VALUES FROM (0) TO (10); CREATE TABLE kids_2 PARTITION OF kids FOR VALUES FROM (10) TO (100);
INSERT INTO kids SELECT row_number() OVER (), tenant_id, ref FROM people; INSERT INTO kids SELECT id + 10, NULL, ref FROM kids;`, refs[:1], always},
		{"a key that is NULL in part beside one that holds", tenants + `(tenant_id, person_id) REFERENCES people (tenant_id, ref) ON UPDATE CASCADE, FOREIGN KEY (person_id) REFERENCES people (ref) ON UPDATE CASCADE);` + tickets,
			[]masking.Rule{refs[0], rule("tickets.person_id", "preserve")}, always},
		{"a key that another one makes NULL in part during the run", emptiedKey,
			[]masking.Rule{rule("orgs.name", "email"), rule("sites.name", "preserve"), rule("people.org", "preserve"), rule("tickets.org", "preserve"), refs[0]}, always},
		{"a key that one partition holds and follows, with rows in another and no rule", peopleRefs + `ref uuid) PARTITION BY RANGE (id); CREATE TABLE kids_1 PARTITION OF kids FOR VALUES FROM (0) TO (3); CREATE TABLE kids_2 PARTITION OF kids FOR VALUES FROM (3) TO (100);
INSERT INTO kids SELECT * FROM people; ALTER TABLE kids_1 ADD FOREIGN KEY (ref) REFERENCES people (ref) ON UPDATE CASCADE;`, refs[:1], always},

		// A login that cannot read the child.
		{"a child that the login cannot read", loose + `ON UPDATE CASCADE NOT VALID; DELETE FROM kids WHERE id = 9; ALTER TABLE kids VALIDATE CONSTRAINT held;` + asLogin, keep, always},
		{"a child that may be NULL in part and that the login cannot read", tenants + part + `DELETE FROM tickets WHERE tenant_id IS NULL;` + asLogin, refs[:1], never},
		{"a child that is NULL in part and that the login cannot read", tenants + part + asLogin, refs[:1], never},
		{"a child with a key over two columns that are never NULL and that the login cannot read", tenants + part + `DELETE FROM tickets WHERE tenant_id IS NULL;
ALTER TABLE tickets ALTER tenant_id SET NOT NULL;` + asLogin, refs[:1], always},
		{"a child of which the login can read one column of the key", tenants + part + asLogin + `GRANT SELECT (id, person_id), UPDATE ON tickets TO af_masker_keys;`, refs[:1], never},
		{"a child that is NULL in part and of which the login can use just enough columns", tenants + part + asLogin +
			`GRANT SELECT (id, tenant_id, person_id), UPDATE (person_id) ON tickets TO af_masker_keys;`, refs[:1], always},
		{"a child without a primary key of which the login can use single columns", tenants + part + `DELETE FROM tickets WHERE tenant_id IS NULL; ALTER TABLE tickets DROP CONSTRAINT tickets_pkey;` + asLogin +
			`GRANT SELECT (id, tenant_id, person_id), UPDATE (person_id) ON tickets TO af_masker_keys;`, refs[:1], always},
		{"a child that is NULL in part and that the login cannot write", tenants + part + asLogin + `GRANT SELECT ON tickets TO af_masker_keys;`, refs[:1], never},
		{"a child that is NULL in part and that the login can write", tenants + part + asLogin + `GRANT SELECT, UPDATE (person_id) ON tickets TO af_masker_keys;`, refs[:1], always},
		{"a child that may be NULL in part and that the login cannot write", tenants + part + `DELETE FROM tickets WHERE tenant_id IS NULL;` + asLogin + `GRANT SELECT ON tickets TO af_masker_keys;`, refs[:1], always},
		{"a child of one partition that the login cannot read", byID + `ALTER TABLE people_1 ADD UNIQUE (email);
CREATE TABLE kids (id int PRIMARY KEY, email text REFERENCES people_1 (email) ON UPDATE CASCADE); INSERT INTO kids SELECT * FROM people;` + asLogin + `ALTER TABLE people_1 OWNER TO af_masker_keys; ALTER TABLE people_2 OWNER TO af_masker_keys;`, keep, always},
		{"a child that hides its rows from the login", loose + `ON UPDATE CASCADE NOT VALID; ALTER TABLE kids ENABLE ROW LEVEL SECURITY;` + asLogin + `GRANT SELECT ON kids TO af_masker_keys;`, keep, never},

		// A table whose key points at itself.
		{"a key at the table itself", `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE, boss text REFERENCES people (email)); INSERT INTO people (id, email)` + people5 + `
UPDATE people SET boss = 'ann3@realcorp.com';`, []masking.Rule{rule("people.email", "email"), rule("people.boss", "email")}, always},
		{"a key from one partition at another", `CREATE TABLE people (id int, email text, boss text) PARTITION BY RANGE (id);
CREATE TABLE people_1 PARTITION OF people FOR VALUES FROM (0) TO (4); CREATE TABLE people_2 PARTITION OF people FOR VALUES FROM (4) TO (200);
ALTER TABLE people_1 ADD UNIQUE (email); INSERT INTO people (id, email)` + people5 + `UPDATE people SET boss = 'ann3@realcorp.com' WHERE id > 3;
ALTER TABLE people_2 ADD FOREIGN KEY (boss) REFERENCES people_1 (email);`,
			[]masking.Rule{rule("people.email", "email"), rule("people.boss", "email")}, always},
		{"a key from one partition at another that follows", `CREATE TABLE people (id int, email text, boss text) PARTITION BY RANGE (id);
CREATE TABLE people_1 PARTITION OF people FOR VALUES FROM (0) TO (4); CREATE TABLE people_2 PARTITION OF people FOR VALUES FROM (4) TO (200);
ALTER TABLE people_1 ADD UNIQUE (email); INSERT INTO people (id, email)` + people5 + `UPDATE people SET boss = 'ann3@realcorp.com' WHERE id > 3;
ALTER TABLE people_2 ADD FOREIGN KEY (boss) REFERENCES people_1 (email) ON UPDATE CASCADE;`,
			[]masking.Rule{rule("people.email", "email"), rule("people.boss", "preserve")}, always},
		{"a key at the table itself that follows, both sides masked", `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE, boss text REFERENCES people (email) ON UPDATE CASCADE); INSERT INTO people (id, email)` + people5 + `
UPDATE people SET boss = 'ann3@realcorp.com';`, []masking.Rule{rule("people.email", "email"), rule("people.boss", "email")}, always},
	}
}

// deferredPlan plans the way a refresh does. forced clears what the plan refuses, so
// that the run has to answer by itself.
func deferredPlan(t *testing.T, conn *pgx.Conn, rules []masking.Rule, forced bool) masking.Plan {
	t.Helper()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	as := rs.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables)
	for i := range as {
		if forced {
			as[i].Problem = ""
		}
	}
	plan := masking.BuildPlan(tables, as, "test")
	// Every table with a primary key has more than one page.
	for i := range plan.Tables {
		if plan.Tables[i].ChunkSize > 0 {
			plan.Tables[i].ChunkSize = 2
		}
	}
	return plan
}

// The plan and the run give the same answer about every key, and a run that ends well
// has kept every row, left no real value and broken no key.
func TestApply_ThePlanAndTheRunAgreeOnEveryKey(t *testing.T) {
	for _, c := range keySchemas() {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			conn, done := openLiveDatabase(t, c.ddl)
			defer done()
			var version int
			require.NoError(t, conn.QueryRow(ctx, "SELECT current_setting('server_version_num')::int / 10000").Scan(&version))
			tables := selectAll(t, conn, `SELECT c.oid::regclass::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition AND c.relname <> 'cities' ORDER BY 1`)
			count := func(what string) (out []string) {
				for _, name := range tables {
					out = append(out, name+selectAll(t, conn, fmt.Sprintf(what, name))[0])
				}
				return out
			}
			const all, real = ` SELECT count(*)::text FROM %s x`, `SELECT count(*)::text FROM %s x WHERE x::text LIKE '%%realcorp%%' OR x::text LIKE '%%` + realID + `%%'`
			keys := `SELECT concat_ws(' ', conname, conrelid::regclass, condeferrable, condeferred, convalidated) FROM pg_constraint WHERE contype = 'f' ORDER BY 1`
			rows, reals, before := count(all), count(real), selectAll(t, conn, keys)

			masked := version >= c.from
			if strings.Contains(c.ddl, asLogin) {
				_, err := conn.Exec(ctx, "SET ROLE af_masker_keys")
				require.NoError(t, err)
			}
			plan := deferredPlan(t, conn, c.rules, false)
			require.Equal(t, masked, plan.Runnable(), "the plan: %s", masking.DescribeProblems(plan.Problems))
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
			require.NoError(t, err)
			res, err := exec.Apply(ctx, conn, deferredPlan(t, conn, c.rules, true))
			_, reset := conn.Exec(ctx, "RESET ROLE")
			require.NoError(t, reset)
			require.Equal(t, rows, count(all), "rows were lost")
			require.Equal(t, before, selectAll(t, conn, keys), "a key is not as it was")
			if !masked {
				require.Error(t, err)
				require.True(t, res.Refused, "the run stopped after it had started: %s", err)
				require.Equal(t, reals, count(real))
				return
			}
			require.NoError(t, err)
			for _, left := range count(real) {
				require.Regexp(t, `[^0-9]0$`, left, "a real value is left")
			}
		})
	}
}

// A run ends with a check of every key that it changed something of, whichever role wrote
// it. A computed column, and a key that is NULL in part, are a part of that.
func TestApply_AKeyThatNoLongerHoldsStopsTheRun(t *testing.T) {
	const table = `CREATE TABLE cities (name text PRIMARY KEY); INSERT INTO cities VALUES ('Zanzibar');
CREATE TABLE people (low text PRIMARY KEY, area text, UNIQUE (low, area)); INSERT INTO people SELECT 'ann' || i || '@realcorp.com', 'north' FROM generate_series(1, 5) i;
CREATE TABLE kids (id int PRIMARY KEY, city text REFERENCES cities (name), email text, area text, low text GENERATED ALWAYS AS (lower(email)) STORED);
INSERT INTO kids SELECT row_number() OVER (), 'Zanzibar', low, area FROM people;`
	for name, c := range map[string]struct{ key, column, transform string }{
		"a computed column":   {`FOREIGN KEY (low) REFERENCES people (low)`, "kids.email", "email"},
		"a key NULL in part":  {`FOREIGN KEY (email, area) REFERENCES people (low, area) MATCH FULL`, "kids.area", "nullify"},
		"a key NULL in whole": {`FOREIGN KEY (area) REFERENCES areas (name) MATCH FULL`, "kids.area", "nullify"},
	} {
		t.Run(name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, table+`CREATE TABLE areas (name text PRIMARY KEY); INSERT INTO areas VALUES ('north'); ALTER TABLE kids ADD CONSTRAINT held `+c.key)
			defer done()
			_, err := applyRules(t, conn, []masking.Rule{rule("cities.*", "preserve"), rule("areas.*", "preserve"), rule("people.*", "preserve"),
				rule("kids.city", "nullify"), rule(c.column, c.transform), rule("kids.*", "preserve")})
			if name == "a key NULL in whole" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "held")
			require.ErrorContains(t, err, "masking broke")
		})
	}
}

// Pages follow the primary key, so a table whose primary key changes on the way, by
// itself or behind another row, is read whole: every row is written once.
func TestApply_EveryRowIsWrittenOnceWhenTheKeyChanges(t *testing.T) {
	const orders = `CREATE TABLE orders (id int PRIMARY KEY, email text); INSERT INTO orders SELECT id, email FROM people;`
	const fill = ` SELECT i, 'ann' || lpad(i::text, 3, '0') || '@realcorp.com'`
	for name, ddl := range map[string]string{
		"a key at the table itself": `CREATE TABLE people (id int, email text UNIQUE, boss text REFERENCES people (email) ON UPDATE CASCADE, PRIMARY KEY (boss, id));
INSERT INTO people` + fill + `, 'ann' || lpad((41 - i)::text, 3, '0') || '@realcorp.com' FROM generate_series(1, 40) i;`,
		"a key at the table itself through another one": `CREATE TABLE people (id int, email text UNIQUE, boss text, PRIMARY KEY (boss, id));
CREATE TABLE bosses (email text PRIMARY KEY REFERENCES people (email) ON UPDATE CASCADE);
INSERT INTO people` + fill + `, 'ann' || lpad((41 - i)::text, 3, '0') || '@realcorp.com' FROM generate_series(1, 40) i;
INSERT INTO bosses SELECT email FROM people; ALTER TABLE people ADD FOREIGN KEY (boss) REFERENCES bosses (email) ON UPDATE CASCADE;`,
		"a computed column": `CREATE TABLE people (id int, email text, low text GENERATED ALWAYS AS (lower(email)) STORED PRIMARY KEY);
INSERT INTO people (id, email)` + fill + ` FROM generate_series(1, 40) i;`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			conn, done := openLiveDatabase(t, ddl+orders)
			defer done()
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
			require.NoError(t, err)
			_, err = exec.Apply(ctx, conn, deferredPlan(t, conn, []masking.Rule{rule("people.email", "email"), rule("orders.email", "email"),
				rule("people.boss", "preserve"), rule("bosses.email", "preserve")}, false))
			require.NoError(t, err)
			require.Equal(t, []string{"0"}, selectAll(t, conn, `SELECT count(*)::text FROM people p WHERE p::text LIKE '%realcorp%'`), "real values are left")
			require.Equal(t, []string{"40"}, selectAll(t, conn, `SELECT count(*)::text FROM people p JOIN orders o USING (id, email)`), "a row was masked twice")
		})
	}
}

// A row that something else adds behind the pages that were read is not masked, and the
// run says so.
func TestApply_ARowThatNoPageHeldStopsTheRun(t *testing.T) {
	for _, chunk := range []int{masking.DefaultChunkSize, 2, 0} {
		t.Run(fmt.Sprint(chunk), func(t *testing.T) {
			ctx := context.Background()
			conn, done := openLiveDatabase(t, `CREATE TABLE people (id int PRIMARY KEY, email text); INSERT INTO people`+people5)
			defer done()
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Progress: func(p masking.Progress) {
				if p.Finished {
					_, err := conn.Exec(ctx, `INSERT INTO people VALUES (-1, 'late@realcorp.com')`)
					require.NoError(t, err)
				}
			}})
			require.NoError(t, err)
			plan := deferredPlan(t, conn, []masking.Rule{rule("people.email", "email")}, false)
			plan.Tables[0].ChunkSize = chunk
			_, err = exec.Apply(ctx, conn, plan)
			require.ErrorContains(t, err, "holds 6 rows and 5 were written")
		})
	}
}

// Nothing enforces a key in the replica role, so a login that takes it has to be able to
// read both sides. The plan says so, and so does the run before it writes anything.
func TestApply_AKeyThatNobodyCouldCheckIsRefused(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, `CREATE TABLE people (id int PRIMARY KEY, email text UNIQUE); INSERT INTO people`+people5+`
CREATE TABLE kids (id int PRIMARY KEY, email text REFERENCES people (email)); INSERT INTO kids SELECT * FROM people;
DROP ROLE IF EXISTS af_masker_blind; CREATE ROLE af_masker_blind NOLOGIN; GRANT CREATE, USAGE ON SCHEMA public TO af_masker_blind; ALTER TABLE kids OWNER TO af_masker_blind;`)
	defer done()
	if selectAll(t, conn, "SELECT (current_setting('server_version_num')::int < 150000)::text")[0] == "true" {
		t.Skip("a login without all rights can take the replica role from Postgres 15 on")
	}
	_, err := conn.Exec(ctx, "GRANT SET ON PARAMETER session_replication_role TO af_masker_blind; SET ROLE af_masker_blind")
	require.NoError(t, err)
	defer func() {
		_, err := conn.Exec(ctx, "RESET ROLE; REVOKE SET ON PARAMETER session_replication_role FROM af_masker_blind")
		require.NoError(t, err)
	}()
	rules := []masking.Rule{rule("people.email", "preserve"), rule("kids.email", "email")}
	plan := deferredPlan(t, conn, rules, false)
	require.Contains(t, masking.DescribeProblems(plan.Problems), "this login cannot read every row")
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
	require.NoError(t, err)
	res, err := exec.Apply(ctx, conn, deferredPlan(t, conn, rules, true))
	require.ErrorContains(t, err, "this login cannot read every row")
	require.True(t, res.Refused)
	require.Equal(t, []string{"5"}, selectAll(t, conn, "SELECT count(*)::text FROM kids WHERE email LIKE '%realcorp%'"))
}

// A row that a key stopped holding for during the run is found at the end.
func TestApply_ARowThatItsKeyLetGoStopsTheRun(t *testing.T) {
	conn, done := openLiveDatabase(t, emptiedKey)
	defer done()
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
	require.NoError(t, err)
	_, err = exec.Apply(context.Background(), conn, deferredPlan(t, conn, []masking.Rule{rule("orgs.name", "email"), rule("people.org", "preserve"),
		rule("sites.name", "preserve"), rule("people.ref", "uuid_remap"), rule("tickets.*", "preserve")}, false))
	require.ErrorContains(t, err, "public.tickets.person_id has rows that the foreign key tickets_org_person_id_fkey does not hold for")
}

// A key fills a table in another schema, two keys away. The plan and the run say what the
// login could not look at, and which right is missing where it matters.
func TestApply_ALoginWithoutRightsOnTheChildIsToldBeforeAnythingIsWritten(t *testing.T) {
	const ddl = `CREATE TABLE people (tenant int, ref uuid, PRIMARY KEY (tenant, ref)); INSERT INTO people SELECT 1, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE mid (tenant int, ref uuid, PRIMARY KEY (tenant, ref), FOREIGN KEY (tenant, ref) REFERENCES people (tenant, ref) ON UPDATE CASCADE); INSERT INTO mid SELECT * FROM people;
CREATE SCHEMA priv; CREATE TABLE priv."Log's" (id int PRIMARY KEY, tenant int, ref uuid, FOREIGN KEY (tenant, ref) REFERENCES mid (tenant, ref) ON UPDATE CASCADE);
INSERT INTO priv."Log's" SELECT row_number() OVER (), * FROM people;`
	const usage, keyOnly = `GRANT USAGE ON SCHEMA priv TO af_masker_keys;`, `GRANT SELECT (tenant, ref), UPDATE (ref) ON priv."Log's" TO af_masker_keys;`
	const asked = usage + `GRANT SELECT ON priv."Log's" TO af_masker_keys;`
	const empty = `INSERT INTO priv."Log's" SELECT 9, NULL, ref FROM people LIMIT 1;`
	const noKey = `ALTER TABLE priv."Log's" DROP CONSTRAINT "Log's_pkey";`
	for name, c := range map[string]struct {
		more, note, refused string
	}{
		"it may not read":                          {more: "", note: `priv.Log's.ref`},
		"it may read and not enter the schema":     {more: `GRANT SELECT ON priv."Log's" TO af_masker_keys;`, note: `priv.Log's.ref`},
		"it may read one column of the key":        {more: usage + `GRANT SELECT (id, ref), UPDATE ON priv."Log's" TO af_masker_keys;`, note: `priv.Log's.ref`},
		"it may not write and no row needs it":     {more: asked},
		"it may not write and a row needs it":      {more: asked + empty, refused: "It lacks UPDATE on its column ref. "},
		"it may write and a row needs it":          {more: asked + empty + `GRANT UPDATE ON priv."Log's" TO af_masker_keys;`},
		"it may not read, and a row would need it": {more: empty, note: `priv.Log's.ref`},

		"the primary key is closed and no row needs it": {more: usage + keyOnly},
		"the primary key is closed and a row needs it":  {more: usage + keyOnly + empty, refused: "It lacks SELECT on its column id. "},
		"the primary key is open too":                   {more: usage + keyOnly + empty + `GRANT SELECT (id) ON priv."Log's" TO af_masker_keys;`},
		"without a primary key, no row needs it":        {more: usage + keyOnly + noKey},
		"without a primary key, a row needs it":         {more: usage + keyOnly + noKey + empty, refused: "It lacks SELECT on the whole table. "},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			conn, done := openLiveDatabase(t, ddl+asLogin+`ALTER TABLE mid OWNER TO af_masker_keys;`+c.more+`SET ROLE af_masker_keys;`)
			defer done()
			rules := []masking.Rule{rule("people.ref", "uuid_remap")}
			plan := deferredPlan(t, conn, rules, false)
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
			require.NoError(t, err)
			res, err := exec.Apply(ctx, conn, deferredPlan(t, conn, rules, true))
			_, reset := conn.Exec(ctx, "RESET ROLE")
			require.NoError(t, reset)
			left := selectAll(t, conn, `SELECT count(*)::text FROM priv."Log's" WHERE ref::text LIKE '`+realID+`%'`)[0]
			if c.refused != "" {
				require.Contains(t, masking.DescribeProblems(plan.Problems), c.refused)
				require.ErrorContains(t, err, c.refused)
				require.True(t, res.Refused)
				require.Equal(t, "6", left)
				return
			}
			require.NoError(t, err)
			require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
			if c.note == "" {
				require.Empty(t, res.NotLooked)
				require.Equal(t, "0", left)
				return
			}
			require.Equal(t, []string{c.note}, plan.NotLooked)
			require.Equal(t, []string{c.note}, res.NotLooked)
			require.Contains(t, plan.Explain(), "This login may not read "+c.note)
		})
	}
}

// The login may write one table and not the next. The run says so before it writes the
// first one, and an empty table is no reason to stop.
func TestApply_ATableThatTheLoginMayNotWriteStopsTheRunBeforeItStarts(t *testing.T) {
	const ddl = `CREATE TABLE people (id int PRIMARY KEY, ref uuid UNIQUE); INSERT INTO people SELECT i, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE kids (id int PRIMARY KEY, ref uuid REFERENCES people (ref) ON UPDATE CASCADE); CREATE TABLE z_kids () INHERITS (kids);`
	for name, c := range map[string]struct {
		more string
		ok   bool
	}{
		"rows":          {more: `INSERT INTO z_kids SELECT * FROM people;`},
		"no rows":       {ok: true},
		"rows, granted": {more: `INSERT INTO z_kids SELECT * FROM people; GRANT UPDATE (ref) ON z_kids TO af_masker_keys;`, ok: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			conn, done := openLiveDatabase(t, ddl+asLogin+c.more+`GRANT SELECT ON kids, z_kids TO af_masker_keys; SET ROLE af_masker_keys;`)
			defer done()
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
			require.NoError(t, err)
			res, err := exec.Apply(ctx, conn, deferredPlan(t, conn, []masking.Rule{rule("people.ref", "uuid_remap")}, false))
			_, reset := conn.Exec(ctx, "RESET ROLE")
			require.NoError(t, reset)
			left := selectAll(t, conn, `SELECT count(*)::text FROM people WHERE ref::text LIKE '`+realID+`%'`)
			if c.ok {
				require.NoError(t, err)
				require.Equal(t, []string{"0"}, left)
				return
			}
			require.ErrorContains(t, err, "nothing was written: this login may not read and update the rows of public.z_kids")
			require.True(t, res.Refused)
			require.Equal(t, []string{"5"}, left)
		})
	}
}

// An app gives its login grants and owns the tables itself. Such a login masks everything,
// and where one grant is missing nothing is written and the grant is named.
func TestApply_ALoginThatOwnsNothingMasksAnOrdinaryApp(t *testing.T) {
	const ddl = `CREATE TABLE accounts (id int PRIMARY KEY, name text NOT NULL);
CREATE TABLE people (account_id int REFERENCES accounts, ref uuid, email text UNIQUE NOT NULL, phone text, PRIMARY KEY (account_id, ref));
CREATE TABLE projects (id int PRIMARY KEY, account_id int NOT NULL REFERENCES accounts, owner uuid, title text, FOREIGN KEY (account_id, owner) REFERENCES people (account_id, ref) ON UPDATE CASCADE, UNIQUE (id, account_id));
CREATE TABLE tickets (id int PRIMARY KEY, account_id int, project_id int REFERENCES projects, asked_by uuid, email text, FOREIGN KEY (account_id, asked_by) REFERENCES people (account_id, ref) ON UPDATE CASCADE);
CREATE TABLE comments (id int PRIMARY KEY, ticket_id int REFERENCES tickets ON DELETE CASCADE, body text);
CREATE TABLE visits (day date, email text);
INSERT INTO accounts SELECT i, 'Firm ' || i FROM generate_series(1, 2) i;
INSERT INTO people SELECT 1 + i % 2, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid, 'ann' || i || '@realcorp.com', '+1 415 555 01' || (10 + i) FROM generate_series(1, 9) i;
INSERT INTO projects SELECT row_number() OVER (), account_id, ref, 'Roof' FROM people;
INSERT INTO tickets SELECT row_number() OVER (), account_id, 1, ref, email FROM people; INSERT INTO tickets SELECT id + 20, NULL, 1, asked_by, email FROM tickets;
INSERT INTO comments SELECT id, id, 'write to ann1@realcorp.com' FROM tickets; INSERT INTO visits SELECT '2026-01-01', email FROM people;
DROP ROLE IF EXISTS af_masker_keys; CREATE ROLE af_masker_keys NOLOGIN; GRANT USAGE ON SCHEMA public TO af_masker_keys;`
	const all = `GRANT SELECT, UPDATE ON ALL TABLES IN SCHEMA public TO af_masker_keys;`
	for name, c := range map[string]struct{ grants, refused string }{
		"every table":              {grants: all},
		"tickets for reading only": {grants: all + `REVOKE UPDATE ON tickets FROM af_masker_keys;`, refused: "It lacks UPDATE on its column asked_by. "},
		"nothing on tickets":       {grants: all + `REVOKE ALL ON tickets FROM af_masker_keys;`, refused: "This login lacks SELECT on its column account_id, SELECT on its column asked_by. "},
		"single columns of visits": {grants: all + `REVOKE ALL ON visits FROM af_masker_keys; GRANT SELECT (day, email), UPDATE (email) ON visits TO af_masker_keys;`, refused: "this login may not read and update the rows of public.visits"},
		"nothing on visits":        {grants: all + `REVOKE ALL ON visits FROM af_masker_keys;`, refused: "this login may not read and update the rows of public.visits"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			conn, done := openLiveDatabase(t, ddl+c.grants+`SET ROLE af_masker_keys;`)
			defer done()
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
			require.NoError(t, err)
			plan := deferredPlan(t, conn, []masking.Rule{rule("people.ref", "uuid_remap"), rule("people.email", "email"), rule("people.phone", "phone"),
				rule("tickets.email", "email"), rule("comments.body", "nullify"), rule("visits.email", "email")}, c.refused != "")
			require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
			res, err := exec.Apply(ctx, conn, plan)
			_, reset := conn.Exec(ctx, "RESET ROLE")
			require.NoError(t, reset)
			left := selectAll(t, conn, `SELECT count(*)::text FROM (SELECT p::text FROM people p UNION ALL SELECT p::text FROM projects p UNION ALL SELECT p::text FROM tickets p
UNION ALL SELECT p::text FROM comments p UNION ALL SELECT p::text FROM visits p) x (r) WHERE r LIKE '%realcorp%' OR r LIKE '%`+realID+`%'`)[0]
			if c.refused != "" {
				require.ErrorContains(t, err, c.refused)
				require.True(t, res.Refused)
				require.Equal(t, "63", left)
				return
			}
			require.NoError(t, err)
			require.Empty(t, res.NotLooked)
			require.Equal(t, "0", left)
			require.Equal(t, []string{"18"}, selectAll(t, conn, `SELECT count(*)::text FROM tickets t JOIN people p ON p.ref = t.asked_by AND p.email = t.email`))
		})
	}
}

// One login can make the plan and another run it. The run asks for its own rights.
func TestApply_ALoginWithFewerRightsThanThePlannerIsAskedAgain(t *testing.T) {
	const ddl = `CREATE TABLE people (tenant int, ref uuid, PRIMARY KEY (tenant, ref)); INSERT INTO people SELECT 1, ('11111111-1111-4111-8111-' || (100000000000 + i))::uuid FROM generate_series(1, 5) i;
CREATE TABLE mid (tenant int, ref uuid, PRIMARY KEY (tenant, ref), FOREIGN KEY (tenant, ref) REFERENCES people (tenant, ref) ON UPDATE CASCADE); INSERT INTO mid SELECT * FROM people;
CREATE TABLE log (id int PRIMARY KEY, tenant int, ref uuid, FOREIGN KEY (tenant, ref) REFERENCES mid (tenant, ref) ON UPDATE CASCADE); INSERT INTO log SELECT row_number() OVER (), * FROM people;`
	const reads, row = `GRANT SELECT (tenant, ref) ON log TO af_masker_keys;`, `INSERT INTO log SELECT 9, NULL, ref FROM people LIMIT 1;`
	for name, c := range map[string]struct {
		more, refused string
		notLooked     []string
	}{
		"it may only read, no row needs it": {more: reads},
		"it may only read, a row needs it":  {more: reads + row, refused: "It lacks SELECT on its column id, UPDATE on its column ref. "},
		"it may not read":                   {notLooked: []string{"public.log.ref"}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			conn, done := openLiveDatabase(t, ddl+asLogin+c.more)
			defer done()
			plan := deferredPlan(t, conn, []masking.Rule{rule("people.ref", "uuid_remap")}, false)
			require.Len(t, plan.Unreached, 1)
			_, err := conn.Exec(ctx, "SET ROLE af_masker_keys")
			require.NoError(t, err)
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), AllowDeferredKeys: true})
			require.NoError(t, err)
			res, err := exec.Apply(ctx, conn, plan)
			if c.refused != "" {
				require.ErrorContains(t, err, c.refused)
				require.True(t, res.Refused)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.notLooked, res.NotLooked)
		})
	}
}
