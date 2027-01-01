package pgurl

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// password is the secret in the admin URL, or empty.
func (p *Provider) password() string {
	u, err := url.Parse(p.admin.Reveal())
	if err != nil || u.User == nil {
		return ""
	}
	secret, _ := u.User.Password()
	return secret
}

// af up and af test must get the same key on separate machines.
func (p *Provider) deriveLoginKey() []byte {
	salt := []byte("antifailure-pgurl-login-v1:" + p.hostport)
	key, err := pbkdf2.Key(sha256.New, p.password(), salt, 600000, sha256.Size)
	if err != nil {
		panic(err) // The round count and key size are fixed and valid.
	}
	return key
}

func (p *Provider) loginPassword(role string) string {
	mac := hmac.New(sha256.New, p.loginKey())
	_, _ = mac.Write([]byte("antifailure-pgurl-login:" + role))
	password := hex.EncodeToString(mac.Sum(nil))
	if p.register != nil {
		p.register(password)
	}
	return password
}

// noLogin explains why the provider cannot isolate a new copy.
func (p *Provider) noLogin() string {
	switch {
	case !p.mayCreateRole:
		return "the role in " + p.variable + " may not create roles. Copies cannot be isolated from other copies and goldens. Grant CREATEROLE or use another server"
	case p.password() == "":
		return p.variable + " needs a password to isolate copies. Set one and run af golden refresh"
	}
	return ""
}

// openAt connects the admin login to a database, with a search path that holds
// nothing but the system catalog. Any login may create objects in a schema that
// is open to everybody, and a name this package uses must not find them.
func (p *Provider) openAt(conn secrets.Value) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(conn.Reveal())
	if err != nil {
		return nil, err
	}
	db := stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET search_path = pg_catalog")
		return err
	}))
	db.SetMaxOpenConns(1)
	return db, nil
}

// giveLogin makes the role for a copy nobody else has opened yet, and hands it
// everything in that database.
func (p *Provider) giveLogin(ctx context.Context, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if err := p.closeMaintenance(ctx); err != nil {
		return err
	}
	if err := askAgain(changedMeanwhile, func() error { return p.makeRole(ctx, name) }); err != nil {
		return p.wrap(err, "make a login for "+name)
	}
	db, err := p.openAt(p.urlFor(name))
	if err != nil {
		return p.wrap(err, "open "+name)
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return p.wrap(err, "open "+name)
	}
	defer func() { _ = tx.Rollback() }()
	// Two passes, because an owner has to be able to create in the schema that
	// holds the object.
	for _, query := range []string{handOverSchemas, handOver} {
		stmts, err := texts(ctx, tx, query, name)
		if err != nil {
			return p.wrap(err, "list what "+name+" holds")
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return p.wrap(err, "hand "+name+" to its own login")
			}
		}
	}
	var missing bool
	var omitted int
	var names string
	if err := tx.QueryRowContext(ctx, missingMembership, name).Scan(&missing, &omitted, &names); err != nil {
		return err
	}
	if missing {
		return fmt.Errorf("db.pgurl: cannot grant the roles named by the schema")
	}
	if err := auditLogin(ctx, tx, name, false); err != nil {
		return err
	}
	err = tx.Commit()
	if err == nil && p.progress != nil && omitted > 0 {
		p.progress(groupNote(omitted, names))
	}
	return err
}

func groupNote(count int, names string) string {
	const advice = " For copies, use a separate group with no rights in your other databases."
	if names == "" {
		if count == 1 {
			return "The copy starts without one group with rights in other databases on this server." + advice
		}
		return fmt.Sprintf("The copy starts without %d groups with rights in other databases on this server.", count) + advice
	}
	if count == 1 {
		return "The copy starts without the group " + names + ", because it also has rights in other databases on this server." + advice
	}
	if more := count - strings.Count(names, ", ") - 1; more > 0 {
		names += fmt.Sprintf(" and %d more", more)
	}
	return "The copy starts without the groups " + names + ", because they also have rights in other databases on this server." + advice
}

