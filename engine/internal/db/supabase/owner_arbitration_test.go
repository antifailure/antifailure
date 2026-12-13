package supabase

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// These tests cover arbitration between machines that share one project. A
// found environment branch is reset only for the owner the caller decided
// against, or for its own owner; anything else is refused before a write. They
// use the takeover rig from owner_takeover_test.go and the same live fixture.

// writeCount is how many requests that change anything the fake API has seen
// so far. A refusal must leave it where it was.
func (r *takeoverRig) writeCount() int {
	n := 0
	for _, req := range r.api.Requests() {
		if req.Method != http.MethodGet {
			n++
		}
	}
	return n
}

// requireTakeoverRefused checks a refusal of a found branch: AF-DB-051, and no
// reference, so nothing journals or destroys the branch.
func requireTakeoverRefused(t *testing.T, b provider.Branch, err error) {
	t.Helper()
	requireRaceLost(t, b, err)
}

func TestFoundBranchOwnedByAnotherIsRefusedByTheProvider(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB := takeoverOwner("owner-a"), takeoverOwner("owner-b")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)
	r.plantMarker(t)
	writes := r.writeCount()

	// B saw the branch and has no expectation: the provider must not reset it.
	b, err := r.p.Branch(provider.WithOwner(ctx, ownerB), takeoverNewGold, r.env)
	requireTakeoverRefused(t, b, err)
	require.Equal(t, writes, r.writeCount(), "a refused takeover sends no write")
	require.Equal(t, 1, r.markerCount(t), "the owner's data is untouched")
	r.requireOwner(t, ownerA, first.ProviderRef)
}

func TestFoundBranchIsTakenOverWhenTheOwnerIsTheExpectedOne(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB := takeoverOwner("owner-a"), takeoverOwner("owner-b")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)
	r.plantMarker(t)

	expect := provider.WithExpectedOwner(provider.WithOwner(ctx, ownerB), ownerA.OwnerHash)
	second, err := r.p.Branch(expect, takeoverNewGold, r.env)
	require.NoError(t, err)
	require.Equal(t, first.ProviderRef, second.ProviderRef, "the takeover reuses the branch")
	require.Equal(t, 0, r.markerCount(t), "the branch was reset")
	r.requireGoldenData(t)
	r.requireOwner(t, ownerB, second.ProviderRef)
}

func TestExpectedOwnerThatDoesNotMatchIsRefused(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB, ownerC := takeoverOwner("owner-a"), takeoverOwner("owner-b"), takeoverOwner("owner-c")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)

	// After B's decision was made, C takes the branch over.
	require.NoError(t, r.p.client.SetAnnotation(ctx, first.ProviderRef, annotationFromOwner(ownerC)))
	r.plantMarker(t)
	writes := r.writeCount()

	// B decided against A. The branch now belongs to C, so B must be refused.
	expect := provider.WithExpectedOwner(provider.WithOwner(ctx, ownerB), ownerA.OwnerHash)
	b, err := r.p.Branch(expect, takeoverNewGold, r.env)
	requireTakeoverRefused(t, b, err)
	require.Equal(t, writes, r.writeCount(), "a refused takeover sends no write")
	require.Equal(t, 1, r.markerCount(t))
	r.requireOwner(t, ownerC, first.ProviderRef)
}

func TestUnownedFoundBranchNeedsAnEmptyExpectation(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerB := takeoverOwner("owner-b")

	// A legacy branch: created with no owner in the context, so it has none.
	first, err := r.p.Branch(ctx, takeoverVersion, r.env)
	require.NoError(t, err)
	got, found, err := r.p.Existing(ctx, r.env)
	require.NoError(t, err)
	require.True(t, found)
	require.Empty(t, got.Owner.OwnerHash, "the legacy branch must be unowned")
	r.plantMarker(t)
	writes := r.writeCount()

	// Without an expectation, an unowned branch is refused.
	b, err := r.p.Branch(provider.WithOwner(ctx, ownerB), takeoverNewGold, r.env)
	requireTakeoverRefused(t, b, err)
	require.Equal(t, writes, r.writeCount())
	require.Equal(t, 1, r.markerCount(t))

	// An empty expectation says the caller decided against an unowned branch.
	expect := provider.WithExpectedOwner(provider.WithOwner(ctx, ownerB), "")
	taken, err := r.p.Branch(expect, takeoverNewGold, r.env)
	require.NoError(t, err)
	require.Equal(t, first.ProviderRef, taken.ProviderRef)
	require.Equal(t, 0, r.markerCount(t))
	r.requireOwner(t, ownerB, taken.ProviderRef)
}

