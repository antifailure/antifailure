package env

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// left counts the rows of a relation that hold the planted word.
func left(t *testing.T, url secrets.Value, relation string) int {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	var n int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM "+relation+" r WHERE r::text ILIKE '%planted%'").Scan(&n))
	return n
}

// Tables that inherit from each other, and each is masked by a plan of its own.
func TestLeftovers_ATableThatInheritsIsMaskedInItsOwnColumnsToo(t *testing.T) {
	url := maskEventsDatabase(t, `
CREATE TABLE parent (id int, word text NOT NULL);
CREATE TABLE child (extra text NOT NULL) INHERITS (parent);
CREATE TABLE grandchild (deep text NOT NULL) INHERITS (child);
INSERT INTO parent SELECT i, 'planted '||i FROM generate_series(1, 300) i;
INSERT INTO child SELECT i, 'planted '||i, 'planted own '||i FROM generate_series(1, 300) i;
INSERT INTO grandchild SELECT i, 'planted '||i, 'planted own '||i, 'planted deep '||i FROM generate_series(1, 300) i;`)
	o := maskEventsOrchestrator(t)
	rows, _, err := o.maskDatabase(t.Context(), maskPolicySession(t, o), url, maskEventsKey(t), maskEventsRules(t), "h", nil)
	require.NoError(t, err)
	for _, table := range []string{"ONLY parent", "ONLY child", "grandchild"} {
		require.Zero(t, left(t, url, table), "%s still holds real rows", table)
	}
	require.EqualValues(t, 900, rows, "a row was written by more than one plan")
}

// tryMask runs a refresh's masking on a database and answers with what it said and
// its error.
func tryMask(t *testing.T, url secrets.Value) (string, error) {
	t.Helper()
	return tryMaskBy(t, url, maskEventsRules(t))
}

func tryMaskBy(t *testing.T, url secrets.Value, rules *masking.RuleSet) (string, error) {
	t.Helper()
	o := maskEventsOrchestrator(t)
	var said strings.Builder
	o.progress = func(line string) { said.WriteString(line + "\n") }
	_, _, err := o.maskDatabase(t.Context(), maskPolicySession(t, o), url, maskEventsKey(t), rules, "h", nil)
	return said.String(), err
}

func mask(t *testing.T, url secrets.Value) string {
	t.Helper()
	said, err := tryMask(t, url)
	require.NoError(t, err)
	return said
}

// askDB answers one question about a database.
func askDB[T any](t *testing.T, url secrets.Value, sql string) T {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	var out T
	require.NoError(t, conn.QueryRow(t.Context(), sql).Scan(&out))
	return out
}

// abroad is a foreign server that is this same server, reached over the network
// with a password, and a table on the other side of it. The port is the one the
// server says it listens on, because on Windows that is not 5432.
const abroad = `
CREATE EXTENSION postgres_fdw;
CREATE TABLE remote (id int PRIMARY KEY, at date NOT NULL, line text NOT NULL);
INSERT INTO remote SELECT i, '2027-02-01', 'planted '||i FROM generate_series(1, 200) i;
DO $$ BEGIN EXECUTE format('CREATE SERVER far FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host %L, port %L, dbname %L)', '127.0.0.1', current_setting('port'), current_database()); END $$;
CREATE USER MAPPING FOR PUBLIC SERVER far OPTIONS (user 'postgres', password 'test');
COMMIT;
`

// A copy that still has a foreign server can read production, and write to it.
func TestLeftovers_NothingInTheCopyReachesAnotherServer(t *testing.T) {
	url := maskEventsDatabase(t, abroad+`
CREATE EXTENSION dblink;
CREATE FOREIGN TABLE elsewhere (id int, line text) SERVER far OPTIONS (table_name 'remote');
CREATE VIEW seen AS SELECT line FROM elsewhere;
CREATE MATERIALIZED VIEW from_far AS SELECT line FROM seen;
CREATE FUNCTION far_lines() RETURNS SETOF text LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY EXECUTE
  'SELECT line FROM dblink(''host=127.0.0.1 port=' || current_setting('port') || ' user=postgres password=test dbname=' || current_database() || ''', ''SELECT line FROM public.remote'') AS t(line text)'; END $$;
CREATE TABLE logs (id int, at date NOT NULL, line text NOT NULL) PARTITION BY RANGE (at);
CREATE TABLE logs_here PARTITION OF logs FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
CREATE FOREIGN TABLE logs_far PARTITION OF logs FOR VALUES FROM ('2027-01-01') TO ('2028-01-01') SERVER far OPTIONS (table_name 'remote');
INSERT INTO logs_here SELECT i, '2026-02-01', 'planted '||i FROM generate_series(1, 100) i;`)
	require.Equal(t, 200, left(t, url, "elsewhere"), "the control: a query arrives at the other server")
	require.Equal(t, 200, left(t, url, "far_lines()"), "the control: and one through dblink does")
	require.Equal(t, 300, left(t, url, "logs"), "the control: a partition stands on the other server")

	// The other server is this one, so what masking writes there shows here. Its
	// own table is kept out of the masking by its rule.
	o := maskEventsOrchestrator(t)
	var said strings.Builder
	o.progress = func(line string) { said.WriteString(line + "\n") }
	rules, err := masking.NewRuleSet([]masking.Rule{{Table: "remote", Column: "line", Transform: "preserve"}})
	require.NoError(t, err)
	_, _, err = o.maskDatabase(t.Context(), maskPolicySession(t, o), url, maskEventsKey(t), rules, "h", nil)
	require.NoError(t, err)

	require.Equal(t, 200, left(t, url, "remote"), "masking the copy wrote to the other server")
	require.Zero(t, askDB[int](t, url, "SELECT (SELECT count(*) FROM pg_foreign_server) + (SELECT count(*) FROM pg_user_mappings) + (SELECT count(*) FROM pg_foreign_table)"))
	conn, err := pgx.Connect(t.Context(), url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), "SELECT * FROM far_lines()")
	require.ErrorContains(t, err, "function dblink(unknown, unknown) does not exist")
	require.Equal(t, 100, askDB[int](t, url, "SELECT count(*) FROM logs"), "the partitions of this server must stay")
	require.Zero(t, left(t, url, "logs"))
	for _, name := range []string{"the foreign server far", "the extension dblink", "foreign table public.elsewhere",
		"foreign table public.logs_far", "view public.seen", "materialized view public.from_far"} {
		require.Contains(t, said.String(), name, "it was removed and nobody was told")
	}
}

