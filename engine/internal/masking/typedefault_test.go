package masking_test

// A default that picks a text transform for a column whose type cannot hold
// text gets the transform that fits the type, not a refusal. Nothing here
// touches a database: the CHECK case uses a fake prober that records what it
// was asked.

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

var canonicalUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// typeDefaultAssign plans one table with the default rules, or with the user
// rules given, and returns every assignment.
func typeDefaultAssign(t *testing.T, rules []masking.Rule, table masking.Table) []masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	return rs.Assign([]masking.Table{table})
}

func typeDefaultTable(columns ...masking.ColumnInfo) masking.Table {
	return masking.Table{Schema: "public", Name: "posts", Columns: columns, PrimaryKey: []string{"id"}}
}

func typeDefaultFind(t *testing.T, assignments []masking.Assignment, column string) masking.Assignment {
	t.Helper()
	for _, a := range assignments {
		if a.Column.Name == column {
			return a
		}
	}
	t.Fatalf("no assignment for column %s", column)
	return masking.Assignment{}
}

// uuidOnlyProber accepts a CHECK only when every value it is asked about is a
// canonical UUID. It records whether its first question was about UUID values,
// so a test can tell uuid_remap apart from hash_hex (a hex digest, not a UUID).
type uuidOnlyProber struct {
	evaluations   int
	firstAllUUIDs bool
	firstRecorded bool
}

func (p *uuidOnlyProber) Sample(ctx context.Context, t masking.Table, column masking.ColumnInfo, limit int) ([]*string, error) {
	vals := []string{
		"11111111-2222-4333-8444-555555555555",
		"66666666-7777-4888-9999-aaaaaaaaaaaa",
	}
	out := make([]*string, 0, len(vals))
	for i := range vals {
		out = append(out, &vals[i])
	}
	return out, nil
}

func (p *uuidOnlyProber) Evaluate(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, values []*string, wantExample bool) (masking.CheckResult, error) {
	p.evaluations++
	all := true
	rejected := 0
	for _, v := range values {
		if v != nil && !canonicalUUID.MatchString(*v) {
			all = false
			rejected++
		}
	}
	if !p.firstRecorded {
		p.firstRecorded = true
		p.firstAllUUIDs = all
	}
	return masking.CheckResult{OK: all, Rejected: rejected, Total: len(values)}, nil
}

func (p *uuidOnlyProber) Admissible(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, values []*string) ([]*string, error) {
	return nil, &masking.UnprovableError{Reason: "uuid prober: no synthetic inputs"}
}

func TestTypeDefault_UUIDLeaseTokenBecomesUUIDRemap(t *testing.T) {
	table := typeDefaultTable(
		masking.ColumnInfo{Name: "id", Type: "uuid"},
		masking.ColumnInfo{Name: "lease_token", Type: "uuid", Nullable: true},
	)
	assignments := typeDefaultAssign(t, nil, table)
	lease := typeDefaultFind(t, assignments, "lease_token")

	require.Equal(t, "uuid_remap", lease.Transform)
	require.Empty(t, lease.Problem, "a default that fits the type must not be refused")
	require.False(t, lease.Unmatched)
	require.True(t, lease.FromDefault)
	require.Contains(t, lease.Why, "hash_hex", "the old reason is kept")
	require.Contains(t, lease.Why, "uuid_remap is used")

	for _, u := range masking.Undecided(assignments) {
		require.NotEqual(t, "lease_token", u.Column.Name, "it must not be listed as needing a decision")
	}

	rules := masking.DraftRules([]masking.Table{table}, assignments)
	var drafted *masking.Rule
	for i := range rules {
		if rules[i].Column == "lease_token" {
			drafted = &rules[i]
		}
	}
	require.NotNil(t, drafted, "DraftRules must write a rule for the column")
	require.Equal(t, "uuid_remap", drafted.Transform)
}

func TestTypeDefault_BigintPhoneNumberBecomesIntFPE(t *testing.T) {
	table := typeDefaultTable(
		masking.ColumnInfo{Name: "id", Type: "uuid"},
		masking.ColumnInfo{Name: "phone_number", Type: "bigint", Nullable: true},
	)
	assignments := typeDefaultAssign(t, nil, table)
	phone := typeDefaultFind(t, assignments, "phone_number")

	require.Equal(t, "int_fpe", phone.Transform)
	require.Empty(t, phone.Problem)
	require.Contains(t, phone.Why, "int_fpe is used")
	require.Contains(t, phone.Why, "phone", "the old transform is named in the reason")
}

func TestTypeDefault_UniqueUUIDStaysUnique(t *testing.T) {
	table := typeDefaultTable(
		masking.ColumnInfo{Name: "id", Type: "uuid"},
		masking.ColumnInfo{Name: "lease_token", Type: "uuid", Unique: true},
	)
	lease := typeDefaultFind(t, typeDefaultAssign(t, nil, table), "lease_token")

	require.Equal(t, "uuid_remap", lease.Transform)
	require.Empty(t, lease.Problem, "uuid_remap keeps values distinct, so no uniqueness refusal")
}

// int_fpe does not keep values distinct, so a unique integer column is not
// given it. The column stays refused, as it was before this change.
func TestTypeDefault_UniqueIntegerIsNotGivenIntFPE(t *testing.T) {
	table := typeDefaultTable(
		masking.ColumnInfo{Name: "id", Type: "uuid"},
		masking.ColumnInfo{Name: "phone_number", Type: "bigint", Unique: true},
	)
	phone := typeDefaultFind(t, typeDefaultAssign(t, nil, table), "phone_number")

	require.NotEqual(t, "int_fpe", phone.Transform)
	require.NotEmpty(t, phone.Problem, "a unique integer column must still be refused")
}

