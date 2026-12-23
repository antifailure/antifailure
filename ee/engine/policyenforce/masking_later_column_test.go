// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package policyenforce_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/ee/engine/policyenforce"
	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// A required pattern is asked about every column it names, wherever the
// unmasked one stands among them.
//
// The failure that earned this file: with CheckMasking looking only at the first
// matching column, every test in ee/engine stayed green. The test that masks one
// of two email columns leaves public.contacts.email unmasked, and the columns
// are sorted before they are asked about, so the unmasked one was always first.
// An organization requiring *.email would have been told its rule held while
// every email column after the first was copied as production had it.
//
// ee/engine/cmd/af runs the same case through the shipped binary and a real
// Postgres.
func TestEveryColumnAPatternNamesHasToBeMasked(t *testing.T) {
	t.Parallel()

	// In the order they are asked about.
	emails := []string{
		"public.accounts.email", "public.contacts.email", "public.orders.email", "public.users.email",
	}
	hook := policyenforce.NewHook(policyenforce.Policy{
		RequiredMaskedColumns: []string{"*.email"},
	}, nil)

	// Every subset of them left unmasked, so the first, a middle one, the last
	// and any several of them are each a case.
	for bits := range 1 << len(emails) {
		var masked, unmasked []string
		for i, column := range emails {
			if bits&(1<<i) != 0 {
				unmasked = append(unmasked, column)
			} else {
				masked = append(masked, column)
			}
		}
		t.Run(fmt.Sprintf("unmasked %v", unmasked), func(t *testing.T) {
			t.Parallel()
			catalog := append([]string{"public.users.id"}, emails...)
			// The catalogue in the opposite order, because the answer must not
			// rest on the order a database was read in.
			slices.Reverse(catalog)

			err := hook.CheckMasking(licensed(t), extension.MaskingRequest{
				Repository: "acme/app", Branch: "main", EnvID: "af-1", RulesHash: "h1",
				MaskedColumns: masked, CatalogColumns: catalog,
			})
			if len(unmasked) == 0 {
				require.NoError(t, err, "a plan masking every email column was refused")
				return
			}
			var refusal *policyenforce.Refusal
			require.ErrorAs(t, err, &refusal, "a plan leaving %v readable satisfied *.email", unmasked)
			require.Equal(t, "required masking", refusal.Policy)
			// Every one of them, so that the person fixing it is not sent back
			// once for each, and none that is already masked.
			for _, column := range unmasked {
				require.Contains(t, refusal.Detail, column)
			}
			for _, column := range masked {
				require.NotContains(t, refusal.Detail, column)
			}
		})
	}
}

// The same for the list of patterns: the second is asked about when the first
// is satisfied.
func TestALaterPatternIsAskedAboutWhenAnEarlierOneIsSatisfied(t *testing.T) {
	t.Parallel()
	req := maskingRequest()
	req.CatalogColumns = append(req.CatalogColumns, "public.users.phone")

	hook := policyenforce.NewHook(policyenforce.Policy{
		RequiredMaskedColumns: []string{"*.email", "*.phone"},
	}, nil)
	err := hook.CheckMasking(licensed(t), req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "public.users.phone")
}