// What a function reads is not recorded, so the view behind it is not removed with
// the way out. It cannot be filled either, and it holds the other server's rows.
func TestLeftovers_AViewOfAnotherServerBehindAFunctionStopsTheRun(t *testing.T) {
	// Also when no column is masked, which is when no view needs to be filled again.
	kept, err := masking.NewRuleSet([]masking.Rule{{Table: "remote", Column: "line", Transform: "preserve"}})
	require.NoError(t, err)
	for _, rules := range []*masking.RuleSet{kept, maskEventsRules(t)} {
		url := maskEventsDatabase(t, abroad+`
CREATE EXTENSION dblink;
CREATE FUNCTION far_lines() RETURNS SETOF text LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY EXECUTE
  'SELECT line FROM public.dblink(''host=127.0.0.1 port=' || current_setting('port') || ' user=postgres password=test dbname=' || current_database() || ''', ''SELECT line FROM public.remote'') AS t(line text)'; END $$;
CREATE MATERIALIZED VIEW behind AS SELECT * FROM far_lines() AS f(line);`)
		require.Equal(t, 200, left(t, url, "behind"), "the control: it is filled from the other server")
		_, err := tryMaskBy(t, url, rules)
		require.Equal(t, aferrors.AFMSK010, codeOf(err))
		require.ErrorContains(t, err, "public.behind")
		require.ErrorContains(t, err, "This run removed the foreign server far, the extension dblink")
		require.NotContains(t, err.Error(), "planted")
	}
}

func TestLeftovers_ASubscriptionIsRemovedAndItsSlotIsLeftAlone(t *testing.T) {
	url := maskEventsDatabase(t, `
CREATE TABLE users (id bigserial PRIMARY KEY, motto text NOT NULL);
INSERT INTO users (motto) VALUES ('planted');
COMMIT;
CREATE SUBSCRIPTION follows CONNECTION 'host=203.0.113.9 dbname=shop password=hidden' PUBLICATION p WITH (connect = false, slot_name = 'their_slot');`)
	const mine = "SELECT count(*) FROM pg_subscription WHERE subdbid = (SELECT oid FROM pg_database WHERE datname = current_database())"
	require.Equal(t, 1, askDB[int](t, url, mine))
	said := mask(t, url)
	require.Zero(t, askDB[int](t, url, mine))
	require.Contains(t, said, "the subscription follows")
	require.NotContains(t, said, "hidden")
}

// Postgres connects to the server a subscription follows to drop the slot of each
// table whose first copy is not finished. Here that server is this one, and the slot
// is there to be dropped.
func TestLeftovers_ASubscriptionThatIsStillCopyingDoesNotReachItsServer(t *testing.T) {
	url := maskEventsDatabase(t, `
CREATE TABLE users (id bigserial PRIMARY KEY, motto text NOT NULL);
INSERT INTO users (motto) VALUES ('planted');
DO $$ BEGIN EXECUTE format('CREATE SUBSCRIPTION %I CONNECTION %L PUBLICATION p WITH (connect = false, slot_name = NONE)', current_database(),
  format('host=127.0.0.1 port=%s user=postgres password=test dbname=%s', current_setting('port'), current_database())); END $$;
INSERT INTO pg_subscription_rel (srsubid, srrelid, srsubstate) SELECT oid, 'users'::regclass, 'd' FROM pg_subscription WHERE subname = current_database();`)
	slot := askDB[string](t, url, `SELECT format('pg_%s_sync_%s_%s', s.oid, 'users'::regclass::oid, c.system_identifier)
FROM pg_subscription s, pg_control_system() c WHERE s.subname = current_database()`)
	askDB[string](t, url, "SELECT slot_name::text FROM pg_create_physical_replication_slot('"+slot+"')")
	theirs := "SELECT count(*) FROM pg_replication_slots WHERE slot_name = '" + slot + "'"
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), url.Reveal())
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(context.Background()) }()
		_, _ = conn.Exec(context.Background(), "SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name = '"+slot+"'")
	})
	require.Equal(t, 1, askDB[int](t, url, theirs))
	mask(t, url)
	require.Zero(t, askDB[int](t, url, "SELECT count(*) FROM pg_subscription WHERE subname = current_database()"))
	require.Equal(t, 1, askDB[int](t, url, theirs), "removing it from the copy dropped a slot on the server it follows")
}