// TestFoundBranchWithNoOwnerInContextIsRefused covers fail closed: a caller
// without an owner may not reset a found branch, on the found path or on the
// create path that lost a race, even when it carries an expectation.
func TestFoundBranchWithNoOwnerInContextIsRefused(t *testing.T) {
	ownerA := takeoverOwner("owner-a")

	t.Run("found_path", func(t *testing.T) {
		r := newTakeoverRig(t)
		ctx := context.Background()
		first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
		require.NoError(t, err)
		r.plantMarker(t)
		writes := r.writeCount()

		b, err := r.p.Branch(ctx, takeoverNewGold, r.env)
		requireTakeoverRefused(t, b, err)
		b, err = r.p.Branch(provider.WithExpectedOwner(ctx, ownerA.OwnerHash), takeoverNewGold, r.env)
		requireTakeoverRefused(t, b, err)

		require.Equal(t, writes, r.writeCount())
		require.Equal(t, 1, r.markerCount(t))
		r.requireOwner(t, ownerA, first.ProviderRef)
	})

	t.Run("create_race_path", func(t *testing.T) {
		r := newTakeoverRig(t)
		ctx := context.Background()
		r.api.PlantOnNextCreate(r.name(), annotationOf(ownerA))
		r.plantMarker(t)

		b, err := r.p.Branch(ctx, takeoverVersion, r.env)
		requireTakeoverRefused(t, b, err)
		require.Equal(t, 1, r.markerCount(t), "the planted branch was not reset")
		r.requireOwner(t, ownerA, "")
	})
}

// TestBothMachinesSawAbsentOnlyOneSurvives: machine one creates the branch,
// machine two then reaches the same environment and must not take it.
func TestBothMachinesSawAbsentOnlyOneSurvives(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	m1, m2 := takeoverOwner("machine-one"), takeoverOwner("machine-two")

	created, err := r.p.Branch(provider.WithOwner(ctx, m1), takeoverVersion, r.env)
	require.NoError(t, err)
	r.plantMarker(t)

	b, err := r.p.Branch(provider.WithOwner(ctx, m2), takeoverNewGold, r.env)
	requireTakeoverRefused(t, b, err)
	require.Equal(t, 1, r.markerCount(t), "machine one's rows are intact")
	r.requireOwner(t, m1, created.ProviderRef)

	rows := 0
	for _, row := range r.api.Rows() {
		if row.Name == r.name() {
			rows++
		}
	}
	require.Equal(t, 1, rows, "exactly one branch exists for the environment")
}

func TestRenewMovesOnlyTheExpiry(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA := takeoverOwner("owner-a")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)

	renewed := ownerA
	renewed.Expires = ownerA.Expires.Add(2 * time.Hour)
	require.NoError(t, r.p.Renew(ctx, r.env, renewed))

	got := r.requireOwner(t, renewed, first.ProviderRef)
	require.Equal(t, takeoverVersion, got.Branch.From, "the golden the branch came from is unchanged")
	require.Equal(t, ownerA.PID, got.Owner.PID)
}

