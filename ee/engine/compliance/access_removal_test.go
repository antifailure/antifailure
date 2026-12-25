// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package compliance

// A member removal, as the control plane records one.
//
// The access removal control asks whether a removed member's sessions were
// revoked, and it used to answer by looking for a second audit entry, a
// session revocation carrying the same target as the removal. The control
// plane has never written that pair. Removing a member revokes their sessions
// in the same transaction and records ONE entry: member.removed, targeted at
// the member's login, with the number of sessions revoked in its detail. The
// only session.revoked entries it writes are for a single session and are
// targeted at that session's id, which is never a login.
//
// So every real removal read as a removal with no revocation, the control
// reported FAILED, and the command exited with the code a nightly job watches,
// for an organization doing exactly what the control asks. The seed this
// package's database test runs on writes the pair by hand, which is why that
// test passed.
//
// The entries below are the ones the control plane writes, field for field,
// and the last test in this file reads the control plane's source to hold
// that true.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// removalOf is the entry members.remove writes in web/apps/api.
func removalOf(login string, sessionsRevoked int) AuditEntry {
	detail, _ := json.Marshal(map[string]any{"role": "member", "sessionsRevoked": sessionsRevoked})
	return AuditEntry{
		Action: "member.removed", TargetType: "member", TargetID: login,
		Origin: "web", Detail: detail,
	}
}

// accessControl evaluates the access removal control over a set of entries.
func accessControl(t *testing.T, entries []AuditEntry) Result {
	t.Helper()
	report := Packs()["soc2"].Evaluate(Evidence{Access: accessFrom(entries)})
	for _, result := range report.Results {
		if result.Control.Check == CheckAccessRemoval {
			return result
		}
	}
	require.Fail(t, "the SOC 2 pack has no access removal control to evaluate")
	return Result{}
}

func TestARemovalTheControlPlaneRecordedIsNotReportedAsLeavingASessionLive(t *testing.T) {
	entries := []AuditEntry{
		removalOf("octocat", 2),
		// A member with no live session at all. Nothing to revoke is not a
		// session left working.
		removalOf("hubot", 0),
		// Somebody else's single session, revoked on its own. Its target is the
		// session, so it says nothing about either removal.
		{Action: "session.revoked", TargetType: "session", TargetID: "5f0c1a52-8d0b-4c1e-9a53-0d6a2a4f6c11", Origin: "web"},
	}

	access := accessFrom(entries)
	require.Equal(t, 2, access.Removals)
	require.Zero(t, access.RemovalsWithoutSessionRevoke,
		"a removal that revoked its member's sessions in the same transaction was counted "+
			"as one that left them working")

	result := accessControl(t, entries)
	require.Equal(t, StateEvidenced, result.State,
		"the control reported %q for removals that revoked every session: %s", result.State, result.Detail)
}

func TestARemovalThatRecordsNoRevocationIsStillReported(t *testing.T) {
	// It has to be able to say no. A removal whose entry does not say the
	// sessions went with it, and which nothing else in the period revoked, is
	// the failure this control exists to find.
	bare := AuditEntry{
		Action: "member.removed", TargetType: "member", TargetID: "octocat",
		Origin: "web", Detail: json.RawMessage(`{"role":"member"}`),
	}
	entries := []AuditEntry{bare, removalOf("hubot", 1)}

	access := accessFrom(entries)
	require.Equal(t, 2, access.Removals)
	require.Equal(t, 1, access.RemovalsWithoutSessionRevoke)
	require.Equal(t, StateFailed, accessControl(t, entries).State)

	// A count that is not a count is not evidence either: the detail is free
	// JSON, and "sessionsRevoked": "yes" is not the control plane's entry.
	odd := bare
	odd.Detail = json.RawMessage(`{"role":"member","sessionsRevoked":"all of them"}`)
	require.Equal(t, 1, accessFrom([]AuditEntry{odd}).RemovalsWithoutSessionRevoke)
}

func TestSigningAPersonOutEverywhereCountsForTheirRemoval(t *testing.T) {
	// The other way the control plane ends somebody's sessions: one entry for
	// every session a person holds, targeted at the same login a removal is.
	bare := AuditEntry{
		Action: "member.removed", TargetType: "member", TargetID: "octocat",
		Origin: "web", Detail: json.RawMessage(`{"role":"member"}`),
	}
	signedOut := AuditEntry{
		Action: "session.revoked_for_person", TargetType: "member", TargetID: "octocat",
		Origin: "web", Detail: json.RawMessage(`{"sessions":3}`),
	}
	require.Zero(t, accessFrom([]AuditEntry{bare, signedOut}).RemovalsWithoutSessionRevoke)

	// For that person and nobody else.
	other := signedOut
	other.TargetID = "hubot"
	require.Equal(t, 1, accessFrom([]AuditEntry{bare, other}).RemovalsWithoutSessionRevoke)
}

func TestASignOutBeforeTheRemovalDoesNotCountForIt(t *testing.T) {
	// A sign out ends the sessions that existed then. The member can sign in
	// again before being removed, so only a revocation at or after the
	// removal shows the removal's sessions ended.
	bare := AuditEntry{
		Action: "member.removed", TargetType: "member", TargetID: "octocat",
		Origin: "web", Detail: json.RawMessage(`{"role":"member"}`),
	}
	signedOut := AuditEntry{
		Action: "session.revoked_for_person", TargetType: "member", TargetID: "octocat",
		Origin: "web", Detail: json.RawMessage(`{"sessions":1}`),
	}
	require.Equal(t, 1, accessFrom([]AuditEntry{signedOut, bare}).RemovalsWithoutSessionRevoke,
		"a sign out recorded before the removal was taken as ending the removal's sessions")
	require.Zero(t, accessFrom([]AuditEntry{signedOut, bare, signedOut}).RemovalsWithoutSessionRevoke)
}

func TestTheControlPlaneStillRecordsARemovalTheWayThisReadsIt(t *testing.T) {
	// The two halves live in different languages and nothing else compares
	// them, which is how one came to wait for an entry the other never wrote.
	// This reads the mutation itself: the removal entry, and the count of
	// revoked sessions in its detail.
	source := filepath.Join("..", "..", "..", "web", "apps", "api", "src", "routers", "index.ts")
	raw, err := os.ReadFile(source)
	if err != nil {
		t.Skipf("skipped: %s is not in this checkout, so the control plane's side cannot be read", source)
	}
	text := string(raw)

	at := strings.Index(text, "action: 'member.removed'")
	require.GreaterOrEqual(t, at, 0,
		"the control plane no longer records member.removed, so the access removal control reads nothing")
	entry := text[at:]
	if end := strings.Index(entry, "})"); end >= 0 {
		entry = entry[:end]
	}
	require.Contains(t, entry, removalSessionsKey,
		"the removal entry no longer carries the number of sessions revoked with it, which is "+
			"what the access removal control reads")
}