func TestLeftovers_AServerThatATableStandsOnStopsTheRun(t *testing.T) {
	url := maskEventsDatabase(t, abroad+`
CREATE FOREIGN TABLE elsewhere (id int, line text) SERVER far OPTIONS (table_name 'remote');
CREATE TABLE here (own text NOT NULL) INHERITS (elsewhere);
INSERT INTO here VALUES (1, 'planted', 'planted');`)
	_, err := tryMask(t, url)
	require.Equal(t, aferrors.AFMSK010, codeOf(err))
	require.ErrorContains(t, err, "public.here")
	require.Equal(t, 1, askDB[int](t, url, "SELECT count(*) FROM here"), "a table of theirs was dropped")
}

func TestLeftovers_ALargeObjectIsEmptiedAndKeepsItsNumber(t *testing.T) {
	url := maskEventsDatabase(t, `
CREATE TABLE files (id int, file_ref oid);
INSERT INTO files SELECT i, lo_from_bytea(0, convert_to('planted '||repeat(i::text, 5000), 'UTF8')) FROM generate_series(1, 20) i;
CREATE MATERIALIZED VIEW texts AS SELECT id, convert_from(lo_get(file_ref), 'UTF8') AS line FROM files;`)
	require.NotZero(t, askDB[int](t, url, "SELECT count(*) FROM pg_largeobject"))
	require.Equal(t, 20, left(t, url, "texts"), "the control: the view shows them")
	mask(t, url)
	require.Zero(t, left(t, url, "texts"), "no column was masked, and the view still shows the content")
	require.Zero(t, askDB[int](t, url, "SELECT coalesce(sum(length(data)), 0) FROM pg_largeobject"), "large objects kept their content")
	require.Equal(t, 20, askDB[int](t, url, "SELECT count(*) FROM files WHERE lo_get(file_ref) = ''"), "a column points at nothing")
}

func TestLeftovers_StatisticsShowNoValueOfProduction(t *testing.T) {
	url := maskEventsDatabase(t, `
CREATE TABLE users (id bigserial PRIMARY KEY, motto text NOT NULL, tail text NOT NULL);
INSERT INTO users (motto, tail) SELECT 'planted '||(i % 5), 'planted '||i FROM generate_series(1, 3000) i;
CREATE STATISTICS st (mcv) ON motto, tail FROM users;
CREATE TABLE emptied (motto text NOT NULL, tail text NOT NULL);
INSERT INTO emptied SELECT motto, tail FROM users;
CREATE INDEX emptied_low ON emptied (lower(motto));
CREATE STATISTICS emptied_st (mcv) ON motto, tail FROM emptied;
ANALYZE;
DELETE FROM emptied;`)
	require.NotZero(t, left(t, url, "(SELECT * FROM pg_stats WHERE schemaname = 'public')"))
	mask(t, url)
	require.Zero(t, left(t, url, "(SELECT * FROM pg_stats WHERE schemaname = 'public')"))
	require.NotZero(t, askDB[int](t, url, "SELECT count(*) FROM pg_stats WHERE tablename = 'users'"), "the planner has no statistics left")
	require.Zero(t, left(t, url, "(SELECT m.values FROM pg_statistic_ext_data d, pg_mcv_list_items(d.stxdmcv) m)"))
	require.NotZero(t, askDB[int](t, url, "SELECT count(*) FROM pg_statistic_ext_data WHERE stxdmcv IS NOT NULL"), "ANALYZE no longer fills the extended statistics")
	conn, err := pgx.Connect(t.Context(), url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), "ANALYZE users, emptied")
	require.NoError(t, err, "a later ANALYZE fails")
}

