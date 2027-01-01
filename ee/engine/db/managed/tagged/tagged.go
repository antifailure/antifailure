// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

// Package tagged answers provider.BranchFinder for a cloud where the reference of a database
// is its name and the environment is on a tag. Somebody can rename a database there, and
// then nothing has the old name. The tag stays.
package tagged

import (
	"context"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// BranchByRef looks for the database by its name, and when nothing has that, by its tag.
func BranchByRef(
	ctx context.Context, b provider.Branch, account string,
	exists func(ctx context.Context, name string) (bool, error),
	inventory func(context.Context) ([]provider.Resource, error),
) (provider.BranchState, error) {
	name, _, _ := strings.Cut(b.ProviderRef, "#") // behind it is the attempt that made it
	state := provider.BranchState{Account: account, Name: name}
	var err error
	if state.There, err = exists(ctx, name); err != nil || state.There || b.EnvID == "" {
		return state, err
	}
	held, err := inventory(ctx)
	if err != nil {
		return state, err
	}
	for _, r := range held {
		if r.EnvID == b.EnvID && !strings.HasPrefix(r.Kind, "snapshot/") {
			state.There, state.Name, state.Renamed = true, r.ID, r.ID != name
			break
		}
	}
	return state, nil
}
