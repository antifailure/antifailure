package masking_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// unmatchedCheckLiveDDL defines tables for testing unmatched columns with CHECK constraints.
const unmatchedCheckLiveDDL = `
-- Table fb: unmatched NOT NULL free text with length check
CREATE TABLE fb (
	id integer PRIMARY KEY,
	message text NOT NULL CONSTRAINT fb_message_check CHECK (length(message) BETWEEN 1 AND 2000)
);
INSERT INTO fb (id, message) VALUES (1, 'some feedback');
INSERT INTO fb SELECT i, 'feedback '||i FROM generate_series(2,9) i;

-- Table fb2: unmatched nullable text with check allowing NULL or non-empty
CREATE TABLE fb2 (
	id integer PRIMARY KEY,
	message text CONSTRAINT fb2_message_check CHECK (message IS NULL OR length(message) > 0)
);
INSERT INTO fb2 (id, message) VALUES (1, 'hello'), (2, NULL);
INSERT INTO fb2 SELECT i, 'feedback '||i FROM generate_series(3,10) i;

-- Table slots: unmatched NOT NULL with regex check no candidate passes. The
-- second conjunct fixes the first seven characters. A generated value keeps
-- them with a chance of one in a million, so the probe rejects it even when
-- the probe has only the one inserted row to test with.
CREATE TABLE slots (
	id integer PRIMARY KEY,
	slot_val text NOT NULL CONSTRAINT slots_slot_val_check CHECK (slot_val ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}$' AND substr(slot_val, 1, 7) = '2026-01')
);
INSERT INTO slots (id, slot_val) VALUES (1, '2026-01-02T03:04:05');

-- Table cat: unmatched NOT NULL with enumerated check -> preserve
CREATE TABLE cat (
	id integer PRIMARY KEY,
	status text NOT NULL CONSTRAINT cat_status_check CHECK (status IN ('a','b'))
);
INSERT INTO cat (id, status) VALUES (1, 'a'), (2, 'b');

-- Table keys: unmatched hash with compound check, kind not rewritten
CREATE TABLE keys (
	id integer PRIMARY KEY,
	kind text NOT NULL,
	hash text,
	CONSTRAINT keys_check CHECK (
		(kind = 'key' AND hash IS NOT NULL AND length(hash) = 64) OR
		(kind = 'oauth' AND hash IS NULL)
	)
);
INSERT INTO keys (id, kind, hash) VALUES (1, 'key', '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef'), (2, 'oauth', NULL);
INSERT INTO keys SELECT i, 'key', repeat('a',63)||i FROM generate_series(3,9) i;

-- Table sess: unmatched text[] with cardinality check
CREATE TABLE sess (
	id integer PRIMARY KEY,
	paths text[] NOT NULL CONSTRAINT sess_paths_check CHECK (cardinality(paths) <= 100)
);
INSERT INTO sess (id, paths) VALUES (1, ARRAY['/a', '/b']);
`