// A row that the customer's own database copies while masking writes the original.
func TestLeftovers_NothingTheirDatabaseRunsOnAWriteCopiesARealRow(t *testing.T) {
	const log = `
CREATE TABLE audit (id bigserial PRIMARY KEY, was text);
CREATE TABLE users (id bigserial PRIMARY KEY, motto text NOT NULL);
INSERT INTO users (motto) SELECT 'planted '||i FROM generate_series(1, 300) i;
CREATE FUNCTION keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO public.audit (was) VALUES (OLD.motto); RETURN NEW; END $$;
CREATE FUNCTION keep_all() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO public.audit (was) SELECT motto FROM before; RETURN NULL; END $$;
`
	for name, ddl := range map[string]string{
		"a trigger":                         `CREATE TRIGGER t AFTER UPDATE ON users FOR EACH ROW EXECUTE FUNCTION keep();`,
		"a trigger that always fires":       `CREATE TRIGGER t AFTER UPDATE ON users FOR EACH ROW EXECUTE FUNCTION keep(); ALTER TABLE users ENABLE ALWAYS TRIGGER t;`,
		"a trigger that fires on a replica": `CREATE TRIGGER t BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION keep(); ALTER TABLE users ENABLE REPLICA TRIGGER t;`,
		"a trigger for the whole statement": `CREATE TRIGGER t AFTER UPDATE ON users REFERENCING OLD TABLE AS before FOR EACH STATEMENT EXECUTE FUNCTION keep_all();`,
		"a trigger on a table that a key updates": `ALTER TABLE users ADD UNIQUE (motto);
CREATE TABLE posts (id int PRIMARY KEY, motto text NOT NULL REFERENCES users (motto) ON UPDATE CASCADE);
INSERT INTO posts SELECT id, motto FROM users;
CREATE TRIGGER t AFTER UPDATE ON posts FOR EACH ROW EXECUTE FUNCTION keep();`,
		"a replica trigger on a table that a key updates, with a column of its own": `ALTER TABLE users ADD UNIQUE (motto);
CREATE TABLE posts (id int PRIMARY KEY, motto text NOT NULL REFERENCES users (motto) ON UPDATE CASCADE, own text NOT NULL);
INSERT INTO posts SELECT id, motto, motto FROM users;
CREATE FUNCTION keep_own() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO public.audit (was) VALUES (OLD.own); RETURN NEW; END $$;
CREATE TRIGGER t AFTER UPDATE ON posts FOR EACH ROW EXECUTE FUNCTION keep_own(); ALTER TABLE posts ENABLE REPLICA TRIGGER t;`,
		"two tables with a key that write to the same third one": `ALTER TABLE users ADD UNIQUE (motto);
CREATE TABLE posts (id int PRIMARY KEY, motto text NOT NULL REFERENCES users (motto), own text NOT NULL UNIQUE);
INSERT INTO posts SELECT id, motto, motto FROM users;
CREATE TABLE both_of (a text REFERENCES users (motto) ON UPDATE CASCADE, b text REFERENCES posts (own) ON UPDATE CASCADE);
INSERT INTO both_of SELECT motto, motto FROM users;
CREATE FUNCTION keep_a() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO public.audit (was) VALUES (OLD.a); RETURN NEW; END $$;
CREATE TRIGGER t AFTER UPDATE ON both_of FOR EACH ROW EXECUTE FUNCTION keep_a();`,
		"a trigger on a partition": `
CREATE TABLE logs (id int, at date NOT NULL, motto text NOT NULL) PARTITION BY RANGE (at);
CREATE TABLE logs_a PARTITION OF logs FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
INSERT INTO logs SELECT i, '2026-02-01', 'planted '||i FROM generate_series(1, 300) i;
CREATE TRIGGER t AFTER UPDATE ON logs_a FOR EACH ROW EXECUTE FUNCTION keep();`,
		"a trigger that one partition has switched off": `
CREATE TABLE logs (id int, at date NOT NULL, motto text NOT NULL) PARTITION BY RANGE (at);
CREATE TABLE logs_a PARTITION OF logs FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
CREATE TABLE logs_b PARTITION OF logs FOR VALUES FROM ('2027-01-01') TO ('2028-01-01');
INSERT INTO logs SELECT i, '2026-02-01', 'planted '||i FROM generate_series(1, 300) i;
CREATE TRIGGER t AFTER UPDATE ON logs FOR EACH ROW EXECUTE FUNCTION keep();
ALTER TABLE logs_b DISABLE TRIGGER t;`,
		"a constraint trigger that always fires on a partition": `
CREATE TABLE logs (id int, at date NOT NULL, motto text NOT NULL) PARTITION BY RANGE (at);
CREATE TABLE logs_a PARTITION OF logs FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
INSERT INTO logs SELECT i, '2026-02-01', 'planted '||i FROM generate_series(1, 300) i;
CREATE CONSTRAINT TRIGGER t AFTER UPDATE ON logs DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION keep();
ALTER TABLE logs_a ENABLE ALWAYS TRIGGER t;`,
		"a trigger on a partition that a key updates": `ALTER TABLE users ADD UNIQUE (motto);
CREATE TABLE posts (id int, motto text NOT NULL REFERENCES users (motto) ON UPDATE CASCADE) PARTITION BY RANGE (id);
CREATE TABLE posts_a PARTITION OF posts FOR VALUES FROM (0) TO (1000) PARTITION BY RANGE (id);
CREATE TABLE posts_a_b PARTITION OF posts_a FOR VALUES FROM (0) TO (1000);
INSERT INTO posts SELECT id, motto FROM users;
CREATE TRIGGER t AFTER UPDATE ON posts_a_b FOR EACH ROW EXECUTE FUNCTION keep();`,
		"a trigger on a delete, when a row changes its partition": `
CREATE TABLE sorted (id int, motto text NOT NULL, PRIMARY KEY (id, motto)) PARTITION BY HASH (motto);
CREATE TABLE sorted_a PARTITION OF sorted FOR VALUES WITH (MODULUS 2, REMAINDER 0);
CREATE TABLE sorted_b PARTITION OF sorted FOR VALUES WITH (MODULUS 2, REMAINDER 1);
INSERT INTO sorted SELECT i, 'planted '||i FROM generate_series(1, 300) i;
CREATE FUNCTION keep_gone() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO public.audit (was) VALUES (OLD.motto); RETURN OLD; END $$;
CREATE TRIGGER t BEFORE DELETE ON sorted_a FOR EACH ROW EXECUTE FUNCTION keep_gone();`,
		"a replica rule on a table that a key points at": `ALTER TABLE users ADD UNIQUE (motto);
CREATE TABLE posts (id int PRIMARY KEY, motto text NOT NULL REFERENCES users (motto));
INSERT INTO posts SELECT id, motto FROM users;
CREATE RULE r AS ON UPDATE TO posts DO ALSO INSERT INTO audit (was) VALUES (OLD.motto); ALTER TABLE posts ENABLE REPLICA RULE r;
CREATE TRIGGER t AFTER UPDATE ON posts FOR EACH ROW EXECUTE FUNCTION keep(); ALTER TABLE posts ENABLE REPLICA TRIGGER t;`,
		"a rule":                     `CREATE RULE r AS ON UPDATE TO users DO ALSO INSERT INTO audit (was) VALUES (OLD.motto);`,
		"a rule that always applies": `CREATE RULE r AS ON UPDATE TO users DO ALSO INSERT INTO audit (was) VALUES (OLD.motto); ALTER TABLE users ENABLE ALWAYS RULE r;`,
	} {
		t.Run(name, func(t *testing.T) {
			url := maskEventsDatabase(t, log+ddl)
			const states = `SELECT string_agg(x, ' ' ORDER BY x) FROM (SELECT concat_ws(' ', tgrelid::regclass, tgname, tgenabled) FROM pg_trigger WHERE NOT tgisinternal
				UNION ALL SELECT concat_ws(' ', ev_class::regclass, rulename, ev_enabled) FROM pg_rewrite WHERE ev_type = '2') s(x)`
			before := askDB[string](t, url, states)
			_, err := tryMask(t, url)
			if err == nil {
				require.Zero(t, left(t, url, "users"))
				require.Zero(t, left(t, url, "audit"), "%s copied real rows while masking ran", name)
			} else {
				require.Equal(t, aferrors.AFMSK010, codeOf(err))
				require.ErrorContains(t, err, "public.users")
			}
			require.Equal(t, before, askDB[string](t, url, states), "a trigger or a rule was not put back as it was")
			t.Logf("%s: %v", name, err)
		})
	}
}