// The password is hexadecimal ASCII, so SCRAM normalization leaves it unchanged.
func scramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, 4096, 32)
	if err != nil {
		return "", err
	}
	key := func(label string) []byte {
		mac := hmac.New(sha256.New, salted)
		mac.Write([]byte(label))
		return mac.Sum(nil)
	}
	stored := sha256.Sum256(key("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$4096:" + b64(salt) + "$" + b64(stored[:]) + ":" + b64(key("Server Key")), nil
}

// makeRole creates the role, or sets its password again when a run died after
// making it.
func (p *Provider) makeRole(ctx context.Context, name string) error {
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	previous, found, err := p.roleRecord(ctx, tx, name)
	if err != nil {
		return err
	}
	if found && previous == "" {
		return p.notOurs(name)
	}
	nonce := rand.Text()
	verb := "CREATE"
	if found {
		verb = "ALTER"
	}
	role := quoteIdent(name)
	verifier, err := scramVerifier(p.loginPassword(name + ":" + nonce))
	if err != nil {
		return err
	}
	stmts := []string{
		// NOSUPERUSER, NOREPLICATION and NOBYPASSRLS are what a new role has, and
		// only a superuser may write them down.
		verb + " ROLE " + role + " NOLOGIN NOCREATEDB NOCREATEROLE PASSWORD " + quoteLiteral(verifier),
	}
	if !p.superuser {
		// To give an object away one has to be able to act as the new owner.
		grant := "GRANT " + role + " TO CURRENT_USER"
		if p.major >= 16 {
			grant += " WITH INHERIT TRUE, SET TRUE"
		}
		stmts = append(stmts, grant)
	}
	stmts = append(stmts, "GRANT CONNECT, CREATE, TEMPORARY ON DATABASE "+role+" TO "+role)
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	var m loginMark
	m.Antifailure, m.Kind, m.Nonce = marker, "login", nonce
	if err := tx.QueryRowContext(ctx, "SELECT r.oid,d.oid FROM pg_roles r JOIN pg_database d ON r.rolname=d.datname WHERE r.rolname=$1", name).Scan(&m.Role, &m.Database); err != nil {
		return err
	}
	m.Proof = p.loginProof(name, m)
	encoded, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "COMMENT ON ROLE "+role+" IS "+quoteLiteral(string(encoded))); err != nil {
		return err
	}
	stored, _, err := p.roleRecord(ctx, tx, name)
	if err != nil {
		return err
	}
	if stored != nonce {
		return p.notOurs(name)
	}
	if err := auditLogin(ctx, tx, name, false); err != nil {
		return err
	}
	return tx.Commit()
}

// A second copy already has its grants before it gets its comment.
const outsideRoles = `other AS (SELECT * FROM pg_database WHERE datname COLLATE "C" !~ '` + namePattern + `'),
outside_roles(roleid) AS (
 SELECT datdba FROM other
 UNION SELECT unnest(ARRAY[a.grantee,a.grantor]) FROM other CROSS JOIN LATERAL aclexplode(datacl) a
 UNION SELECT refobjid FROM pg_shdepend JOIN other ON dbid = other.oid WHERE refclassid = 'pg_authid'::regclass)`

// Check effective privileges, including inherited grants. A successful
// statement can still mean the server only issued a warning.
func auditLogin(ctx context.Context, q querier, name string, enabled bool) error {
	var safe bool
	err := q.QueryRowContext(ctx, `WITH `+outsideRoles+`
 SELECT pg_has_role(current_user,r.oid,'MEMBER') AND r.rolcanlogin=$2 AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
 AND d.datallowconn AND d.datdba=(SELECT oid FROM pg_roles WHERE rolname=current_user)
 AND NOT pg_has_role(r.oid,d.datdba,'MEMBER')
 AND has_database_privilege(r.oid,d.oid,'CONNECT')
 AND has_database_privilege(r.oid,d.oid,'CREATE')
 AND has_database_privilege(r.oid,d.oid,'TEMP')
 AND NOT EXISTS (SELECT FROM pg_database x WHERE x.oid<>d.oid
 AND (x.datname IN ('postgres','template1') OR (left(x.datname,5) IN ('af_b_','af_g_','af_c_') AND x.datallowconn AND shobj_description(x.oid,'pg_database') IS NOT NULL))
 AND has_database_privilege(r.oid,x.oid,'CONNECT'))
 AND NOT EXISTS (SELECT FROM pg_roles g WHERE g.oid<>r.oid AND pg_has_role(r.oid,g.oid,'MEMBER')
 AND (g.oid IN (SELECT roleid FROM outside_roles) OR g.rolsuper OR g.rolcreatedb OR g.rolcreaterole OR g.rolreplication OR g.rolbypassrls OR g.rolcanlogin OR left(g.rolname,3)='pg_'))
 FROM pg_roles r JOIN pg_database d ON d.datname=r.rolname WHERE r.rolname=$1`, name, enabled).Scan(&safe)
	if err != nil {
		return fmt.Errorf("db.pgurl: cannot verify login permissions: %w", err)
	}
	if !safe {
		return fmt.Errorf("db.pgurl: cannot isolate %s. Check role and database grants, then run af down and af up", name)
	}
	return nil
}

