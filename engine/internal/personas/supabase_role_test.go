package personas_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func memberPersona() schema.Persona {
	return schema.Persona{
		Name: "member", Email: "member@example.test", Role: "member",
		Login: schema.LoginPassword,
		Attributes: map[string]string{
			"plan": "pro",
		},
	}
}

func emptyRolePersona() schema.Persona {
	return schema.Persona{
		Name: "emptyrole", Email: "empty@example.test", Role: "",
		Login: schema.LoginPassword,
	}
}

func TestSupabaseHostedCreateRequestOmitsRoleKey(t *testing.T) {
	// Unit test (no database): SupabaseHosted CreateRequest body for persona
	// Role "member" contains no top level "role" key but user_metadata.role == "member".
	h := personas.SupabaseHosted{URL: "http://localhost:54321"}
	p := memberPersona()
	want := personas.Credentials{
		Password:   secrets.New("testpass123"),
		TOTPSecret: secrets.New(""),
	}
	req, err := h.CreateRequest("http://localhost:54321", p, want)
	require.NoError(t, err)
	require.NotNil(t, req.GetBody)
	body, err := req.GetBody()
	require.NoError(t, err)
	var payload map[string]any
	err = json.NewDecoder(body).Decode(&payload)
	require.NoError(t, err)
	// Top-level "role" must not be present (it would set the database role)
	_, hasRole := payload["role"]
	require.False(t, hasRole, "CreateRequest must not include top-level role key")
	// user_metadata must contain the application role
	userMeta, ok := payload["user_metadata"].(map[string]any)
	require.True(t, ok, "user_metadata must be present")
	roleVal, ok := userMeta["role"].(string)
	require.True(t, ok, "user_metadata.role must be present")
	require.Equal(t, "member", roleVal)
}

func TestSupabaseHostedUpdateRequestOmitsRoleKey(t *testing.T) {
	// Unit test (no database): SupabaseHosted UpdateRequest body for persona
	// Role "member" contains no top level "role" key but user_metadata.role == "member".
	h := personas.SupabaseHosted{URL: "http://localhost:54321"}
	p := memberPersona()
	want := personas.Credentials{
		Password:   secrets.New("testpass123"),
		TOTPSecret: secrets.New(""),
	}
	req, err := h.UpdateRequest("http://localhost:54321", "some-id", p, want)
	require.NoError(t, err)
	require.NotNil(t, req.GetBody)
	body, err := req.GetBody()
	require.NoError(t, err)
	var payload map[string]any
	err = json.NewDecoder(body).Decode(&payload)
	require.NoError(t, err)
	// Top-level "role" must not be present
	_, hasRole := payload["role"]
	require.False(t, hasRole, "UpdateRequest must not include top-level role key")
	// user_metadata must contain the application role
	userMeta, ok := payload["user_metadata"].(map[string]any)
	require.True(t, ok, "user_metadata must be present")
	roleVal, ok := userMeta["role"].(string)
	require.True(t, ok, "user_metadata.role must be present")
	require.Equal(t, "member", roleVal)
}

func TestSupabaseSchemeProvisionsWithAuthenticatedRoleAndAppRoleInMetadata(t *testing.T) {
	// Live test: provision persona with Role "member" through the Supabase scheme:
	// afterwards role column == 'authenticated' and raw_user_meta_data->>'role' == 'member'.
	conn, done := requireDatabase(t)
	defer done()
	freshSupabase(t, conn)
	ctx := context.Background()

	d := personas.NewDeriver("env-abc", personas.PasswordPolicy{})
	a := personas.NewSQLAdapter(conn, personas.SchemeSupabase, "Antifailure")

	got, err := personas.Provision(ctx, a, d, []schema.Persona{memberPersona()})
	require.NoError(t, err)
	require.Len(t, got.Accounts, 1)

	account := got.Accounts[0]
	require.False(t, account.Reconciled)
	require.NotEmpty(t, account.Subject)

	var dbRole string
	var meta map[string]any
	require.NoError(t, conn.QueryRow(ctx,
		`SELECT role, raw_user_meta_data FROM auth.users WHERE email = $1`, "member@example.test").
		Scan(&dbRole, &meta))

	require.Equal(t, "authenticated", dbRole, "database role must be 'authenticated'")
	require.Equal(t, "member", meta["role"], "raw_user_meta_data.role must be 'member'")
	require.Equal(t, "pro", meta["plan"], "other attributes must still be written")
}