// A role that owns nothing and may take the replica role: what the replica role
// does not hold back stops the run, and so do statistics it cannot remove.
func TestLeftovers_ARoleThatCannotCleanIsStopped(t *testing.T) {
	if askDB[int](t, maskEventsDatabase(t, "SELECT 1"), "SELECT current_setting('server_version_num')::int") < 150000 {
		t.Skip("before Postgres 15 only a superuser can hold triggers back, so no such role gets this far")
	}
	const schema = `
CREATE TABLE users (id bigserial PRIMARY KEY, motto text NOT NULL);
INSERT INTO users (motto) SELECT 'planted '||(i % 5) FROM generate_series(1, 300) i;
CREATE TABLE audit (was text);
CREATE FUNCTION keep() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$ BEGIN INSERT INTO public.audit VALUES (OLD.motto); RETURN NEW; END $$;
CREATE TRIGGER t AFTER UPDATE ON users FOR EACH ROW EXECUTE FUNCTION keep();
DO $$ BEGIN CREATE ROLE leftovers_writer LOGIN PASSWORD 'test'; EXCEPTION WHEN duplicate_object THEN NULL; END $$;
GRANT SET ON PARAMETER session_replication_role TO leftovers_writer;
GRANT SELECT, UPDATE ON users TO leftovers_writer; GRANT SELECT ON audit TO leftovers_writer;
`
	as := func(url secrets.Value) secrets.Value {
		return secrets.New(strings.Replace(url.Reveal(), "postgres:test@", "leftovers_writer:test@", 1))
	}
	for name, c := range map[string]struct{ ddl, says string }{
		"a trigger that always fires": {`ALTER TABLE users ENABLE ALWAYS TRIGGER t`, "does not hold back"},
		"a trigger for a replica":     {`CREATE TRIGGER r AFTER UPDATE ON users FOR EACH ROW EXECUTE FUNCTION keep(); ALTER TABLE users ENABLE REPLICA TRIGGER r`, "does not hold back"},
		"statistics of production":    {`COMMIT; ANALYZE users`, "statistics of public.users"},
		"statistics of a partition, which it may write and not read": {`DROP TABLE users;
CREATE TABLE users (id int, motto text NOT NULL) PARTITION BY RANGE (id); CREATE TABLE users_a PARTITION OF users FOR VALUES FROM (0) TO (1000);
INSERT INTO users SELECT i, 'planted '||(i % 5) FROM generate_series(1, 300) i; GRANT SELECT, UPDATE ON users TO leftovers_writer; COMMIT; ANALYZE users_a`, "statistics of public.users_a (id, motto) can still hold"},
	} {
		t.Run(name, func(t *testing.T) {
			url := maskEventsDatabase(t, schema+c.ddl)
			_, err := tryMask(t, as(url))
			require.Equal(t, aferrors.AFMSK010, codeOf(err))
			require.ErrorContains(t, err, c.says)
			require.Zero(t, left(t, url, "audit"))
		})
	}
}

