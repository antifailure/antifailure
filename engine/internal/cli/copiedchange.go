package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A priority hint alone is not evidence that a journey covers the change.
// Require application code owned by one service, without narrowing the plan.
func copiedChange(ctx context.Context, root string, m *schema.Manifest) (string, []string, error) {
	unavailable := fmt.Errorf("path unverified: need a complete local change to the journey service")
	prefix, err := projectgit.Output(ctx, root, "rev-parse", "--show-prefix")
	if err != nil || len(bytes.TrimRight(prefix, "\r\n")) != 0 || len(m.Checks) == 0 {
		return "", nil, unavailable
	}
	base, err := change.ResolveBase(ctx, root, func(string) string { return "" })
	if err != nil {
		return "", nil, unavailable
	}
	commit := change.ResolveCommit(ctx, root, base)
	if commit == base || commit == "" {
		return "", nil, unavailable
	}
	profile, err := change.ForRepo(ctx, m, change.Source{Root: root, Base: commit, WorkingTree: true})
	if err != nil || profile.Everything || profile.Truncated || profile.Files == 0 || len(profile.Unclassified) > 0 || !profile.Selects(change.CheckWorkflows) {
		return "", nil, unavailable
	}
	service := m.Checks[0].Service
	// A rename is one diff entry but both paths need code and ownership evidence.
	paths := map[string]bool{}
	code := map[string]bool{}
	for _, fact := range profile.Facts {
		paths[fact.Path] = true
		switch fact.Surface {
		case change.SurfaceCode:
			if !slices.Equal(change.DeploymentOwners(fact.Path, fact.Surface, m), []string{service}) {
				return "", nil, unavailable
			}
			code[fact.Path] = true
		case change.SurfaceService:
			if fact.Subject != service {
				return "", nil, unavailable
			}
		default:
			return "", nil, unavailable
		}
	}
	p := planForChange(m, os.DirFS(root), profile)
	if len(code) != len(paths) || len(code) < profile.Files || p.Migration || p.Masking || p.Load || p.Faults || p.NewDatabase {
		return "", nil, unavailable
	}
	tree, err := change.Fingerprint(ctx, root)
	if err != nil || tree == "" {
		return "", nil, unavailable
	}
	return pathID(commit + "\x00" + tree), p.Priority, nil
}