// R1: a rule a person wrote is never rewritten. It keeps its refusal.
func TestTypeDefault_UserRuleIsNeverRewritten(t *testing.T) {
	table := typeDefaultTable(
		masking.ColumnInfo{Name: "id", Type: "uuid"},
		masking.ColumnInfo{Name: "lease_token", Type: "uuid", Nullable: true},
	)
	user := []masking.Rule{{Column: "lease_token", Transform: "hash_hex", Why: "the person wrote this"}}
	lease := typeDefaultFind(t, typeDefaultAssign(t, user, table), "lease_token")

	require.Equal(t, "hash_hex", lease.Transform, "a user rule must not be rewritten")
	require.Contains(t, lease.Problem, "hash_hex writes text", "the typeMismatch refusal must stand")
	require.Contains(t, lease.Problem, "uuid")
	require.NotContains(t, lease.Why, "uuid_remap is used")
}

// R4: numeric, decimal, real, double precision, money, date and timestamp
// columns keep their Problem. Their fitting transforms keep the real value
// roughly, which is a decision for a person.
func TestTypeDefault_NonIntegerTypesKeepTheirProblem(t *testing.T) {
	types := []string{
		"numeric", "decimal", "real", "double precision", "money",
		"date", "timestamp", "timestamp with time zone",
	}
	for _, typ := range types {
		t.Run(typ, func(t *testing.T) {
			table := typeDefaultTable(
				masking.ColumnInfo{Name: "id", Type: "uuid"},
				masking.ColumnInfo{Name: "phone_number", Type: typ, Nullable: true},
			)
			phone := typeDefaultFind(t, typeDefaultAssign(t, nil, table), "phone_number")

			require.NotEqual(t, "int_fpe", phone.Transform)
			require.NotEqual(t, "uuid_remap", phone.Transform)
			require.NotEmpty(t, phone.Problem, "type %s must keep its refusal", typ)
		})
	}
}

// R2: a column a built in rule recognised as sensitive is never kept, and the
// replacement writes a different value.
func TestTypeDefault_SensitiveColumnsAreNeverPreserved(t *testing.T) {
	table := typeDefaultTable(
		masking.ColumnInfo{Name: "id", Type: "uuid"},
		masking.ColumnInfo{Name: "lease_token", Type: "uuid", Nullable: true},
		masking.ColumnInfo{Name: "run_token", Type: "uuid", Nullable: true},
		masking.ColumnInfo{Name: "phone_number", Type: "bigint", Nullable: true},
	)
	for _, a := range typeDefaultAssign(t, nil, table) {
		require.NotEqual(t, masking.PreserveTransform, a.Transform, "column %s must not be preserved", a.Column.Name)
		require.NotEqual(t, "nullify", a.Transform, "column %s must not be emptied by this change", a.Column.Name)
	}
	for _, column := range []string{"lease_token", "run_token"} {
		require.Equal(t, "uuid_remap", typeDefaultFind(t, typeDefaultAssign(t, nil, table), column).Transform)
	}
	require.Equal(t, "int_fpe", typeDefaultFind(t, typeDefaultAssign(t, nil, table), "phone_number").Transform)
}

// R5: a CHECK on the column is probed against the new transform, not the
// text one. The first question the prober gets must be UUID values, which only
// uuid_remap writes.
func TestTypeDefault_CheckIsProbedAgainstUUIDRemap(t *testing.T) {
	table := typeDefaultTable(
		masking.ColumnInfo{Name: "id", Type: "uuid"},
		masking.ColumnInfo{Name: "lease_token", Type: "uuid"},
	)
	table.Checks = []masking.Check{{
		Name:       "posts_lease_token_check",
		Definition: "CHECK (lease_token <> '00000000-0000-0000-0000-000000000000'::uuid)",
		Columns:    []string{"lease_token"},
	}}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	prober := &uuidOnlyProber{}
	assignments := rs.Probing(prober).Assign([]masking.Table{table})
	lease := typeDefaultFind(t, assignments, "lease_token")

	require.Greater(t, prober.evaluations, 0, "the CHECK must be probed")
	require.True(t, prober.firstAllUUIDs, "the first probe must run uuid_remap, not hash_hex")
	require.Equal(t, "uuid_remap", lease.Transform)
	require.True(t, lease.ChecksProven, "the probe passed, so the check is proven")
	require.Empty(t, lease.Problem)
}

// The new transform never shows up as a Problem by itself: a plan that
// refuses nothing but a uuid default lists nothing as undecided.
func TestTypeDefault_NothingUndecidedForUUIDDefaults(t *testing.T) {
	table := typeDefaultTable(
		masking.ColumnInfo{Name: "id", Type: "uuid"},
		masking.ColumnInfo{Name: "lease_token", Type: "uuid", Nullable: true},
		masking.ColumnInfo{Name: "run_token", Type: "uuid", Nullable: true},
	)
	assignments := typeDefaultAssign(t, nil, table)
	for _, u := range masking.Undecided(assignments) {
		require.False(t, strings.HasSuffix(u.Column.Name, "_token"), "%s must not need a decision", u.Column.Name)
	}
}