// TestUnmatchedCheckLive tests that unmatched columns with CHECK constraints
// get the correct transform or Problem when a prober is available.
func TestUnmatchedCheckLive(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, unmatchedCheckLiveDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)
	byTableCol := map[string]*masking.Assignment{}
	for i := range assignments {
		key := assignments[i].Table.String() + "." + assignments[i].Column.Name
		byTableCol[key] = &assignments[i]
	}

	// fb.message: unmatched NOT NULL free text with length check keeps its shape
	fbMsg := byTableCol["public.fb.message"]
	require.NotNil(t, fbMsg, "fb.message assignment not found")
	require.Equal(t, "string_remap:shape", fbMsg.Transform, "fb.message should keep its shape")
	require.True(t, fbMsg.ChecksProven, "fb.message checks should be proven")
	require.True(t, fbMsg.ChecksSatisfied, "fb.message checks should be satisfied")
	require.Empty(t, fbMsg.Problem, "fb.message should have no Problem")
	require.False(t, fbMsg.Unmatched, "fb.message should not be unmatched")

	// fb2.message: unmatched nullable text with check allowing NULL or non-empty keeps its shape
	fb2Msg := byTableCol["public.fb2.message"]
	require.NotNil(t, fb2Msg, "fb2.message assignment not found")
	require.Equal(t, "string_remap:shape", fb2Msg.Transform, "fb2.message should keep its shape")
	require.True(t, fb2Msg.ChecksSatisfied, "fb2.message checks should be satisfied")
	require.Empty(t, fb2Msg.Problem, "fb2.message should have no Problem")

	// slots.slot_val: unmatched NOT NULL with regex check no candidate passes -> Problem
	slotsVal := byTableCol["public.slots.slot_val"]
	require.NotNil(t, slotsVal, "slots.slot_val assignment not found")
	require.Equal(t, "", slotsVal.Transform, "slots.slot_val should have no transform")
	require.False(t, slotsVal.Unmatched, "slots.slot_val should not be unmatched (has Problem)")
	require.NotEmpty(t, slotsVal.Problem, "slots.slot_val should have Problem")
	require.Contains(t, slotsVal.Problem, "slots_slot_val_check")
	require.Contains(t, slotsVal.Problem, "no built in transform passed")
	// A plain regular expression is tried as a matches: candidate, so the
	// Tried list names it. The candidate is named from the schema, not data.
	require.Contains(t, slotsVal.Problem, "Tried: ")
	require.Contains(t, slotsVal.Problem, "matches:^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}$ (fails:")

	// cat.status: unmatched NOT NULL with enumerated check -> preserve
	catStatus := byTableCol["public.cat.status"]
	require.NotNil(t, catStatus, "cat.status assignment not found")
	require.Equal(t, "preserve", catStatus.Transform, "cat.status should get preserve")
	// preserve doesn't set ChecksSatisfied/Proven because nothing is written
	require.Empty(t, catStatus.Problem, "cat.status should have no Problem")
	require.Contains(t, catStatus.Why, "category")

	// keys.hash: unmatched nullable text with compound check -> proven candidate with satisfies_checks
	keysHash := byTableCol["public.keys.hash"]
	require.NotNil(t, keysHash, "keys.hash assignment not found")
	require.Equal(t, "string_remap:shape", keysHash.Transform, "keys.hash gets a candidate the row wise check passes")
	require.True(t, keysHash.ChecksProven, "keys.hash checks should be proven")
	require.True(t, keysHash.ChecksSatisfied, "keys.hash checks should be satisfied")
	require.Empty(t, keysHash.Problem, "keys.hash should have no Problem")

	// keys.kind: NOT NULL text, unmatched, named by the keys_check constraint that ties
	// it to hash. Masking it would break the check (it must stay 'key' or
	// 'oauth'), no candidate passes, so it needs a decision and no rule is drafted.
	keysKind := byTableCol["public.keys.kind"]
	require.NotNil(t, keysKind, "keys.kind assignment not found")
	require.Equal(t, "", keysKind.Transform)
	require.NotEmpty(t, keysKind.Problem, "keys.kind needs a decision")
	require.Contains(t, keysKind.Problem, "keys_check")

	// sess.paths: unmatched text[] with cardinality check -> each:free_text with satisfies_checks
	sessPaths := byTableCol["public.sess.paths"]
	require.NotNil(t, sessPaths, "sess.paths assignment not found")
	require.Equal(t, "each:free_text", sessPaths.Transform, "sess.paths should get each:free_text")
	require.True(t, sessPaths.ChecksProven, "sess.paths checks should be proven")
	require.True(t, sessPaths.ChecksSatisfied, "sess.paths checks should be satisfied")
	require.Empty(t, sessPaths.Problem, "sess.paths should have no Problem")

	// The plan refuses exactly the two columns that need a decision: keys.kind
	// (masking it would break the check that ties it to hash) and slots.slot_val.
	plan := masking.BuildPlan(tables, assignments, "test")
	require.False(t, plan.Runnable(), "plan should not be runnable while two columns need a decision")
	require.Len(t, plan.Problems, 2)
	require.Equal(t, "kind", plan.Problems[0].Column.Name)
	require.Equal(t, "slot_val", plan.Problems[1].Column.Name)

	undecided := masking.Undecided(assignments)
	require.Len(t, undecided, 2)
	require.Equal(t, "public.keys", undecided[0].Table.String())
	require.Equal(t, "public.slots", undecided[1].Table.String())

	// Verify DraftRules emits NO rule for slots.slot_val
	draftedRules := masking.DraftRules(tables, assignments)
	for _, r := range draftedRules {
		require.NotEqual(t, "slots.slot_val", r.Table+"."+r.Column, "drafted file must not contain rule for refused column slots.slot_val")
	}

	// Verify other columns have rules in drafted file
	draftedByTableCol := map[string]masking.Rule{}
	for _, r := range draftedRules {
		draftedByTableCol[r.Table+"."+r.Column] = r
	}
	// fb.message keeps its proven replacement
	require.Equal(t, "string_remap:shape", draftedByTableCol["public.fb.message"].Transform)
	require.True(t, draftedByTableCol["public.fb.message"].SatisfiesChecks)
	// slots.slot_val should NOT be in drafted rules
	_, hasSlotsRule := draftedByTableCol["public.slots.slot_val"]
	require.False(t, hasSlotsRule, "slots.slot_val should not have a drafted rule")
}
