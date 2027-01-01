package neon

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/secrets"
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

// Publication is the rename from candidate to golden. A project root
// cannot be a golden even if someone gave it a similar name.
func published(b Branch) bool {
	return ours(b) && strings.HasPrefix(b.Name, PrefixGolden) && b.Name != PrefixGolden
}

func publishedParent(branches []Branch, id string) (Branch, bool) {
	for _, b := range branches {
		if b.ID == id && id != "" && published(b) {
			return b, true
		}
	}
	return Branch{}, false
}

// discard removes a copy that did not come to be. It reads the branch back
// first in case the reply named a different branch. An unreadable copy stays,
// and the next refresh sweeps it.
func (p *Provider) discard(ctx context.Context, id, name, parent string) {
	if id == "" {
		return
	}
	if p.checkCopy(ctx, id, name, parent) == nil {
		_ = p.client.DeleteBranch(ctx, id)
	}
}

// errNotThisCopy means that the service answered with a branch that is not the one asked for.
var errNotThisCopy = errors.New("db.neon: the branch is not a copy this provider made, so its password was not changed")

// A prefix alone could belong to a different environment or its golden.
func (p *Provider) checkCopy(ctx context.Context, id, name, parent string) error {
	b, err := p.client.GetBranch(ctx, id)
	if err != nil {
		return fmt.Errorf("db.neon: read the copy before giving it a password of its own: %w", err)
	}
	if id == "" || b.ID != id || b.Name != name || !ours(b) {
		return errNotThisCopy
	}
	if parent == "" || b.ParentID != parent {
		return fmt.Errorf("db.neon: the copy has the wrong parent. Its password was not changed. Run af down and then af up")
	}
	return nil
}

func (p *Provider) resetLogin(ctx context.Context, id string) error {
	before, err := p.client.rolePassword(ctx, id, p.role)
	if err != nil {
		return err
	}
	if err := p.client.ResetPassword(ctx, id, p.role); err != nil {
		return err
	}
	after, err := p.client.rolePassword(ctx, id, p.role)
	if err != nil {
		return err
	}
	if before.Equal(after) {
		return fmt.Errorf("db.neon: reset did not change the copy login")
	}
	return nil
}

func (p *Provider) giveOwnLogin(ctx context.Context, id string) error {
	if err := p.resetLogin(ctx, id); err != nil {
		return err
	}
	_, err := p.loginURI(ctx, id, "", "", false, true)
	return err
}

// A matching source credential is a reason to refuse. A difference is
// never proof of a reset. Only the authenticated copy can supply that.
func (p *Provider) inheritsLogin(ctx context.Context, id, expected, version string, uri secrets.Value) (bool, error) {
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
	if !known || !ours(at) || (expected != "" && at.Name != expected) {
		return false, fmt.Errorf("db.neon: the branch could not be matched to a copy with a known parent. Run af down and then af up")
	}
	// Journal reads may carry only an environment and a branch ID.
	if strings.HasPrefix(expected, PrefixEnv) {
		parent, published := publishedParent(branches, at.ParentID)
		golden, found := findGolden(branches, version)
		if !published || (version != "" && (!found || golden.ID != parent.ID)) {
			return false, fmt.Errorf("db.neon: the copy does not come from the requested golden. Run af down and then af up")
		}
	}
	for at.ParentID != "" {
		delete(byID, at.ID)
		parent, ok := byID[at.ParentID]
		if !ok {
			return false, fmt.Errorf("db.neon: incomplete ancestry for the copy")
		}
		origins[parent.ID] = true
		at = parent
	}
	own, err := p.password(uri)
	if err != nil {
		return false, err
	}
	for origin := range origins {
		other, err := p.client.ConnectionURI(ctx, origin, p.database, p.role, false)
		if NotFound(err) {
			// A different default branch may lack this role. A missing URL
			// alone says nothing about the role on another database there.
			roles, listErr := p.client.ListRoles(ctx, origin)
			if listErr == nil && len(roles) > 0 && !slices.Contains(roles, "") && !slices.Contains(roles, p.role) {
				continue
			}
		}
		if err != nil {
			return false, fmt.Errorf("db.neon: read the login of a branch above the copy: %w", err)
		}
		theirs, err := p.password(other)
		if err != nil {
			return false, fmt.Errorf("db.neon: compare the copy's password with that of a branch above it: %w", err)
		}
		if own.Equal(theirs) {
			return true, nil
		}
	}
	return false, nil
}

