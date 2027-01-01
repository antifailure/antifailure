package personas_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// ownUsers makes a users table the way an application does, and creates the
// persona in it through the scheme that af finds without being told anything.
func ownUsers(t *testing.T, ddl string, p schema.Persona) (read func(column string) string, err error) {
	t.Helper()
	conn, done := requireDatabase(t)
	t.Cleanup(done)
	ctx := context.Background()
	drop := func() {
		_, e := conn.Exec(ctx, "DROP TABLE IF EXISTS shelf_members, shelf_branches CASCADE; "+
			"DROP DOMAIN IF EXISTS shelf_nick; DROP FUNCTION IF EXISTS shelf_fill")
		require.NoError(t, e)
	}
	drop()
	t.Cleanup(drop)
	_, err = conn.Exec(ctx, "CREATE TABLE shelf_branches (id int PRIMARY KEY); INSERT INTO shelf_branches VALUES (7); "+
		"CREATE DOMAIN shelf_nick AS text DEFAULT 'free'; CREATE TABLE shelf_members ("+ddl+")")
	require.NoError(t, err)
	if strings.Contains(ddl, "tenant int") {
		_, err = conn.Exec(ctx, "CREATE FUNCTION shelf_fill() RETURNS trigger LANGUAGE plpgsql AS "+
			"$$ BEGIN NEW.tenant := coalesce(NEW.tenant, 7); NEW.visits := coalesce(NEW.visits, 7); RETURN NEW; END $$; "+
			"CREATE TRIGGER shelf_fill BEFORE INSERT ON shelf_members FOR EACH ROW EXECUTE FUNCTION shelf_fill()")
		require.NoError(t, err)
	}

	users := personas.Table{Name: "shelf_members", Password: "password", Role: "role"}
	if strings.Contains(ddl, "phone text") {
		users.Phone = "phone"
	}
	if strings.Contains(ddl, "extra jsonb") {
		users.JSON = "extra"
	}
	scheme := personas.GenericScheme(users, nil)
	_, err = personas.Provision(ctx, personas.NewSQLAdapter(conn, scheme, "Antifailure"),
		personas.NewDeriver("env-abc", personas.PasswordPolicy{}), []schema.Persona{p})
	return func(column string) string {
		var out string
		require.NoError(t, conn.QueryRow(ctx, "SELECT ("+column+")::text FROM shelf_members").Scan(&out))
		return out
	}, err
}

const plainUsers = "id serial PRIMARY KEY, email text NOT NULL UNIQUE, password text, role text"

func withAttributes(attributes map[string]string) schema.Persona {
	return schema.Persona{Name: "owner", Email: "owner@example.test", Role: "admin", Login: schema.LoginPassword, Attributes: attributes}
}

// Nearly every handmade users table has a column like name text NOT NULL, and
// the first af test stopped there: "null value in column "name"".
func TestProvision_AColumnTheUsersTableRequiresGetsAValue(t *testing.T) {
	for name, c := range map[string]struct{ column, read, want string }{
		"a name":                     {"name text NOT NULL", "name", "owner"},
		"a short name":               {"name varchar(3) NOT NULL", "name", "own"},
		"a column with a capital":    {`"fullName" text NOT NULL`, `"fullName"`, "owner"},
		"several of them":            {"first_name text NOT NULL, last_name text NOT NULL, visits int NOT NULL", "first_name || last_name || visits", "ownerowner0"},
		"what stops nobody":          {"is_superuser boolean NOT NULL", "is_superuser", "false"},
		"what would stop a sign in":  {"is_active boolean NOT NULL", "is_active", "true"},
		"a checked address":          {`"emailVerified" boolean NOT NULL`, `"emailVerified"`, "true"},
		"the opposite of active":     {"is_inactive boolean NOT NULL", "is_inactive", "false"},
		"an unchecked address":       {"email_unverified boolean NOT NULL", "email_unverified", "false"},
		"the opposite of allowed":    {"disallowed boolean NOT NULL", "disallowed", "false"},
		"the opposite of valid":      {"is_invalid boolean NOT NULL", "is_invalid", "false"},
		"an address that is no good": {"email_invalid boolean NOT NULL", "email_invalid", "false"},
		"the opposite of authorized": {"unauthorized boolean NOT NULL", "unauthorized", "false"},
		"a second step":              {"mfa_enabled boolean NOT NULL", "mfa_enabled", "false"},
		"a time":                     {"joined timestamptz NOT NULL", "joined > now() - interval '1 hour'", "true"},
		"settings":                   {"settings jsonb NOT NULL", "settings", "{}"},
		"a counter":                  {`"loginCount" int NOT NULL`, `"loginCount"`, "0"},
		"what may be empty stays so": {"nick text", "nick IS NULL", "true"},
	} {
		t.Run(name, func(t *testing.T) {
			read, err := ownUsers(t, plainUsers+", "+c.column, withAttributes(nil))
			require.NoError(t, err)
			require.Equal(t, c.want, read(c.read))
			require.Equal(t, "admin", read("role"))
		})
	}
	t.Run("a letter of two bytes is not cut in half", func(t *testing.T) {
		p := withAttributes(nil)
		p.Name = "Zoë Ann"
		read, err := ownUsers(t, plainUsers+", name varchar(3) NOT NULL", p)
		require.NoError(t, err)
		require.Equal(t, "Zoë", read("name"))
	})
	t.Run("a key the application makes", func(t *testing.T) {
		read, err := ownUsers(t, "id text PRIMARY KEY, email text NOT NULL, password text, role text", withAttributes(nil))
		require.NoError(t, err)
		require.Len(t, read("id"), 36)
	})
}