// The record remains verifiable after DROP DATABASE, when an interrupted
// teardown can leave a role alone. A replacement role has a different OID.
type loginMark struct {
	Antifailure string `json:"antifailure"`
	Kind        string `json:"kind"`
	Role        uint32
	Database    uint32
	Nonce       string
	Proof       string
}

func (p *Provider) loginProof(name string, m loginMark) string {
	mac := hmac.New(sha256.New, p.loginKey())
	_, _ = fmt.Fprintf(mac, "pgurl-role-v1:%s:%s:%d:%d:%s", p.hostport, name, m.Role, m.Database, m.Nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

var errUnprovenRole = errors.New("db.pgurl: cannot confirm ownership of role")

func (p *Provider) roleRecord(ctx context.Context, q querier, name string) (string, bool, error) {
	var comment string
	var role, database uint32
	err := q.QueryRowContext(ctx, `SELECT coalesce(shobj_description(r.oid,'pg_authid'),''),r.oid,coalesce(d.oid,0)
 FROM pg_roles r LEFT JOIN pg_database d ON d.datname=r.rolname WHERE r.rolname=$1`, name).Scan(&comment, &role, &database)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if comment == "" {
		return "", true, nil
	}
	var m loginMark
	decodeErr := json.Unmarshal([]byte(comment), &m)
	canonical, err := json.Marshal(m)
	if decodeErr != nil || err != nil || string(canonical) != comment || m.Antifailure != marker || m.Kind != "login" ||
		m.Role != role || m.Database == 0 || database != 0 && database != m.Database || m.Nonce == "" || p.password() == "" ||
		!hmac.Equal([]byte(m.Proof), []byte(p.loginProof(name, m))) {
		return "", true, fmt.Errorf("%w %s. Ask the server owner to inspect it", errUnprovenRole, name)
	}
	return m.Nonce, true, nil
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func texts(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// dropRole removes a copy's login. It is stopped first, so that it opens
// nothing while its database goes. Another run may remove it at the same time,
// and a login that is gone is what this is for.
func (p *Provider) dropRole(ctx context.Context, name string) error {
	return askAgain(changedMeanwhile, func() error { return p.dropRoleOnce(ctx, name) })
}

func (p *Provider) dropRoleOnce(ctx context.Context, name string) error {
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	ours, found, err := p.roleRecord(ctx, db, name)
	if err != nil {
		return p.wrap(err, "look for the login "+name)
	}
	if !found || ours == "" {
		return nil
	}
	// Do not cascade into objects outside the removed database.
	if _, err := db.ExecContext(ctx, "DROP ROLE "+quoteIdent(name)); err != nil {
		return p.wrap(err, "remove the login "+name)
	}
	return nil
}

// stopRole keeps a copy's login from opening new sessions. One that another
// run removed at the same time opens none.
func (p *Provider) stopRole(ctx context.Context, name string) error {
	return askAgain(changedMeanwhile, func() error { return p.stopRoleOnce(ctx, name) })
}

func (p *Provider) stopRoleOnce(ctx context.Context, name string) error {
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if ours, _, err := p.roleRecord(ctx, db, name); err != nil || ours == "" {
		return err
	}
	if _, err := db.ExecContext(ctx, "ALTER ROLE "+quoteIdent(name)+" NOLOGIN"); err != nil {
		return p.wrap(err, "stop the login "+name)
	}
	_, err = db.ExecContext(ctx, `
		SELECT pg_catalog.pg_terminate_backend(pid) FROM pg_catalog.pg_stat_activity WHERE usename = $1`, name)
	return err
}

// sweepLogins removes logins whose copy is gone, which is what a run that died
// between the two leaves.
func (p *Provider) sweepLogins(ctx context.Context) error {
	db, err := p.open()
	if err != nil {
		return err
	}
	names, err := texts(ctx, db, `
		SELECT r.rolname FROM pg_catalog.pg_roles r
		WHERE r.rolname LIKE 'af\_b\_%'
		  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_database d WHERE d.datname = r.rolname)`)
	_ = db.Close()
	if err != nil {
		return err
	}
	var notes error
	hidden := 0
	for _, name := range names {
		if !nameOK.MatchString(name) {
			hidden++
			continue
		}
		if err := p.dropRole(ctx, name); err != nil {
			if !errors.Is(err, errUnprovenRole) {
				return err
			}
			notes = errors.Join(notes, err)
		}
	}
	if hidden > 0 {
		notes = errors.Join(notes, fmt.Errorf("%w: %d unexpected names left alone", errUnprovenRole, hidden))
	}
	return notes
}

// On a dedicated server the stock maintenance and template databases have
// no application clients. In particular, older releases let any connected
// user leave objects in public that would survive removal of the copy.
func (p *Provider) closeMaintenance(ctx context.Context) error {
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	const publicAccess = `
 SELECT d.datname FROM pg_database d
 WHERE d.datname IN ('postgres','template1') AND d.datallowconn
 AND EXISTS(SELECT FROM aclexplode(coalesce(d.datacl,acldefault('d',d.datdba))) a
 WHERE a.grantee=0 AND a.privilege_type='CONNECT')`
	names, err := texts(ctx, db, publicAccess)
	if err != nil {
		return p.wrap(err, "check maintenance access")
	}
	// Another copy may revoke the same grant concurrently. Check the
	// resulting permissions even if Postgres reports a catalog conflict.
	var revokeErr error
	for _, name := range names {
		if _, err := db.ExecContext(ctx, "REVOKE CONNECT ON DATABASE "+quoteIdent(name)+" FROM PUBLIC"); err != nil {
			revokeErr = fmt.Errorf("db.pgurl: cannot isolate copies. Ask the server owner to revoke PUBLIC CONNECT on %s: %w", name, err)
		}
	}
	remaining, err := texts(ctx, db, publicAccess)
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		if revokeErr != nil {
			return revokeErr
		}
		return fmt.Errorf("db.pgurl: cannot isolate copies. Ask the owner to revoke PUBLIC CONNECT on %s", strings.Join(remaining, ", "))
	}
	return nil
}

// closeToOthers takes a database away from every login that was not given it.
// Postgres lets everybody connect to a new one.
func (p *Provider) closeToOthers(ctx context.Context, name string) error {
	if err := p.exec(ctx, "REVOKE ALL ON DATABASE "+quoteIdent(name)+" FROM PUBLIC"); err != nil {
		return p.wrap(err, "close "+name+" to other logins")
	}
	db, err := p.open()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var closed bool
	if err = db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT FROM aclexplode(coalesce(datacl,acldefault('d',datdba))) a WHERE a.grantee=0) FROM pg_database WHERE datname=$1`, name).Scan(&closed); err != nil {
		return err
	}
	if !closed {
		return fmt.Errorf("db.pgurl: cannot isolate %s. Check PUBLIC privileges", name)
	}
	return nil
}

// closeOlder does the same for what was made before copies had logins, so that
// a new copy cannot open an old one.
func (p *Provider) closeOlder(ctx context.Context) error {
	db, err := p.open()
	if err != nil {
		return err
	}
	open, err := texts(ctx, db, `
		SELECT d.datname FROM pg_catalog.pg_database d
		WHERE d.datname LIKE 'af\__\_%'
		  AND EXISTS (SELECT 1 FROM pg_catalog.aclexplode(coalesce(d.datacl, pg_catalog.acldefault('d', d.datdba))) a
		              WHERE a.grantee = 0)`)
	_ = db.Close()
	if err != nil {
		return p.wrap(err, "list the databases that are open to everybody")
	}
	for _, name := range open {
		if checkName(name) != nil {
			continue
		}
		err := askAgain(changedMeanwhile, func() error {
			r, found, err := p.lookup(ctx, name)
			if err != nil || !found || r.meta.Antifailure != marker {
				return err
			}
			return p.closeToOthers(ctx, name)
		})
		// No rows: it was closed, and then another run removed it.
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}

// handOverSchemas and handOver list the statements that give a copy's login
// what the admin login owns in this database. $1 is the login. Before Postgres 15
// the schema public belongs to a superuser and is open to everybody, so an admin
// login that is none leaves it.
//
// Left where they are: members of an extension, which belong to it, and the
// kinds that only a superuser may own (foreign data wrappers, event triggers, a
// publication for all tables).
const handOverSchemas = `
SELECT format('ALTER SCHEMA %I OWNER TO %I', n.nspname, $1::text)
FROM pg_namespace n
WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
  AND (n.nspowner = (SELECT oid FROM pg_roles WHERE rolname = current_user) OR (n.nspname = 'public' AND pg_has_role(n.nspowner, 'MEMBER')))
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_namespace'::regclass AND d.objid = n.oid AND d.deptype = 'e')`

const ownershipPlan = `
WITH me AS (SELECT oid FROM pg_roles WHERE rolname = current_user),
` + outsideRoles + `,
schemas AS (SELECT oid, nspname FROM pg_namespace WHERE nspname NOT LIKE 'pg\_%' AND nspname <> 'information_schema'),
extension AS (SELECT classid, objid FROM pg_depend WHERE deptype = 'e'),
stmts AS (
  SELECT 1 AS place, 'pg_class'::regclass AS class, c.oid, format('ALTER %s %I.%I OWNER TO %I',
    CASE c.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW' WHEN 'S' THEN 'SEQUENCE'
      WHEN 'f' THEN 'FOREIGN TABLE' WHEN 'c' THEN 'TYPE' ELSE 'TABLE' END, s.nspname, c.relname, $1::text) AS stmt
  FROM pg_class c JOIN schemas s ON s.oid = c.relnamespace, me
  WHERE c.relowner = me.oid AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f', 'c')
    AND NOT (c.relkind = 'S' AND EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass
             AND d.objid = c.oid AND d.deptype IN ('a', 'i') AND d.refclassid = 'pg_class'::regclass))
  UNION ALL
  SELECT 2, 'pg_proc'::regclass, p.oid, format('ALTER %s %I.%I(%s) OWNER TO %I',
    CASE p.prokind WHEN 'p' THEN 'PROCEDURE' WHEN 'a' THEN 'AGGREGATE' ELSE 'FUNCTION' END,
    s.nspname, p.proname, CASE WHEN p.prokind = 'a' AND p.pronargs = 0 THEN '*' ELSE pg_get_function_identity_arguments(p.oid) END, $1::text)
  FROM pg_proc p JOIN schemas s ON s.oid = p.pronamespace, me WHERE p.proowner = me.oid
  UNION ALL
  SELECT 3, 'pg_type'::regclass, t.oid, format('ALTER TYPE %I.%I OWNER TO %I', s.nspname, t.typname, $1::text)
  FROM pg_type t JOIN schemas s ON s.oid = t.typnamespace, me
  WHERE t.typowner = me.oid AND t.typtype IN ('b', 'd', 'e', 'r') AND t.typrelid = 0
    AND NOT EXISTS (SELECT 1 FROM pg_type e WHERE e.typarray = t.oid)
  UNION ALL
  SELECT 4, 'pg_operator'::regclass, o.oid, format('ALTER OPERATOR %I.%s (%s, %s) OWNER TO %I', s.nspname, o.oprname,
    CASE WHEN o.oprleft = 0 THEN 'NONE' ELSE format_type(o.oprleft, NULL) END,
    CASE WHEN o.oprright = 0 THEN 'NONE' ELSE format_type(o.oprright, NULL) END, $1::text)
  FROM pg_operator o JOIN schemas s ON s.oid = o.oprnamespace, me WHERE o.oprowner = me.oid
  UNION ALL
  SELECT 5, 'pg_opfamily'::regclass, f.oid, format('ALTER OPERATOR FAMILY %I.%I USING %I OWNER TO %I', s.nspname, f.opfname, a.amname, $1::text)
  FROM pg_opfamily f JOIN schemas s ON s.oid = f.opfnamespace JOIN pg_am a ON a.oid = f.opfmethod, me WHERE f.opfowner = me.oid
  UNION ALL
  SELECT 5, 'pg_opclass'::regclass, f.oid, format('ALTER OPERATOR CLASS %I.%I USING %I OWNER TO %I', s.nspname, f.opcname, a.amname, $1::text)
  FROM pg_opclass f JOIN schemas s ON s.oid = f.opcnamespace JOIN pg_am a ON a.oid = f.opcmethod, me WHERE f.opcowner = me.oid
  UNION ALL
  SELECT 6, 'pg_collation'::regclass, x.oid, format('ALTER COLLATION %I.%I OWNER TO %I', s.nspname, x.collname, $1::text)
  FROM pg_collation x JOIN schemas s ON s.oid = x.collnamespace, me WHERE x.collowner = me.oid
  UNION ALL
  SELECT 6, 'pg_conversion'::regclass, x.oid, format('ALTER CONVERSION %I.%I OWNER TO %I', s.nspname, x.conname, $1::text)
  FROM pg_conversion x JOIN schemas s ON s.oid = x.connamespace, me WHERE x.conowner = me.oid
  UNION ALL
  SELECT 6, 'pg_ts_dict'::regclass, x.oid, format('ALTER TEXT SEARCH DICTIONARY %I.%I OWNER TO %I', s.nspname, x.dictname, $1::text)
  FROM pg_ts_dict x JOIN schemas s ON s.oid = x.dictnamespace, me WHERE x.dictowner = me.oid
  UNION ALL
  SELECT 6, 'pg_ts_config'::regclass, x.oid, format('ALTER TEXT SEARCH CONFIGURATION %I.%I OWNER TO %I', s.nspname, x.cfgname, $1::text)
  FROM pg_ts_config x JOIN schemas s ON s.oid = x.cfgnamespace, me WHERE x.cfgowner = me.oid
  UNION ALL
  SELECT 6, 'pg_statistic_ext'::regclass, x.oid, format('ALTER STATISTICS %I.%I OWNER TO %I', s.nspname, x.stxname, $1::text)
  FROM pg_statistic_ext x JOIN schemas s ON s.oid = x.stxnamespace, me WHERE x.stxowner = me.oid
  UNION ALL
  SELECT 7, 'pg_foreign_server'::regclass, x.oid, format('GRANT USAGE ON FOREIGN DATA WRAPPER %I TO %I; ALTER SERVER %I OWNER TO %I', w.fdwname, $1::text, x.srvname, $1::text)
  FROM pg_foreign_server x JOIN pg_foreign_data_wrapper w ON w.oid = x.srvfdw, me WHERE x.srvowner = me.oid
  UNION ALL
  SELECT 7, 'pg_publication'::regclass, x.oid, format('ALTER PUBLICATION %I OWNER TO %I', x.pubname, $1::text)
  FROM pg_publication x, me WHERE x.pubowner = me.oid AND NOT x.puballtables
  UNION ALL
  SELECT 8, 'pg_largeobject'::regclass, x.oid, format('ALTER LARGE OBJECT %s OWNER TO %I', x.oid, $1::text)
  FROM pg_largeobject_metadata x, me WHERE x.lomowner = me.oid
  UNION ALL
  /* Give new objects the same default grants. */
  SELECT 9, 'pg_default_acl'::regclass, d.oid, format('ALTER DEFAULT PRIVILEGES FOR ROLE %I%s GRANT %s ON %s TO %s%s', $1::text,
    CASE WHEN d.defaclnamespace = 0 THEN '' ELSE format(' IN SCHEMA %I', n.nspname) END, a.privilege_type,
    CASE d.defaclobjtype WHEN 'r' THEN 'TABLES' WHEN 'S' THEN 'SEQUENCES' WHEN 'f' THEN 'FUNCTIONS' WHEN 'T' THEN 'TYPES' ELSE 'SCHEMAS' END,
    CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE format('%I', g.rolname) END, CASE WHEN a.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END)
  FROM pg_default_acl d LEFT JOIN pg_namespace n ON n.oid = d.defaclnamespace
    CROSS JOIN LATERAL aclexplode(d.defaclacl) a LEFT JOIN pg_roles g ON g.oid = a.grantee, me
  WHERE d.defaclrole = me.oid AND a.grantee <> me.oid
  UNION ALL
  SELECT 9, 'pg_default_acl'::regclass, d.oid, format('ALTER DEFAULT PRIVILEGES FOR ROLE %I REVOKE ALL ON %s FROM PUBLIC', $1::text,
    CASE d.defaclobjtype WHEN 'f' THEN 'FUNCTIONS' ELSE 'TYPES' END)
  FROM pg_default_acl d, me
  WHERE d.defaclrole = me.oid AND d.defaclnamespace = 0 AND d.defaclobjtype IN ('f', 'T')
    AND NOT EXISTS (SELECT 1 FROM aclexplode(d.defaclacl) a WHERE a.grantee = 0)
  UNION ALL
  /* A copy can SET ROLE to a group the schema names. Exclude copy
     logins even while disabled during setup or teardown. */
  SELECT CASE WHEN EXISTS (SELECT FROM outside_roles x JOIN pg_roles g ON g.oid=x.roleid
    WHERE pg_has_role(r.oid,g.oid,'MEMBER')) THEN 11 ELSE 10 END, 'pg_authid'::regclass, r.oid, format('GRANT %I TO %I%s', r.rolname, $1::text,
    CASE WHEN current_setting('server_version_num')::int >= 160000 THEN ' WITH INHERIT FALSE, SET TRUE' ELSE '' END)
  FROM pg_roles r
  WHERE NOT (r.rolcanlogin OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls) AND r.rolname NOT LIKE 'pg\_%'
    AND r.rolname NOT LIKE 'af\_b\_%'
    AND NOT EXISTS (SELECT 1 FROM pg_roles o WHERE (o.rolcanlogin OR o.rolsuper OR o.rolcreatedb OR o.rolcreaterole OR o.rolreplication OR o.rolbypassrls
                    OR o.rolname LIKE 'pg\_%' OR o.rolname LIKE 'af\_b\_%') AND pg_has_role(r.oid, o.oid, 'MEMBER'))
    AND r.oid IN (
      SELECT a.grantee FROM pg_class c CROSS JOIN LATERAL aclexplode(c.relacl) a
      UNION SELECT a.grantee FROM pg_attribute c CROSS JOIN LATERAL aclexplode(c.attacl) a WHERE c.attnum>0 AND NOT c.attisdropped
      UNION SELECT a.grantee FROM pg_proc p CROSS JOIN LATERAL aclexplode(p.proacl) a
      UNION SELECT a.grantee FROM pg_namespace n CROSS JOIN LATERAL aclexplode(n.nspacl) a
      UNION SELECT a.grantee FROM pg_type t CROSS JOIN LATERAL aclexplode(t.typacl) a
      UNION SELECT a.grantee FROM pg_default_acl d CROSS JOIN LATERAL aclexplode(d.defaclacl) a
      UNION SELECT unnest(polroles) FROM pg_policy)
)
`

// Place 11 lists groups left out only for rights elsewhere. As in sweepLogins,
// count unexpected names without printing them.
const missingMembership = ownershipPlan + `
SELECT EXISTS(SELECT FROM stmts WHERE place=10 AND NOT pg_has_role($1::name,oid,'MEMBER')),
 count(*), coalesce(array_to_string((array_agg(r.rolname ORDER BY r.rolname COLLATE "C")
 FILTER (WHERE r.rolname COLLATE "C" ~ '^[a-zA-Z0-9_$-]+$'))[1:5], ', '),'')
 FROM stmts s JOIN pg_roles r ON r.oid=s.oid WHERE s.place=11`
const handOver = ownershipPlan + `SELECT stmt FROM stmts WHERE place<>11 AND NOT EXISTS (SELECT 1 FROM extension e WHERE e.classid = stmts.class AND e.objid = stmts.oid)
ORDER BY place, oid`
