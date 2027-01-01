package xata

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// The provider rotates every new copy and verifies that login on the
// copy itself. A retry can reuse a login with a valid reset receipt.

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

// discard removes a copy that did not come to be, after reading it back: the
// identifier came from an answer, and an answer can name the wrong branch.
// One that cannot be read stays, and the next refresh sweeps it.
func (p *Provider) discard(ctx context.Context, id, name, parent string) {
	if id == "" {
		return
	}
	if b, err := p.client.GetBranch(ctx, id); err == nil && b.ID == id && b.Name == name && b.Parent() == parent && ours(b) {
		_ = p.client.DeleteBranch(ctx, id)
	}
}

// errNotThisCopy means that the service answered with a branch that is not the one asked for.
var errNotThisCopy = errors.New("db.xata: the branch is not the requested copy")

func (p *Provider) checkCopy(ctx context.Context, id, name, parent string) error {
	b, err := p.client.AwaitReady(ctx, id)
	if err != nil {
		return err
	}
	if id == "" || b.ID != id || b.Name != name || !ours(b) {
		return errNotThisCopy
	}
	if parent == "" || b.Parent() != parent {
		return fmt.Errorf("db.xata: the copy has the wrong parent. Its password was not changed. Run af down and then af up")
	}
	return nil
}

// ownLogin repairs a copy interrupted before its login was confirmed.
func (p *Provider) ownLogin(ctx context.Context, id string) error {
	b, err := p.client.GetBranch(ctx, id)
	if err != nil {
		return fmt.Errorf("db.xata: read the copy before looking at its password: %w", err)
	}
	if id == "" || b.ID != id || !ours(b) {
		return fmt.Errorf("db.xata: the branch is not a copy this provider made, so its password was not changed")
	}
	_, err = p.loginURI(ctx, id, b.Name, "", false)
	if errors.Is(err, errNoProof) {
		return p.rotateLogin(ctx, id, true)
	}
	return err
}

func (p *Provider) rotateLogin(ctx context.Context, id string, save bool) error {
	own, err := p.client.Credentials(ctx, id)
	if err != nil {
		return err
	}
	if err := p.client.RotateCredentials(ctx, id, own); err != nil {
		return fmt.Errorf("db.xata: could not rotate the copy login. The key needs credentials:write: %w", err)
	}
	if save {
		_, err = p.loginURI(ctx, id, "", "", true)
	}
	return err
}

func (p *Provider) copyCredentials(ctx context.Context, id, expected, version string) (Credentials, error) {
	branches, err := p.client.ListBranches(ctx)
	if err != nil {
		return Credentials{}, err
	}
	byID := make(map[string]Branch, len(branches))
	for _, b := range branches {
		byID[b.ID] = b
	}
	own, err := p.client.Credentials(ctx, id)
	if err != nil {
		return Credentials{}, err
	}
	if own.Password == "" {
		return own, fmt.Errorf("db.xata: the branch returned credentials with no password")
	}
	at := byID[id]
	if !ours(at) || (expected != "" && at.Name != expected) {
		return own, fmt.Errorf("db.xata: the branch could not be matched to a copy with a known parent. Run af down and then af up")
	}
	// Journal reads may carry only an environment and a branch ID.
	if strings.HasPrefix(expected, PrefixEnv) {
		parent, published := publishedParent(branches, at.Parent())
		golden, found := findGolden(branches, version)
		if !published || (version != "" && (!found || golden.ID != parent.ID)) {
			return own, fmt.Errorf("db.xata: the copy does not come from the requested golden. Run af down and then af up")
		}
	}
	return own, nil
}

var errNoProof = errors.New("db.xata: the copy has no confirmed login. Run af down and then af up")

func (p *Provider) checkedURI(ctx context.Context, id, expected, version string) (secrets.Value, error) {
	return p.loginURI(ctx, id, expected, version, false)
}

func (p *Provider) loginURI(ctx context.Context, id, expected, version string, save bool) (secrets.Value, error) {
	own, err := p.copyCredentials(ctx, id, expected, version)
	if err != nil {
		return secrets.Value{}, err
	}
	u, err := url.Parse(own.ConnectionString)
	bad := fmt.Errorf("db.xata: connection string does not match the endpoint of the copy")
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || own.Username == "" || u.User.Username() != own.Username || own.Hostname == "" || !strings.EqualFold(u.Hostname(), own.Hostname) || own.DBName == "" || u.Path != "/"+own.DBName {
		return secrets.Value{}, bad
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	if port != strconv.Itoa(own.Port) {
		return secrets.Value{}, bad
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return secrets.Value{}, bad
	}
	for key := range q {
		switch key {
		case "sslmode", "channel_binding", "application_name", "connect_timeout":
		default:
			return secrets.Value{}, bad
		}
	}
	if password, _ := u.User.Password(); password != own.Password {
		return secrets.Value{}, fmt.Errorf("db.xata: conflicting passwords for the copy")
	}
	uri := secrets.NewFrom(own.ConnectionString, "xata branch "+id)
	if !strings.HasPrefix(expected, PrefixCandidate) {
		ok, err := p.proof(ctx, p.client.Key, "xata/"+id, uri, save)
		if err != nil {
			return secrets.Value{}, err
		}
		if !ok {
			return secrets.Value{}, errNoProof
		}
	}
	return uri, nil
}