// The database knows its defaults and triggers, so nothing is filled in before it
// has refused the row.
func TestProvision_AValueTheDatabaseBringsItselfIsNotReplaced(t *testing.T) {
	for name, c := range map[string]struct{ column, read, want string }{
		"a default":                {"name text NOT NULL DEFAULT 'nobody'", "name", "nobody"},
		"a default of the type":    {"nickname shelf_nick NOT NULL", "nickname", "free"},
		"a trigger":                {"visits int NOT NULL, tenant int NOT NULL", "tenant || ' ' || visits", "7 7"},
		"a number that is counted": {"n int NOT NULL GENERATED ALWAYS AS IDENTITY", "n", "1"},
	} {
		t.Run(name, func(t *testing.T) {
			read, err := ownUsers(t, plainUsers+", "+c.column, withAttributes(nil))
			require.NoError(t, err)
			require.Equal(t, c.want, read(c.read))
		})
	}
}

// A user with a value that is only allowed by its type may not get in, or be in
// somebody else's team, and nobody would be told. So the message names the column.
func TestProvision_WhatNobodyCanGuessIsNamedAndNotFilledIn(t *testing.T) {
	for _, column := range []string{
		`"passwordHash" text`, "pass text", "api_token text", "trial_ends_at timestamptz", "expires_at timestamptz",
		"tenant_id int", "company text", "birth_date date", "account_active boolean", "user_active boolean",
		"email_is_verified boolean", "can_sign_in boolean", `"loginAllowed" boolean`,
		"is_allowed boolean", "is_valid boolean", "authorized boolean", "authorised boolean", "access_granted boolean", "is_permitted boolean",
		"account int", "billing_account int", "discount int",
	} {
		t.Run(column, func(t *testing.T) {
			_, err := ownUsers(t, plainUsers+", "+column+" NOT NULL", withAttributes(nil))
			require.ErrorContains(t, err, `"`+strings.Trim(strings.Fields(column)[0], `"`)+`"`)
			require.ErrorContains(t, err, "under attributes")
		})
	}
}

// The guide says that a value goes in the column with its name. It did only
// when the manifest also described the whole table.
func TestProvision_AnAttributeGoesInTheColumnWithItsName(t *testing.T) {
	ddl := plainUsers + ", name text NOT NULL, branch int NOT NULL REFERENCES shelf_branches"
	read, err := ownUsers(t, ddl, withAttributes(map[string]string{"name": "Ada", "branch": "7"}))
	require.NoError(t, err)
	require.Equal(t, "Ada", read("name"))
	require.Equal(t, "7", read("branch"))

	_, err = ownUsers(t, plainUsers, withAttributes(map[string]string{"plan": "pro"}))
	require.ErrorContains(t, err, "has no column or json field for it")
	_, err = ownUsers(t, plainUsers, withAttributes(map[string]string{"role": "guest"}))
	require.ErrorContains(t, err, "has no column or json field for it", "the persona's own role is the one that counts")
}

// Whoever named a JSON column keeps the attributes there, also when a column has
// the name of one. A column that is required gets the value that was written.
func TestProvision_ATableWithAJSONColumnKeepsItsAttributesThere(t *testing.T) {
	read, err := ownUsers(t, plainUsers+", extra jsonb, plan int, name text NOT NULL",
		withAttributes(map[string]string{"plan": "pro", "name": "Ada"}))
	require.NoError(t, err)
	require.Equal(t, "pro", read("extra->>'plan'"))
	require.Equal(t, "true", read("plan IS NULL"))
	require.Equal(t, "Ada", read("name"))
}

// Which row it has to point to is the application's business.
func TestProvision_ARowTheDatabaseRefusesSaysWhatToDo(t *testing.T) {
	_, err := ownUsers(t, plainUsers+", branch int NOT NULL REFERENCES shelf_branches", withAttributes(nil))
	require.ErrorContains(t, err, `"branch"`)
	require.ErrorContains(t, err, "under attributes")
	require.ErrorContains(t, err, "login: none")

	// These two are settings of the test user, and are refused under attributes.
	for column, ddl := range map[string]string{
		"role":     "id serial PRIMARY KEY, email text NOT NULL, password text, role text NOT NULL",
		"phone":    "id serial PRIMARY KEY, email text NOT NULL, password text, role text, phone text NOT NULL",
		"password": "id serial PRIMARY KEY, email text NOT NULL, password text NOT NULL, role text",
	} {
		p := withAttributes(nil)
		p.Role, p.Login = "", schema.LoginMagicLink
		_, err := ownUsers(t, ddl, p)
		require.ErrorContains(t, err, `"`+column+`"`)
		require.NotContains(t, err.Error(), "attributes", column)
	}
	p := withAttributes(nil)
	p.Phone = "+1 555 01"
	read, err := ownUsers(t, "id serial PRIMARY KEY, email text NOT NULL, password text, role text NOT NULL, phone text NOT NULL", p)
	require.NoError(t, err)
	require.Equal(t, "admin +1 555 01", read("role || ' ' || phone"))
}
