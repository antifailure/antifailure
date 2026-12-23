// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package compliance

// One sequence, every organization.
//
// audit_entries.seq is the table's own sequence, and the table holds every
// organization's entries. The chain is per organization: an entry carries the
// hash of the entry before it IN ITS OWN ORGANIZATION, which is the row the
// control plane reads under that organization's lock before it appends. So an
// organization's entries are numbered 4, 9, 10, 17, with everybody else's
// entries, and every transaction that took a number and rolled back, in
// between.
//
// The verifier reads one organization and used to report every one of those
// gaps as a break. A break of any kind fails the control, so on a control
// plane holding two organizations the audit chain read "broken, an entry was
// altered or removed after it was written" for both of them, about a log
// nobody had touched. Every chain this package was tested on was numbered
// 1, 2, 3, including the one the database test seeds, where the two
// organizations are written one after the other.
//
// A gap says nothing here that the link does not. An entry removed from the
// middle of an organization's chain leaves the next one pointing at a hash
// that is gone, whatever the numbers are, and that is still found.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// chainAt builds one organization's valid chain at the sequence numbers given,
// which is what its entries look like when other organizations are writing to
// the same table.
func chainAt(t *testing.T, org string, seqs ...int64) []AuditEntry {
	t.Helper()
	var out []AuditEntry
	previous := ""
	base := time.Date(2026, 8, 27, 9, 0, 0, 0, time.UTC)
	for _, seq := range seqs {
		entry := AuditEntry{
			Seq: seq, OrgID: org, ActorLabel: "someone", Action: "environment.created",
			TargetType: "environment", TargetID: "env", Origin: "engine",
			Detail:     json.RawMessage(`{"branch":"main"}`),
			OccurredAt: base.Add(time.Duration(seq) * time.Minute), PrevHash: previous,
		}
		entry.EntryHash = entry.hash()
		previous = entry.EntryHash
		out = append(out, entry)
	}
	return out
}

const (
	orgOne = "11111111-1111-1111-1111-111111111111"
	orgTwo = "22222222-2222-2222-2222-222222222222"
)

func TestAnotherOrganizationsEntriesAreNotABreakInThisOnes(t *testing.T) {
	// Two organizations appending in turn, and one number nobody holds
	// because the transaction that took it rolled back.
	one := chainAt(t, orgOne, 1, 3, 5, 8)
	two := chainAt(t, orgTwo, 2, 4, 7, 9)

	for name, chain := range map[string][]AuditEntry{"the first": one, "the second": two} {
		report := VerifyChain(nil, chain)
		require.Empty(t, report.Breaks,
			"%s organization's untouched chain was reported as broken because the "+
				"sequence numbers between its entries belong to somebody else", name)
		require.Equal(t, 4, report.Entries)
	}

	// The same through a window, where the anchor is the entry before it.
	anchor := one[0]
	require.Empty(t, VerifyChain(&anchor, one[1:]).Breaks)

	// And through the pack, which is what a person reads and what the exit
	// code is taken from.
	report := Packs()["soc2"].Evaluate(Evidence{Org: orgOne, Audit: VerifyChain(nil, one)})
	for _, result := range report.Results {
		if result.Control.Check == CheckAuditChain {
			require.Equal(t, StateEvidenced, result.State,
				"an untouched audit log was reported as %q: %s", result.State, result.Detail)
		}
	}
	require.False(t, report.Failed())
}

func TestARemovedEntryIsStillFoundWhereTheNumbersAlreadyHadGaps(t *testing.T) {
	// It has to be able to say no on exactly the log the test above describes.
	// The third entry is deleted with a privileged connection: the fourth still
	// points at it, and that is the break, with or without consecutive numbers.
	chain := chainAt(t, orgOne, 1, 3, 5, 8, 12)
	removed := append(append([]AuditEntry{}, chain[:2]...), chain[3:]...)

	report := VerifyChain(nil, removed)
	kinds := map[string]int64{}
	for _, b := range report.Breaks {
		kinds[b.Kind] = b.Seq
	}
	require.Equal(t, int64(8), kinds["broken_link"],
		"the entry after the removed one points at a hash that is gone, and that was not reported")
	require.Equal(t, int64(8), kinds["missing"],
		"the break does not say where the removed entry would have been")
	require.Len(t, report.Breaks, 2, "an intact link elsewhere in the chain was reported as a break")
}