func TestRenewRefusesAnotherOwnersBranch(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB := takeoverOwner("owner-a"), takeoverOwner("owner-b")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)
	writes := r.writeCount()

	intruder := ownerB
	intruder.Expires = ownerB.Expires.Add(5 * time.Hour)
	err = r.p.Renew(ctx, r.env, intruder)
	require.Error(t, err)
	var ae *aferrors.Error
	require.True(t, errors.As(err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Equal(t, writes, r.writeCount(), "a refused renewal sends no write")
	r.requireOwner(t, ownerA, first.ProviderRef)
}

func TestRenewOfAnAbsentBranchIsANoOp(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	writes := r.writeCount()

	require.NoError(t, r.p.Renew(ctx, "takeover-absent", takeoverOwner("owner-a")))
	require.Equal(t, writes, r.writeCount(), "nothing is written for an absent branch")
	_, found, err := r.p.Existing(ctx, "takeover-absent")
	require.NoError(t, err)
	require.False(t, found)
}

func TestRenewFailsClosedWhenThePatchFails(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA := takeoverOwner("owner-a")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)

	renewed := ownerA
	renewed.Expires = ownerA.Expires.Add(2 * time.Hour)
	r.api.FailGitBranchPatch(true)
	err = r.p.Renew(ctx, r.env, renewed)
	r.api.FailGitBranchPatch(false)

	require.Error(t, err, "a renewal that cannot be recorded must be reported")
	r.requireOwner(t, ownerA, first.ProviderRef)
}

// TestRenewNeverShortensTheExpiry verifies that a renewal carrying an earlier
// expiry than the one already recorded keeps the later one.
func TestRenewNeverShortensTheExpiry(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA := takeoverOwner("owner-a")
	ownerA.Expires = ownerA.Created.Add(168 * time.Hour)

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)

	shorter := ownerA
	shorter.Expires = ownerA.Created.Add(24 * time.Hour)
	require.NoError(t, r.p.Renew(ctx, r.env, shorter))

	r.requireOwner(t, ownerA, first.ProviderRef)
}

// TestRenewExtendsAShorterExpiry verifies that a renewal carrying a later
// expiry than the one recorded moves the expiry forward.
func TestRenewExtendsAShorterExpiry(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA := takeoverOwner("owner-a")
	ownerA.Expires = ownerA.Created.Add(time.Hour)

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)

	longer := ownerA
	longer.Expires = ownerA.Created.Add(24 * time.Hour)
	require.NoError(t, r.p.Renew(ctx, r.env, longer))

	r.requireOwner(t, longer, first.ProviderRef)
}

// TestTakeoverThatLostThePatchRaceDoesNotFill simulates two machines taking the
// same found branch. Machine B's PATCH lands, then machine C's later PATCH
// overwrites the annotation before B reads it back. B must refuse without
// resetting or filling anything, and the branch must keep its old data.
func TestTakeoverThatLostThePatchRaceDoesNotFill(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB, ownerC := takeoverOwner("owner-a"), takeoverOwner("owner-b"), takeoverOwner("owner-c")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)
	r.plantMarker(t)

	var once sync.Once
	r.api.SetOnPatchGitBranch(func(id string) {
		once.Do(func() { r.api.SetGitBranch(id, annotationOf(ownerC)) })
	})
	defer r.api.SetOnPatchGitBranch(nil)

	takeover := provider.WithExpectedOwner(provider.WithOwner(ctx, ownerB), ownerA.OwnerHash)
	b, err := r.p.Branch(takeover, takeoverNewGold, r.env)
	requireTakeoverRefused(t, b, err)
	require.Equal(t, 1, r.markerCount(t), "the branch was not reset, so its data survives")
	r.requireOwner(t, ownerC, first.ProviderRef)
}

// TestTakeoverThatWonTheRaceFills is the control for the test above: with no
// later write, the takeover records its owner, re-reads it, and fills.
func TestTakeoverThatWonTheRaceFills(t *testing.T) {
	r := newTakeoverRig(t)
	ctx := context.Background()
	ownerA, ownerB := takeoverOwner("owner-a"), takeoverOwner("owner-b")

	first, err := r.p.Branch(provider.WithOwner(ctx, ownerA), takeoverVersion, r.env)
	require.NoError(t, err)
	r.plantMarker(t)

	takeover := provider.WithExpectedOwner(provider.WithOwner(ctx, ownerB), ownerA.OwnerHash)
	second, err := r.p.Branch(takeover, takeoverNewGold, r.env)
	require.NoError(t, err)
	require.Equal(t, first.ProviderRef, second.ProviderRef, "the takeover reuses the branch")
	require.Equal(t, 0, r.markerCount(t), "the branch was reset")
	r.requireGoldenData(t)
	r.requireOwner(t, ownerB, second.ProviderRef)
}
