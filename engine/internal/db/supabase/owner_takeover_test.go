package supabase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// These tests cover what happens to an environment branch's owner when the
// branch is reset (a found branch, or a create that lost a race) and when the
// owner cannot be recorded. They need the live fixture, as the other live
// tests do: the branches are real databases, and the Management API is the
// fake in testutil/fakes, which can plant a racing create and refuse the
// annotation write.

const (
	takeoverProd    = "takeoverprodref"
	takeoverEnv     = "takeover-env"
	takeoverVersion = "20260101000000-takeover1"
	takeoverNewGold = "20260102000000-takeover2"
	takeoverMarker  = "takeover_marker"
)

// takeoverRig is one fake Management API over one source (golden) database and
// one target database that every environment branch reaches.
type takeoverRig struct {
	api    *fakes.SupabaseAPI
	p      *Provider
	tgtURL string
	env    string // the branch name the environment takes
}

// newTakeoverRig makes the fake, the golden versions takeoverVersion and
// takeoverNewGold (both copied from the same source database), and a provider.
func newTakeoverRig(t *testing.T) *takeoverRig {
	t.Helper()
	srcURL, tgtURL := stageSourceDBs(t)

	var mu sync.Mutex
	goldenRefs := map[string]bool{}
	api := fakes.NewSupabaseAPI(t, fakes.SupabaseAPIOptions{
		ProductionRef:   takeoverProd,
		DefaultBranchID: "default-main-id",
		DBHost:          "db.branch.supabase.co",
		DBPort:          5432,
		DBUser:          "postgres",
		DBPass:          "postgres",
		PostgresVersion: "17.6.1.054",
		OnCreate: func(name, id, ref string) {
			if len(name) >= len(PrefixGolden) && name[:len(PrefixGolden)] == PrefixGolden {
				mu.Lock()
				goldenRefs[ref] = true
				mu.Unlock()
			}
		},
	})

	for _, v := range []string{takeoverVersion, takeoverNewGold} {
		body, err := json.Marshal(map[string]any{"branch_name": PrefixGolden + v, "persistent": true})
		require.NoError(t, err)
		resp, err := http.Post(api.URL()+"/projects/"+takeoverProd+"/branches", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusCreated, resp.StatusCode)
	}

	p, err := New(Options{
		Token:        secrets.New("sbp_fake"),
		ProjectRef:   takeoverProd,
		BaseURL:      api.URL(),
		Clock:        clock.New(),
		SeedSQL:      "SELECT 1",
		Version:      17,
		PollInterval: 10 * time.Millisecond,
		PollTimeout:  30 * time.Second,
		ConnOverride: func(d Detail) secrets.Value {
			mu.Lock()
			defer mu.Unlock()
			if goldenRefs[d.Ref] {
				return secrets.New(srcURL)
			}
			return secrets.New(tgtURL)
		},
	})
	require.NoError(t, err)
	return &takeoverRig{api: api, p: p, tgtURL: tgtURL, env: takeoverEnv}
}

// name is the branch name the environment takes.
func (r *takeoverRig) name() string { return PrefixEnv + branchSafe(r.env) }

// takeoverOwner is an owner record whose times survive the annotation's
// RFC 3339 encoding unchanged.
func takeoverOwner(hash string) provider.OwnerRecord {
	now := time.Now().UTC().Truncate(time.Second)
	return provider.OwnerRecord{
		OwnerHash: hash,
		HostHash:  "host-" + hash,
		PID:       4242,
		Created:   now,
		Expires:   now.Add(time.Hour),
	}
}

// requireOwner fails unless the environment's branch is recorded under want.
func (r *takeoverRig) requireOwner(t *testing.T, want provider.OwnerRecord, ref string) provider.ExistingBranch {
	t.Helper()
	got, found, err := r.p.Existing(context.Background(), r.env)
	require.NoError(t, err)
	require.True(t, found, "the environment branch must exist")
	require.Equal(t, want.OwnerHash, got.Owner.OwnerHash)
	require.Equal(t, want.HostHash, got.Owner.HostHash)
	require.True(t, want.Expires.Equal(got.Owner.Expires), "expires: want %s got %s", want.Expires, got.Owner.Expires)
	if ref != "" {
		require.Equal(t, ref, got.Branch.ProviderRef)
	}
	return got
}

// plantMarker writes a table the golden does not have into the target database,
// standing for the data an earlier run left behind.
func (r *takeoverRig) plantMarker(t *testing.T) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), r.tgtURL)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(context.Background(),
		"CREATE TABLE IF NOT EXISTS public."+takeoverMarker+" (id int PRIMARY KEY); INSERT INTO public."+takeoverMarker+" VALUES (1) ON CONFLICT DO NOTHING")
	require.NoError(t, err)
}