// noted counts the statistics that hold a planted value, read from the catalogs
// themselves as a superuser.
const noted = `SELECT (SELECT count(*) FROM pg_statistic WHERE concat(stavalues1::text, stavalues2::text, stavalues3::text, stavalues4::text, stavalues5::text) LIKE '%planted%')
  + (SELECT count(*) FROM pg_statistic_ext_data d, LATERAL pg_mcv_list_items(d.stxdmcv) m WHERE m.values::text LIKE '%planted%')
  + (SELECT count(*) FROM pg_statistic_ext_data d WHERE to_jsonb(d) ->> 'stxdexpr' LIKE '%planted%')`

// Before Postgres 14 only a superuser may read the number of a subscription. The
// grant below is the one Postgres 13 comes with, so a newer server shows the same.
func TestLeftovers_AnOwnerMasksWhereTheNumbersOfSubscriptionsAreHidden(t *testing.T) {
	url := maskEventsDatabase(t, `DO $$ BEGIN CREATE ROLE leftovers_owner LOGIN PASSWORD 'test'; EXCEPTION WHEN duplicate_object THEN NULL; END $$;
GRANT ALL ON SCHEMA public TO leftovers_owner;
REVOKE SELECT ON pg_catalog.pg_subscription FROM PUBLIC;
GRANT SELECT (subdbid, subname, subowner, subenabled, subslotname, subpublications) ON pg_catalog.pg_subscription TO PUBLIC;
SET ROLE leftovers_owner; CREATE TABLE users (id int, email text); INSERT INTO users VALUES (1, 'planted@corp.test'); RESET ROLE`)
	_, err := tryMask(t, secrets.New(strings.Replace(url.Reveal(), "postgres:test@", "leftovers_owner:test@", 1)))
	require.NoError(t, err)
	require.Zero(t, askDB[int](t, url, `SELECT count(*)::int FROM users WHERE email = 'planted@corp.test'`))
}

// The owner of the tables may run ANALYZE and may not remove statistics, and ANALYZE
// leaves an entry alone in more than one case. Each stops the run and is named, what
// the message says to do helps, and where nothing was noted nobody is stopped.
// The view of the statistics does not show all that is known about a range, so what it
// shows is no proof that nothing is there.
func TestLeftovers_AnEntryAboutARangeAlwaysCounts(t *testing.T) {
	url := maskEventsDatabase(t, `DO $$ BEGIN CREATE ROLE leftovers_owner LOGIN PASSWORD 'test'; EXCEPTION WHEN duplicate_object THEN NULL; END $$;
GRANT ALL ON SCHEMA public TO leftovers_owner; SET ROLE leftovers_owner;
CREATE TABLE stays (id int, during int4range) WITH (autovacuum_enabled = false); INSERT INTO stays VALUES (1, '[1,5)'); ANALYZE; DELETE FROM stays; RESET ROLE`)
	_, err := tryMask(t, secrets.New(strings.Replace(url.Reveal(), "postgres:test@", "leftovers_owner:test@", 1)))
	require.ErrorContains(t, err, "public.stays (during) can still hold")
}

