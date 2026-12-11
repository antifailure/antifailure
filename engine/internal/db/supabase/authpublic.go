package supabase

import (
	"context"
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// AuthPublic is the publishable key of an environment branch, for verifying a
// sign in code.
//
// It exists so the engine can call the branch's own /auth/v1/verify the way the
// application's page does: that endpoint takes the publishable key, never the
// service role key. It must never be given production's reference.
func (p *Provider) AuthPublic(ctx context.Context, b provider.Branch) (string, secrets.Value, error) {
	detail, err := p.client.GetDetail(ctx, b.ProviderRef)
	if err != nil {
		return "", secrets.Value{}, err
	}
	if !validRef(detail.Ref) || detail.Ref == p.client.ProjectRef {
		return "", secrets.Value{}, fmt.Errorf(
			"db.supabase: branch %s has no project of its own to mint a sign in code from", b.ProviderRef)
	}
	keys, err := p.client.GetAPIKeys(ctx, detail.Ref)
	if err != nil {
		return "", secrets.Value{}, err
	}
	key := keys.public(false)
	if key.IsZero() {
		return "", secrets.Value{}, fmt.Errorf(
			"db.supabase: branch project %s lists no publishable key", detail.Ref)
	}
	return "https://" + detail.Ref + ".supabase.co", key, nil
}