// markerCount is how many marker tables the target database holds (0 or 1).
func (r *takeoverRig) markerCount(t *testing.T) int {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), r.tgtURL)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	var n int
	err = conn.QueryRow(context.Background(),
		"SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = $1", takeoverMarker).Scan(&n)
	require.NoError(t, err)
	return n
}

// requireGoldenData fails unless the target holds the golden's probe row, which
// only a restore of the golden puts there.
func (r *takeoverRig) requireGoldenData(t *testing.T) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), r.tgtURL)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	var id int
	require.NoError(t, conn.QueryRow(context.Background(), "SELECT id FROM public.stage_probe ORDER BY id LIMIT 1").Scan(&id))
	require.Equal(t, 1, id)
}

// annotationOf is the git_branch value a create by owner writes.
func annotationOf(o provider.OwnerRecord) string {
	return annotationFromOwner(o).String()
}

// requireRaceLost checks the refusal of a create that lost a race to another
// owner: AF-DB-051, and no reference to the branch.
func requireRaceLost(t *testing.T, b provider.Branch, err error) {
	t.Helper()
	require.Error(t, err)
	var ae *aferrors.Error
	require.True(t, errors.As(err, &ae), "the refusal must be an AF error, got %v", err)
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Empty(t, b.ProviderRef, "a refused create must carry no reference")
}

func TestResetOfAFoundBranchRecordsTheNewOwner(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB := takeoverOwner("owner-a"), takeoverOwner("owner-b")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)
	r.requireOwner(t, ownerA, first.ProviderRef)

	r.plantMarker(t)
	// B takes over A's branch, which is allowed only as the owner B decided against.
	expectA := provider.WithExpectedOwner(provider.WithOwner(ctx, ownerB), ownerA.OwnerHash)
	second, err := r.p.Branch(expectA, takeoverNewGold, r.env)
	require.NoError(t, err)
	require.Equal(t, first.ProviderRef, second.ProviderRef, "the reset reuses the branch")
	require.Equal(t, takeoverNewGold, second.From)

	got := r.requireOwner(t, ownerB, second.ProviderRef)
	require.Equal(t, takeoverNewGold, got.Branch.From, "the annotation carries the new version")
	require.Equal(t, 0, r.markerCount(t), "the previous run's data is gone")
	r.requireGoldenData(t)
}

func TestResetWithoutAnOwnerIsRefusedAndLeavesTheAnnotation(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA := takeoverOwner("owner-a")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)

	// A caller with no owner in its context may not reset a found branch, so
	// the branch and its annotation stay as they are.
	again, err := r.p.Branch(ctx, takeoverVersion, r.env)
	requireRaceLost(t, again, err)
	r.requireOwner(t, ownerA, first.ProviderRef)
}

func TestResetFailsClosedWhenTheOwnerCannotBeRecorded(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB := takeoverOwner("owner-a"), takeoverOwner("owner-b")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)
	r.plantMarker(t)

	// The takeover is expected by B's decision, so only the failing PATCH stops it.
	expectA := provider.WithExpectedOwner(provider.WithOwner(ctx, ownerB), ownerA.OwnerHash)
	r.api.FailGitBranchPatch(true)
	b, err := r.p.Branch(expectA, takeoverNewGold, r.env)
	r.api.FailGitBranchPatch(false)

	require.Error(t, err)
	require.Empty(t, b.ProviderRef, "a branch whose owner was not recorded carries no reference")
	require.Equal(t, 1, r.markerCount(t), "no reset happened, so the planted data is still there")
	r.requireOwner(t, ownerA, first.ProviderRef)
}

func TestCreateRaceLostToAnotherOwnerIsRefusedWithNoReference(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB := takeoverOwner("owner-a"), takeoverOwner("owner-b")

	r.api.PlantOnNextCreate(r.name(), annotationOf(ownerA))
	b, err := r.p.Branch(provider.WithOwner(ctx, ownerB), takeoverVersion, r.env)
	requireRaceLost(t, b, err)

	// The planted branch is A's, untouched: owner still A and it is the only row.
	got := r.requireOwner(t, ownerA, "")
	rows := 0
	for _, row := range r.api.Rows() {
		if row.Name == r.name() {
			rows++
			require.Equal(t, got.Branch.ProviderRef, row.ID)
		}
	}
	require.Equal(t, 1, rows)
}

func TestCreateRaceWonByOurOwnEarlierCreateResetsAndFills(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerB := takeoverOwner("owner-b")

	// The earlier create of this same owner won the race and left data behind.
	r.api.PlantOnNextCreate(r.name(), annotationOf(ownerB))
	r.plantMarker(t)

	b, err := r.p.Branch(provider.WithOwner(ctx, ownerB), takeoverVersion, r.env)
	require.NoError(t, err)
	require.NotEmpty(t, b.ProviderRef)
	require.Equal(t, 0, r.markerCount(t), "the branch was reset, so the earlier data is gone")
	r.requireGoldenData(t)
	r.requireOwner(t, ownerB, b.ProviderRef)
}