func TestLeftovers_AnOwnerIsStoppedByStatisticsThatAnalyzeKeeps(t *testing.T) {
	const role = `DO $$ BEGIN CREATE ROLE leftovers_owner LOGIN PASSWORD 'test'; EXCEPTION WHEN duplicate_object THEN NULL; END $$;
GRANT ALL ON SCHEMA public TO leftovers_owner;
`
	const users = `CREATE TABLE users (id int, motto text) WITH (autovacuum_enabled = false);
INSERT INTO users SELECT i, 'planted '||(i % 5) FROM generate_series(1, 300) i;
`
	const parent = `CREATE TABLE top (id int, motto text) PARTITION BY RANGE (id);
CREATE TABLE top_a PARTITION OF top FOR VALUES FROM (0) TO (1000) WITH (autovacuum_enabled = false);
INSERT INTO top SELECT i, 'planted '||(i % 5) FROM generate_series(1, 300) i;
`
	const above = `CREATE TABLE top (id int, motto text) WITH (autovacuum_enabled = false);
CREATE TABLE top_a () INHERITS (top) WITH (autovacuum_enabled = false);
INSERT INTO top_a SELECT i, 'planted '||(i % 5) FROM generate_series(1, 300) i;
`
	const moods = `CREATE TYPE mood AS ENUM ('planted a', 'planted b'); CREATE TABLE moods (a mood, b mood) WITH (autovacuum_enabled = false);
INSERT INTO moods SELECT CASE WHEN i % 2 = 0 THEN 'planted a'::mood ELSE 'planted b' END, 'planted a' FROM generate_series(1, 300) i;
`
	const same = "ALTER TABLE users ALTER id TYPE int, ALTER motto TYPE text"
	// Before Postgres 14 nothing tells a table that was never analyzed from an empty
	// one, so what this role is not shown counts as there, and the run stops.
	const unknown = "a table of another role that shows nothing and was never analyzed"
	before14 := askDB[int](t, maskEventsDatabase(t, "SELECT 1"), `SELECT current_setting('server_version_num')::int`) < 140000
	for name, c := range map[string]struct {
		ddl  string
		says string // empty where nothing may stop the run
		cure string
	}{
		"a column with target 0": {users + `ANALYZE; ALTER TABLE users ALTER motto SET STATISTICS 0`, "public.users (motto) can still hold values from production, because ANALYZE passes over a statistics target of 0",
			"ALTER TABLE users ALTER motto SET STATISTICS 100"},
		"a column with target 0 that was never analyzed": {users + `ALTER TABLE users ALTER motto SET STATISTICS 0`, "", ""},
		"extended statistics with target 0": {users + `CREATE STATISTICS st (mcv) ON id, motto FROM users; ANALYZE; ALTER STATISTICS st SET STATISTICS 0`,
			"public.users (the statistics st) can still hold values from production, because ANALYZE passes over a statistics target of 0", "ALTER STATISTICS st SET STATISTICS 100"},
		"extended statistics over a column with target 0": {users + `CREATE STATISTICS st (mcv) ON id, motto FROM users; ANALYZE; ALTER TABLE users ALTER id SET STATISTICS 0`,
			"public.users (id, the statistics st) can still", "ALTER TABLE users ALTER id SET STATISTICS 100"},
		"statistics on an expression with target 0": {users + `CREATE STATISTICS st ON (motto || '') FROM users; ANALYZE; ALTER STATISTICS st SET STATISTICS 0`,
			"public.users (the statistics st) can still", "ALTER STATISTICS st SET STATISTICS 100"},
		"an index on an expression with target 0": {users + `CREATE INDEX low ON users (lower(motto)); ANALYZE; ALTER INDEX low ALTER COLUMN 1 SET STATISTICS 0`,
			"public.users (the index low) can still", "ALTER INDEX low ALTER COLUMN 1 SET STATISTICS 100"},
		"an index that holds no row any more": {users + `CREATE INDEX low ON users (lower(motto)) WHERE motto LIKE 'planted%'; ANALYZE`,
			"public.users (the index low) can still hold values from production, because ANALYZE keeps the old ones where it finds no row", same},
		"a table whose rows were deleted": {users + `CREATE STATISTICS st (mcv) ON id, motto FROM users; CREATE INDEX low ON users (lower(motto)); ANALYZE; DELETE FROM users`,
			"public.users (id, motto, the index low, the statistics st) can still hold values from production, because ANALYZE keeps the old ones where it finds no row", same},
		"a truncated table":                    {users + `ANALYZE; TRUNCATE users`, "public.users (id, motto) can still", same},
		"a table that is empty and always was": {`CREATE TABLE users (id int, motto text); CREATE INDEX low ON users (lower(motto)); CREATE STATISTICS st (mcv) ON id, motto FROM users; ANALYZE`, "", ""},
		"an empty table nobody analyzed":       {`CREATE TABLE users (id int, motto text); CREATE STATISTICS st (mcv) ON id, motto FROM users`, "", ""},
		"partitions without rows": {parent + `ANALYZE; TRUNCATE top_a`, "public.top (id, motto), public.top_a (id, motto) can still",
			"DROP TABLE top; CREATE TABLE top (id int, motto text) PARTITION BY RANGE (id)"},
		"a parent with nothing below it any more": {above + `INSERT INTO top VALUES (1, 'planted 1'); ANALYZE; ALTER TABLE top_a NO INHERIT top`, "public.top (id, motto) can still",
			"ALTER TABLE top ALTER id TYPE int, ALTER motto TYPE text"},
		"what ANALYZE takes again": {users + parent + `CREATE INDEX low ON users (lower(motto)); CREATE STATISTICS st (mcv) ON id, motto FROM users; CREATE STATISTICS ex ON (motto || '') FROM users;
CREATE TABLE nulls (motto text) WITH (autovacuum_enabled = false); INSERT INTO nulls SELECT 'planted' FROM generate_series(1, 300); ANALYZE; UPDATE nulls SET motto = NULL`, "", ""},
		"what ANALYZE takes again, below a parent":  {above + `ANALYZE`, "", ""},
		"the table of another role, never analyzed": {`RESET ROLE; ` + users + `GRANT SELECT, UPDATE ON users TO leftovers_owner; CREATE INDEX low ON users (motto)`, "", ""},
		"the table of another role": {`RESET ROLE; ` + users + `GRANT SELECT, UPDATE ON users TO leftovers_owner; ANALYZE users`,
			"public.users (id, motto) can still hold values from production, because this role may not run ANALYZE there; run masking as the owner", "ALTER TABLE users OWNER TO leftovers_owner"},
		// No rule covers a list of fixed names, so these tables are not written.
		"a table without a rule whose rows were deleted long ago": {moods + `ANALYZE; DELETE FROM moods`, "public.moods (a, b) can still hold", "ALTER TABLE moods ALTER a TYPE mood, ALTER b TYPE mood"},
		"the same, of another role": {`RESET ROLE; ` + moods + `ANALYZE moods; DELETE FROM moods`,
			"public.moods (a, b) can still hold values from production, because this role may not run ANALYZE there", "ALTER TABLE moods OWNER TO leftovers_owner; ALTER TABLE moods ALTER a TYPE mood, ALTER b TYPE mood"},
		"the same, truncated": {`RESET ROLE; ` + moods + `COMMIT; ANALYZE moods; COMMIT; TRUNCATE moods`,
			"public.moods (a, b) can still hold values from production, because this role may not run ANALYZE there", "ALTER TABLE moods OWNER TO leftovers_owner; ALTER TABLE moods ALTER a TYPE mood, ALTER b TYPE mood"},
		unknown: {`RESET ROLE; ` + moods + `CREATE STATISTICS st (mcv) ON a, b FROM moods`, "", ""},
		"extended statistics that row security hides from the owner": {moods + `CREATE STATISTICS st (mcv) ON a, b FROM moods; ANALYZE; ALTER STATISTICS st SET STATISTICS 0; ALTER TABLE moods ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY`,
			"public.moods (the statistics st) can still hold", "ALTER STATISTICS st SET STATISTICS 100"},
		"extended statistics on a column that the owner may not read": {moods + `CREATE STATISTICS st (mcv) ON a, b FROM moods; ANALYZE; ALTER STATISTICS st SET STATISTICS 0; REVOKE SELECT ON moods FROM leftovers_owner; GRANT SELECT (a) ON moods TO leftovers_owner`,
			"public.moods (the statistics st) can still hold", "ALTER STATISTICS st SET STATISTICS 100"},
		// From one row ANALYZE keeps no value of a plain column, and every element of a list.
		"a list taken from one row": {`CREATE TABLE tags (id int, words text[]) WITH (autovacuum_enabled = false); INSERT INTO tags VALUES (1, '{planted a}'); ANALYZE; DELETE FROM tags`,
			"public.tags (words) can still hold values from production, because ANALYZE keeps the old ones where it finds no row", "ALTER TABLE tags ALTER words TYPE text[]"},
		"an index of another role": {`RESET ROLE; ` + users + `CREATE INDEX low ON users (lower(motto)); GRANT SELECT, UPDATE ON users TO leftovers_owner; ANALYZE users`,
			"public.users (id, motto, the index low) can still", "ALTER TABLE users OWNER TO leftovers_owner"},
	} {
		t.Run(name, func(t *testing.T) {
			if before14 && strings.Contains(c.ddl, " ON (motto") {
				t.Skip("statistics on an expression came with Postgres 14")
			}
			if before14 && name == unknown {
				c.says = "public.moods (a, b, the statistics st) can still hold values from production, because this role may not run ANALYZE there"
				c.cure = "ALTER TABLE moods OWNER TO leftovers_owner"
			}
			run := func(ddl string) (secrets.Value, error) {
				url := maskEventsDatabase(t, role+"SET ROLE leftovers_owner; "+ddl+"; RESET ROLE")
				_, err := tryMask(t, secrets.New(strings.Replace(url.Reveal(), "postgres:test@", "leftovers_owner:test@", 1)))
				return url, err
			}
			url, err := run(c.ddl)
			if c.says != "" {
				require.Equal(t, aferrors.AFMSK010, codeOf(err))
				require.ErrorContains(t, err, c.says)
				require.NotContains(t, err.Error(), "planted")
				if name != unknown {
					require.NotZero(t, askDB[int](t, url, noted), "the control: a value was still there")
				}
				url, err = run(c.ddl + "; " + c.cure)
			}
			require.NoError(t, err)
			if strings.Contains(c.ddl, "moods") {
				return // Its rows stand as they were, and so do their statistics.
			}
			require.Zero(t, askDB[int](t, url, noted), "the statistics hold a value from production")
		})
	}
}
