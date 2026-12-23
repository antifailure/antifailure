package neon

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A Neon branch takes the roles of its parent with their passwords, unless the
// parent is a protected branch. The connection string of a copy would then
// hold the password of the database it was copied from, and Neon answers for
// both at one address. So a copy gets a password of its own before anything is
// handed its address, and no address is handed out for one that has none.

// ours reports whether this provider made a branch, which is the only kind
// whose password it may change.
func ours(b Branch) bool {
	if b.Default || b.Primary || b.ParentID == "" {
		return false
	}
	for _, prefix := range []string{PrefixCandidate, PrefixGolden, PrefixEnv} {
		if strings.HasPrefix(b.Name, prefix) {
			return true
		}
	}
	return false
}

// discard removes a copy that did not come to be. It reads the branch back
// first for the same reason giveOwnLogin does. One that cannot be read stays,
// and the next refresh sweeps it.
func (p *Provider) discard(ctx context.Context, id string) {
	if id == "" {
		return
	}
	if b, err := p.client.GetBranch(ctx, id); err == nil && b.ID == id && ours(b) {
		_ = p.client.DeleteBranch(ctx, id)
	}
}

// giveOwnLogin sets a new password on a copy and proves that it is not the
// password of anything the copy came from.
//
// The branch is read back by its identifier first. The identifier came from an
// answer of Neon's, and if that answer named the wrong branch, this is where it
// shows, before a password is changed.
func (p *Provider) giveOwnLogin(ctx context.Context, id string) error {
	b, err := p.client.GetBranch(ctx, id)
	if err != nil {
		return fmt.Errorf("db.neon: read branch %s before giving it a password of its own: %w", id, err)
	}
	if id == "" || b.ID != id || !ours(b) {
		return fmt.Errorf("db.neon: branch %q (%s) is not a copy this provider made, so its password was not changed", b.Name, b.ID)
	}
	if err := p.client.ResetPassword(ctx, id, p.role); err != nil {
		return fmt.Errorf("db.neon: give the copy a password of its own: %w", err)
	}
	inherited, err := p.inheritsLogin(ctx, id)
	if err != nil {
		return err
	}
	if inherited {
		return fmt.Errorf("db.neon: Neon reported a new password for branch %s, and the password of the branch it came from still opens it", id)
	}
	return nil
}

// inheritsLogin reports whether the password of a copy is the password of a
// branch this provider did not make: the one the copy descends from, or the
// project's default one.
func (p *Provider) inheritsLogin(ctx context.Context, id string) (bool, error) {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return false, err
	}
	byID := make(map[string]Branch, len(branches))
	origins := map[string]bool{}
	for _, b := range branches {
		byID[b.ID] = b
		if b.Default || b.Primary {
			origins[b.ID] = true
		}
	}
	at, known := byID[id]
	if !known {
		return false, fmt.Errorf("db.neon: branch %s is not in the project, so its password cannot be compared", id)
	}
	for range branches {
		parent, ok := byID[at.ParentID]
		if !ok {
			break
		}
		if !ours(parent) {
			origins[parent.ID] = true
		}
		at = parent
	}
	if len(origins) == 0 {
		return false, fmt.Errorf("db.neon: project %s reports no branch that %s came from, so its password cannot be compared", p.client.ProjectID, id)
	}
	own, err := p.password(ctx, id)
	if err != nil {
		return false, err
	}
	for origin := range origins {
		theirs, err := p.password(ctx, origin)
		if NotFound(err) {
			// The role or the database is not on that branch, so there is
			// nothing there for this password to open.
			continue
		}
		if err != nil {
			return false, fmt.Errorf("db.neon: compare the copy's password with that of branch %s: %w", origin, err)
		}
		if own.Equal(theirs) {
			return true, nil
		}
	}
	return false, nil
}

func (p *Provider) password(ctx context.Context, id string) (secrets.Value, error) {
	uri, err := p.client.ConnectionURI(ctx, id, p.database, p.role, false)
	if err != nil {
		return secrets.Value{}, err
	}
	address, err := url.Parse(uri.Reveal())
	if err != nil {
		// Not the error itself: it quotes the connection string.
		return secrets.Value{}, fmt.Errorf("db.neon: the connection string of branch %s cannot be read", id)
	}
	password, ok := address.User.Password()
	if !ok || password == "" {
		return secrets.Value{}, fmt.Errorf("db.neon: the connection string of branch %s holds no password", id)
	}
	return secrets.NewFrom(password, "neon"), nil
}

// ownLogin gives a copy a password of its own unless it has one already, which
// a branch made by an earlier version, or by a run that died in between, has
// not.
func (p *Provider) ownLogin(ctx context.Context, id string) error {
	inherited, err := p.inheritsLogin(ctx, id)
	if err != nil || !inherited {
		return err
	}
	return p.giveOwnLogin(ctx, id)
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
	inherited, err := p.inheritsLogin(ctx, b.ProviderRef)
	if err != nil {
		return err
	}
	if inherited {
		return fmt.Errorf("db.neon: the copy for environment %q was made by an earlier version and still opens with the "+
			"password of the database it was copied from. Run af down and then af up to get one with a password of its own", b.EnvID)
	}
	p.mu.Lock()
	p.checked[b.ProviderRef] = true
	p.mu.Unlock()
	return nil
}
