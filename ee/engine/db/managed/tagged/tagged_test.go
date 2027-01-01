// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package tagged_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/ee/engine/db/managed/tagged"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestADatabaseIsFoundByItsNameAndThenByItsTag(t *testing.T) {
	fault := errors.New("no answer")
	for name, c := range map[string]struct {
		named      bool
		held       []provider.Resource
		look, list error
		want       provider.BranchState
		err        error
	}{
		"by its name":     {named: true, want: provider.BranchState{There: true, Name: "af-one"}},
		"renamed":         {held: []provider.Resource{{Kind: "instance", ID: "production", EnvID: "one"}}, want: provider.BranchState{There: true, Name: "production", Renamed: true}},
		"gone":            {held: []provider.Resource{{Kind: "instance", ID: "af-two", EnvID: "two"}, {Kind: "snapshot/x", ID: "s", EnvID: "one"}}, want: provider.BranchState{Name: "af-one"}},
		"no answer":       {look: fault, err: fault},
		"no answer later": {list: fault, err: fault},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tagged.BranchByRef(context.Background(), provider.Branch{EnvID: "one", ProviderRef: "af-one#attempt"}, "the region",
				func(_ context.Context, asked string) (bool, error) {
					require.Equal(t, "af-one", asked)
					return c.named, c.look
				},
				func(context.Context) ([]provider.Resource, error) { return c.held, c.list })
			require.ErrorIs(t, err, c.err)
			if c.err == nil {
				c.want.Account = "the region"
				require.Equal(t, c.want, got)
			}
		})
	}
}
