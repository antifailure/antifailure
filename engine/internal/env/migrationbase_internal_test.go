package env

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// The fake has no server. A missing catalog must not count as an empty plan.
type migrationDB struct{ *onceDB }

func (d migrationDB) ConnString(ctx context.Context, b provider.Branch, mode provider.ConnMode) (secret.Value, error) {
	if b.ProviderRef == "" {
		return secret.Value{}, context.Canceled
	}
	return d.onceDB.ConnString(ctx, b, mode)
}

func TestMigrationBaseRunsItsOwnCommandAndCleansUp(t *testing.T) {
	isolateGuardRegistry(t)
	db := migrationDB{&onceDB{fakeDB: newFakeDB("acmedb"), did: &[]string{}}}
	head := strings.Replace(registeredManifest, "    port:", "    migrate: node new.js\n    port:", 1)
	f := orderFixtureWith(t, db, head)
	repo := checkout{t: t, root: f.o.opts.Root}
	repo.git("init", "-q", "-b", "main")
	repo.write("antifailure.yaml", strings.Replace(head, "new.js", "old.js", 1))
	repo.commit()
	repo.git("checkout", "-qb", "feature")
	repo.write("antifailure.yaml", head)
	repo.commit()
	id, err := f.o.GoldenIdentity()
	require.NoError(t, err)
	db.goldens = []provider.GoldenVersion{
		{ID: "gv_test", Provenance: id, Verified: true},
		{ID: "gv_other", Provenance: id, Verified: true, CreatedAt: time.Now()},
	}
	opts := BaselineTwinOptions{Golden: "gv_test", TTL: time.Hour}
	got := f.o.StartMigrationBase(t.Context(), opts, MigrationExit{table: "orders", column: "id"})
	require.Empty(t, got.Reason)
	require.Equal(t, opts.Golden, got.Golden)
	require.Empty(t, got.Columns)
	require.Len(t, f.rt.ups, 1)
	require.Equal(t, "node old.js", f.rt.ups[0].Services[0].Migrate)
	require.Equal(t, "node new.js", f.o.opts.Manifest.Services[0].Migrate)
	require.NotEqual(t, f.o.EnvID(), f.rt.ups[0].EnvID)
	require.Contains(t, f.rt.down, f.rt.ups[0].EnvID)
	require.Empty(t, db.branches)
	// The fake runtime does not implement deletion by journal entry.
	require.Len(t, got.Leftover, 1)
	require.Contains(t, got.Leftover[0].Line, f.rt.ups[0].EnvID)

	opts.BaseRef = "unavailable"
	got = f.o.StartMigrationBase(t.Context(), opts, MigrationExit{})
	require.Empty(t, got.Golden)
	require.NotEmpty(t, got.Reason)
	require.Len(t, f.rt.ups, 1)
}

func TestMigrationBaseRequiresTheMigratingService(t *testing.T) {
	services := []schema.Service{{Name: "db", Migrate: "migrate"}}
	up := &Result{NewDatabase: true, Golden: "gv_test", Services: []provider.RunningService{{Name: "web", Ready: true}}}
	require.False(t, startedOn(up, "gv_test", services))
	up.Services = append(up.Services, provider.RunningService{Name: "db", Ready: true})
	require.True(t, startedOn(up, "gv_test", services))
	require.False(t, startedOn(up, "gv_other", services))
	up.NewDatabase = false
	require.False(t, startedOn(up, "gv_test", services))
}

func TestMigrationExitKeepsOnlyConstraintEvidence(t *testing.T) {
	m := &schema.Manifest{Services: []schema.Service{{Name: "web", Migrate: "sh migrate.sh"}}}
	read := func(log string) (MigrationExit, string) {
		return ReadMigrationExit(m, aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", "1\n"+log))
	}
	for _, tc := range []struct{ message, table, column, constraint string }{
		{`null value in column "id" of relation "orders" violates not-null constraint`, "orders", "id", ""},
		{`column "id" of relation "orders" contains null values`, "orders", "id", ""},
		{`could not create unique index "orders_key"`, "", "", "orders_key"},
		{`duplicate key value violates unique constraint "orders_key"`, "", "", "orders_key"},
		{`check constraint "positive" of relation "orders" is violated by some row`, "orders", "", "positive"},
		{`new row for relation "orders" violates check constraint "positive"`, "orders", "", "positive"},
		{`insert or update on table "orders" violates foreign key constraint "buyer"`, "orders", "", "buyer"},
		{`update or delete on table "users" violates foreign key constraint "buyer" on table "orders"`, "orders", "", "buyer"},
	} {
		f, why := read("002.sql statement 4: ERROR: " + tc.message + "\nDETAIL: Failing row contains (private).")
		require.Empty(t, why)
		require.Equal(t, tc.table, f.table)
		require.Equal(t, tc.column, f.column)
		require.Equal(t, tc.constraint, f.constraint)
		require.Equal(t, "002.sql statement 4", f.Where)
		require.Equal(t, "ERROR: "+tc.message, f.Message)
	}
	for _, log := range []string{
		`ERROR: invalid input syntax for integer: "private"`,
		"DETAIL: Failing row contains (private)\nERROR: " + `column "id" of relation "orders" contains null values`,
		"ERROR: " + `column "id" of relation "orders" contains null values` + "\nERROR: another failure",
	} {
		f, why := read(log)
		require.NotEmpty(t, why)
		require.Empty(t, f)
		require.NotContains(t, why, "private")
	}
}

func TestMigrationMaskingNeedsEveryColumn(t *testing.T) {
	key := masking.Assignment{Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Name: "key"}, Transform: "string_remap", Link: "shared"}
	parent := key
	parent.Table.Name = "users"
	fk := MigrationExit{fact: "references", constraint: "buyer"}
	require.Empty(t, fk.MaskingReason([]masking.Assignment{key, parent}))
	require.NotEmpty(t, fk.MaskingReason([]masking.Assignment{key}))
	parent.Link = "different"
	require.Contains(t, fk.MaskingReason([]masking.Assignment{key, parent}), "public.orders.key")
	parent.Transform = "empty_string"
	reason := MigrationExit{fact: "uniqueness"}.MaskingReason([]masking.Assignment{key, parent})
	require.Contains(t, reason, "public.users.key")
	require.NotContains(t, reason, "orders")
	require.NotEmpty(t, MigrationExit{fact: "the check constraint"}.MaskingReason([]masking.Assignment{key}))
}
