package xata

import (
	"context"
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Xata does not say whether a child branch takes its parent's password. If it
// does, the connection string of a copy holds the password of the database it
// was copied from. So the two are compared, and a copy that has its parent's is
// given one of its own before anything is handed its address.

// ours reports whether this provider made a branch, which is the only kind
// whose password it may change.
func ours(b Branch) bool {
	if b.Parent() == "" {
		return false
	}
	for _, prefix := range []string{PrefixCandidate, PrefixGolden, PrefixEnv} {
		if strings.HasPrefix(b.Name, prefix) {
			return true
		}
	}
	return false
}

// discard removes a copy that did not come to be, after reading it back: the
// identifier came from an answer, and an answer can name the wrong branch.
// One that cannot be read stays, and the next refresh sweeps it.
func (p *Provider) discard(ctx context.Context, id string) {
	if id == "" {
		return
	}
	if b, err := p.client.GetBranch(ctx, id); err == nil && b.ID == id && ours(b) {
		_ = p.client.DeleteBranch(ctx, id)
	}
}

// ownLogin makes sure that a copy opens with a password no branch above it
// has, and rotates its password when one does.
func (p *Provider) ownLogin(ctx context.Context, id string) error {
	b, err := p.client.GetBranch(ctx, id)
	if err != nil {
		return fmt.Errorf("db.xata: read branch %s before looking at its password: %w", id, err)
	}
	if id == "" || b.ID != id || !ours(b) {
		return fmt.Errorf("db.xata: branch %q (%s) is not a copy this provider made, so its password was not changed", b.Name, b.ID)
	}
	own, inherited, err := p.inheritsLogin(ctx, id, func(Branch) bool { return true })
	if err != nil || !inherited {
		return err
	}
	if err := p.client.RotateCredentials(ctx, id, own); err != nil {
		return fmt.Errorf("db.xata: the copy opens with the password of the branch it came from, and giving it one of its own "+
			"failed. The API key needs the credentials:write scope for that: %w", err)
	}
	_, inherited, err = p.inheritsLogin(ctx, id, func(Branch) bool { return true })
	if err != nil {
		return err
	}
	if inherited {
		return fmt.Errorf("db.xata: Xata reported a new password for branch %s, and it is still the password of a branch above it", id)
	}
	return nil
}

// inheritsLogin compares the password of a copy with those of the branches
// above it that compare selects.
func (p *Provider) inheritsLogin(ctx context.Context, id string, compare func(Branch) bool) (Credentials, bool, error) {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return Credentials{}, false, err
	}
	byID := make(map[string]Branch, len(branches))
	for _, b := range branches {
		byID[b.ID] = b
	}
	own, err := p.client.Credentials(ctx, id)
	if err != nil {
		return Credentials{}, false, err
	}
	if own.Password == "" {
		return own, false, fmt.Errorf("db.xata: branch %s returned credentials with no password", id)
	}
	at, compared := byID[id], 0
	for range branches {
		parent, ok := byID[at.Parent()]
		if !ok {
			break
		}
		if compare(parent) {
			theirs, err := p.client.Credentials(ctx, parent.ID)
			if err != nil {
				return own, false, fmt.Errorf("db.xata: compare the copy's password with that of branch %s: %w", parent.ID, err)
			}
			compared++
			if theirs.Password == own.Password {
				return own, true, nil
			}
		}
		at = parent
	}
	if compared == 0 {
		return own, false, fmt.Errorf("db.xata: the project reports no branch that %s came from, so its password cannot be compared", id)
	}
	return own, false, nil
}

// requireOwnLogin refuses the address of a copy that opens with the password
// of the database it came from. It changes nothing, because an application may
// be connected with that password now.
func (p *Provider) requireOwnLogin(ctx context.Context, b provider.Branch) error {
	p.mu.Lock()
	checked := p.checked[b.ProviderRef]
	p.mu.Unlock()
	if checked {
		return nil
	}
	_, inherited, err := p.inheritsLogin(ctx, b.ProviderRef, func(above Branch) bool { return !ours(above) })
	if err != nil {
		return err
	}
	if inherited {
		return fmt.Errorf("db.xata: the copy for environment %q was made by an earlier version and still opens with the "+
			"password of the database it was copied from. Run af down and then af up to get one with a password of its own", b.EnvID)
	}
	p.mu.Lock()
	p.checked[b.ProviderRef] = true
	p.mu.Unlock()
	return nil
}
