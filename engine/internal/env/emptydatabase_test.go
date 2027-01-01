package env

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type catalogState struct{ occupied, busy, failed bool }
type catalogAnswer struct{ value, failed bool }

func (r catalogAnswer) Scan(dest ...any) error {
	if r.failed {
		return errors.New("private-canary")
	}
	*dest[0].(*bool) = r.value
	return nil
}
func (c *catalogState) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	if strings.Contains(query, "pg_try_advisory_lock") {
		return catalogAnswer{value: !c.busy}
	}
	if !strings.Contains(query, "pg_catalog.pg_class") {
		return catalogAnswer{failed: true}
	}
	return catalogAnswer{value: c.occupied, failed: c.failed}
}

func TestEmptyBranchCommands(t *testing.T) {
	for _, tc := range []struct {
		name string
		db   catalogState
		fail bool
		want []string
	}{
		{"fresh", catalogState{}, false, []string{"create", "upgrade", "upgrade"}},
		{"table with no rows", catalogState{occupied: true}, false, []string{"upgrade", "upgrade"}},
		{"other creator", catalogState{busy: true}, true, nil},
		{"cannot inspect", catalogState{failed: true}, true, nil},
		{"create fails", catalogState{}, true, []string{"create"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := provider.EnvSpec{OnEmptyDatabase: func(ctx context.Context, run func() error) error { return createOnEmpty(ctx, &tc.db, run) }}
			svc := provider.ServiceSpec{CreateIfEmpty: "create", Migrate: "upgrade"}
			var calls []string
			run := func(cmd string) error {
				calls = append(calls, cmd)
				if cmd == "create" {
					if tc.fail {
						return errors.New("create failed")
					}
					tc.db.occupied = true
				}
				return nil
			}
			err := spec.RunMigration(t.Context(), svc, run)
			if tc.fail {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "private-canary")
			} else {
				require.NoError(t, err)
				require.NoError(t, spec.RunMigration(t.Context(), svc, run))
			}
			require.Equal(t, tc.want, calls)
		})
	}
	require.Error(t, emptyDatabaseCheck(secrets.Value{})(t.Context(), func() error { t.Fatal("ran without a database"); return nil }))
}

func TestPublicAddressIsNotASecret(t *testing.T) {
	svc := schema.Service{Name: "web", Kind: schema.ServiceWeb, Env: []schema.EnvVar{{Name: "ROOT_URL", PublicURL: true}}}
	m := &schema.Manifest{Services: []schema.Service{svc}}
	require.Empty(t, requiredSecretCandidates(m))
	require.Empty(t, svc.Env[0].StoredName("web"))
	resolved, err := secrets.Resolve(t.Context(), secrets.NewChain(), secrets.Request{Services: secrets.DeclaredFor(m)})
	require.NoError(t, err)
	require.Empty(t, resolved.Missing)
	require.Empty(t, resolved.Resolutions)
	spec := serviceSpec(svc, "test")
	applyResolved([]provider.ServiceSpec{spec}, resolved)
	require.Equal(t, []string{"ROOT_URL"}, spec.PublicURLNames)
	require.NotContains(t, spec.Env, "ROOT_URL")
}

func TestFirstDatabaseCause(t *testing.T) {
	o := &Orchestrator{opts: Options{Redactor: redact.New()}}
	sharing(o, true)
	o.opts.Redactor.Register("private-canary")
	detail := "boot\npsycopg2.errors.UndefinedTable: relation orders does not exist\n  alter table orders private-canary\n" + strings.Repeat("at frame\n", 60) + "DatabaseError: current transaction is aborted"
	got, _ := o.shareStart(provider.Env{Services: []provider.RunningService{{Detail: detail}}}, nil)
	require.Contains(t, got.Services[0].Detail, "relation orders does not exist")
	require.NotContains(t, got.Services[0].Detail, "private-canary")
	require.Contains(t, got.Services[0].Detail, "current transaction is aborted")
}

func TestCreateRejectsAnotherDatabase(t *testing.T) {
	spec := provider.EnvSpec{MigrationDatabaseURL: secrets.New("postgres://copy/db"), OnEmptyDatabase: func(context.Context, func() error) error { t.Fatal("wrong target was inspected"); return nil }}
	s := provider.ServiceSpec{Name: "site", Migrate: "upgrade", CreateIfEmpty: "create", Env: map[string]secrets.Value{"DATABASE_URL": secrets.New("postgres://other/db")}}
	err := spec.RunMigration(t.Context(), s, func(string) error { t.Fatal("wrong target was used"); return nil })
	require.ErrorContains(t, err, "DATABASE_URL")
	require.NotContains(t, err.Error(), "other")
}

func TestEmptyValueSurvivesResolution(t *testing.T) {
	var s schema.Service
	require.NoError(t, json.Unmarshal([]byte(`{"name":"helper","env":[{"name":"OPTION","value":""},{"name":"MISSING"}]}`), &s))
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"value":""`)
	resolved, err := secrets.Resolve(t.Context(), secrets.NewChain(secrets.NewProvidedSource("test", map[string]string{"OPTION": "wrong"})), secrets.Request{Services: secrets.DeclaredFor(&schema.Manifest{Services: []schema.Service{s}})})
	require.NoError(t, err)
	require.Len(t, resolved.Missing, 1)
	require.Equal(t, "MISSING", resolved.Missing[0].Name)
	specs := []provider.ServiceSpec{serviceSpec(s, "test")}
	applyResolved(specs, resolved)
	require.Contains(t, specs[0].Env, "OPTION")
	require.Empty(t, specs[0].Env["OPTION"].Reveal())
}