func TestSupabaseSchemeReconcilesMaskedUserFixesRoleAndMergesMetadata(t *testing.T) {
	// Live test: an existing masked user row at the persona's address with role
	// 'member' and raw_user_meta_data '{"keep":"me"}': after reconcile role ==
	// 'authenticated', raw_user_meta_data has keep == "me" and role == "member".
	conn, done := requireDatabase(t)
	defer done()
	freshSupabase(t, conn)
	ctx := context.Background()

	// Pre-seed a masked real user with the wrong database role and some metadata
	_, err := conn.Exec(ctx, `
		INSERT INTO auth.users (id, email, aud, role, raw_user_meta_data, created_at, updated_at)
		VALUES (gen_random_uuid(), 'member@example.test', 'authenticated', 'member',
		        '{"keep":"me"}'::jsonb, now(), now())`)
	require.NoError(t, err)

	var before string
	require.NoError(t, conn.QueryRow(ctx,
		`SELECT id::text FROM auth.users WHERE email = 'member@example.test'`).Scan(&before))

	d := personas.NewDeriver("env-abc", personas.PasswordPolicy{})
	a := personas.NewSQLAdapter(conn, personas.SchemeSupabase, "Antifailure")
	got, err := personas.Provision(ctx, a, d, []schema.Persona{memberPersona()})
	require.NoError(t, err)

	require.True(t, got.Accounts[0].Reconciled)
	require.Equal(t, before, got.Accounts[0].Subject)

	var dbRole string
	var meta map[string]any
	require.NoError(t, conn.QueryRow(ctx,
		`SELECT role, raw_user_meta_data FROM auth.users WHERE id = $1::uuid`, before).
		Scan(&dbRole, &meta))

	require.Equal(t, "authenticated", dbRole, "database role must be fixed to 'authenticated' on reconcile")
	require.Equal(t, "me", meta["keep"], "existing metadata must be preserved")
	require.Equal(t, "member", meta["role"], "application role must be written to metadata")
}

func TestSupabaseSchemeEmptyPersonaRoleWritesAuthenticatedAndNoRoleKey(t *testing.T) {
	// Live test: persona with empty Role: role == 'authenticated' and no "role"
	// key in raw_user_meta_data.
	conn, done := requireDatabase(t)
	defer done()
	freshSupabase(t, conn)
	ctx := context.Background()

	d := personas.NewDeriver("env-abc", personas.PasswordPolicy{})
	a := personas.NewSQLAdapter(conn, personas.SchemeSupabase, "Antifailure")

	got, err := personas.Provision(ctx, a, d, []schema.Persona{emptyRolePersona()})
	require.NoError(t, err)
	require.Len(t, got.Accounts, 1)

	account := got.Accounts[0]
	require.NotEmpty(t, account.Subject)

	var dbRole string
	var meta map[string]any
	require.NoError(t, conn.QueryRow(ctx,
		`SELECT role, raw_user_meta_data FROM auth.users WHERE email = $1`, "empty@example.test").
		Scan(&dbRole, &meta))

	require.Equal(t, "authenticated", dbRole, "database role must be 'authenticated'")
	_, hasRole := meta["role"]
	require.False(t, hasRole, "raw_user_meta_data must not have a role key when persona Role is empty")
}

func TestGenericSchemeStillWritesPersonaRoleIntoRoleColumn(t *testing.T) {
	// Live test: regression guard for other adapters. The generic scheme with
	// Role column "role" still writes p.Role into it.
	conn, done := requireDatabase(t)
	defer done()
	ctx := context.Background()

	_, err := conn.Exec(ctx, `
		DROP TABLE IF EXISTS plain_users;
		CREATE TABLE plain_users (
		  id       bigserial PRIMARY KEY,
		  email    text NOT NULL UNIQUE,
		  password text,
		  role     text,
		  plan     text,
		  created_at timestamptz,
		  updated_at timestamptz
		)`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = conn.Exec(context.Background(), "DROP TABLE IF EXISTS plain_users") })

	scheme := personas.GenericScheme(personas.Table{
		Name: "plain_users", ID: "id", Email: "email",
		Password: "password", Role: "role",
		Attributes: map[string]string{"plan": "plan"},
		Timestamps: []string{"created_at", "updated_at"},
	}, nil)

	d := personas.NewDeriver("env-abc", personas.PasswordPolicy{})
	a := personas.NewSQLAdapter(conn, scheme, "Antifailure")

	p := memberPersona()
	p.Attributes = map[string]string{"plan": "pro"}

	_, err = personas.Provision(ctx, a, d, []schema.Persona{p})
	require.NoError(t, err)

	var dbRole, plan string
	require.NoError(t, conn.QueryRow(ctx,
		`SELECT role, plan FROM plain_users WHERE email = $1`, "member@example.test").
		Scan(&dbRole, &plan))

	require.Equal(t, "member", dbRole, "generic scheme must write persona Role into role column")
	require.Equal(t, "pro", plan)
}