func (p *Provider) password(uri secrets.Value) (secrets.Value, error) {
	address, err := url.Parse(uri.Reveal())
	if err != nil {
		// Not the error itself: it quotes the connection string.
		return secrets.Value{}, fmt.Errorf("db.neon: the connection string cannot be read")
	}
	password, ok := address.User.Password()
	if !ok || password == "" || address.User.Username() != p.role || address.Hostname() == "" || address.Query().Has("password") || address.Query().Has("user") {
		return secrets.Value{}, fmt.Errorf("db.neon: the connection string does not identify the expected login")
	}
	return secrets.NewFrom(password, "neon"), nil
}

// ownLogin gives a copy a password of its own unless it has one already, which
// a branch made by an earlier version, or by a run that died in between, has
// not.
func (p *Provider) ownLogin(ctx context.Context, id string) error {
	_, err := p.loginURI(ctx, id, "", "", false, false)
	if errors.Is(err, errNoProof) {
		return p.giveOwnLogin(ctx, id)
	}
	return err
}

var errNoProof = errors.New("db.neon: the copy has no confirmed login. Run af down and then af up")

func (p *Provider) checkedURI(ctx context.Context, id, expected, version string, pooled bool) (secrets.Value, error) {
	return p.loginURI(ctx, id, expected, version, pooled, false)
}

func (p *Provider) loginURI(ctx context.Context, id, expected, version string, pooled, save bool) (secrets.Value, error) {
	uri, err := p.client.ConnectionURI(ctx, id, p.database, p.role, pooled)
	if err != nil {
		return secrets.Value{}, err
	}
	inherited, err := p.inheritsLogin(ctx, id, expected, version, uri)
	if err != nil {
		return secrets.Value{}, err
	}
	if inherited {
		return secrets.Value{}, errNoProof
	}
	if err := p.checkEndpoint(ctx, id, uri, pooled); err != nil {
		return secrets.Value{}, err
	}
	if !strings.HasPrefix(expected, PrefixCandidate) {
		ok, err := p.proof(ctx, p.client.Key, "neon/"+id, uri, save)
		if err != nil {
			return secrets.Value{}, err
		}
		if !ok {
			return secrets.Value{}, errNoProof
		}
	}
	return uri, nil
}

// The endpoints identify the host. The branch role identifies the login.
// Both must agree with the same URL, including in pooled mode.
func (p *Provider) checkEndpoint(ctx context.Context, id string, uri secrets.Value, pooled bool) error {
	bad := fmt.Errorf("db.neon: connection string does not match the endpoint of the copy")
	u, err := url.Parse(uri.Reveal())
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Path != "/"+p.database || (u.Port() != "" && u.Port() != "5432") {
		return bad
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return bad
	}
	for key := range q {
		switch key {
		case "sslmode", "channel_binding", "application_name", "connect_timeout":
		default:
			return bad
		}
	}
	endpoints, err := p.client.ListEndpoints(ctx)
	if err != nil {
		return err
	}
	for _, ep := range endpoints {
		if ep.BranchID != id || ep.Type != "read_write" || ep.Host == "" {
			continue
		}
		host := ep.Host
		if pooled {
			host = ep.Hosts.ReadWritePooled
			if host == "" {
				first, domain, ok := strings.Cut(ep.Host, ".")
				if !ok {
					continue
				}
				host = first + "-pooler." + domain
			}
		}
		if !strings.EqualFold(host, u.Hostname()) {
			continue
		}
		password, err := p.client.rolePassword(ctx, id, p.role)
		if err != nil {
			return err
		}
		actual, ok := u.User.Password()
		if !ok || actual != password.Reveal() {
			return bad
		}
		return nil
	}
	return bad
}