func TestCreateRaceWithNoOwnerInContextIsRefused(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA := takeoverOwner("owner-a")

	// A caller with no owner loses the create race to another process. Its
	// branch is not reset, because nothing says the caller may take it.
	r.api.PlantOnNextCreate(r.name(), annotationOf(ownerA))
	r.plantMarker(t)

	b, err := r.p.Branch(ctx, takeoverVersion, r.env)
	requireRaceLost(t, b, err)
	require.Equal(t, 1, r.markerCount(t), "the found branch is not reset")
	r.requireOwner(t, ownerA, "")
}

// TestCreateRaceBothOrders runs the race with the roles swapped: the branch is
// planted for owner first, and the caller is second. A caller that does not own
// the planted branch is refused; the owner of the planted branch resets it.
func TestCreateRaceBothOrders(t *testing.T) {
	roles := []struct{ planted, caller string }{
		{planted: "owner-a", caller: "owner-b"},
		{planted: "owner-b", caller: "owner-a"},
	}
	for _, role := range roles {
		role := role
		t.Run(role.planted+"_planted_"+role.caller+"_calls", func(t *testing.T) {
			r := newTakeoverRig(t)
			ctx := context.Background()
			planted := takeoverOwner(role.planted)
			caller := takeoverOwner(role.caller)

			r.api.PlantOnNextCreate(r.name(), annotationOf(planted))
			b, err := r.p.Branch(provider.WithOwner(ctx, caller), takeoverVersion, r.env)
			requireRaceLost(t, b, err)
			r.requireOwner(t, planted, "")
		})
		t.Run(role.caller+"_owns_the_planted_branch", func(t *testing.T) {
			r := newTakeoverRig(t)
			ctx := context.Background()
			own := takeoverOwner(role.caller)

			r.api.PlantOnNextCreate(r.name(), annotationOf(own))
			r.plantMarker(t)
			b, err := r.p.Branch(provider.WithOwner(ctx, own), takeoverVersion, r.env)
			require.NoError(t, err)
			require.NotEmpty(t, b.ProviderRef)
			require.Equal(t, 0, r.markerCount(t))
			r.requireOwner(t, own, b.ProviderRef)
		})
	}
}

// TestCreateRaceWithAnUnownedBranchIsRefused covers a branch whose annotation
// names a From and EnvID but no owner. A caller that carries an owner must not
// take it over.
func TestCreateRaceWithAnUnownedBranchIsRefused(t *testing.T) {
	// The second caller carries an owner whose hash is empty. An empty hash must
	// not match an unowned branch, which is what a bare comparison would allow.
	callers := map[string]provider.OwnerRecord{
		"owner-b":    takeoverOwner("owner-b"),
		"empty-hash": takeoverOwner(""),
	}
	for name, caller := range callers {
		caller := caller
		t.Run(name, func(t *testing.T) {
			r := newTakeoverRig(t)
			ctx := context.Background()

			legacy := annotation{From: takeoverVersion, EnvID: r.env}.String()
			r.api.PlantOnNextCreate(r.name(), legacy)
			b, err := r.p.Branch(provider.WithOwner(ctx, caller), takeoverVersion, r.env)
			requireRaceLost(t, b, err)

			got, found, err := r.p.Existing(ctx, r.env)
			require.NoError(t, err)
			require.True(t, found)
			require.Empty(t, got.Owner.OwnerHash, "the planted branch must stay unowned")
			require.Equal(t, takeoverVersion, got.Branch.From, "the planted annotation is untouched")
		})
	}
}

// TestResetRecordsExpiryAndHostOfTheNewOwner asserts every owner field of the
// new owner after a takeover, not only the hash.
func TestResetRecordsExpiryAndHostOfTheNewOwner(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA := takeoverOwner("owner-a")
	ownerB := takeoverOwner("owner-b")
	ownerB.PID = 9191
	ownerB.Created = ownerB.Created.Add(-time.Minute)
	ownerB.Expires = ownerB.Expires.Add(3 * time.Hour)

	_, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)
	_, err = r.p.Branch(provider.WithExpectedOwner(provider.WithOwner(ctx, ownerB), ownerA.OwnerHash), takeoverVersion, r.env)
	require.NoError(t, err)

	got, found, err := r.p.Existing(ctx, r.env)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, ownerB.OwnerHash, got.Owner.OwnerHash)
	require.Equal(t, ownerB.HostHash, got.Owner.HostHash)
	require.Equal(t, ownerB.PID, got.Owner.PID)
	require.True(t, ownerB.Created.Equal(got.Owner.Created), "created: want %s got %s", ownerB.Created, got.Owner.Created)
	require.True(t, ownerB.Expires.Equal(got.Owner.Expires), "expires: want %s got %s", ownerB.Expires, got.Owner.Expires)
	require.True(t, got.HasOwner)
}
