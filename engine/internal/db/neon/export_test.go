package neon

import (
	"context"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// UseLoginFixture supplies the database side of the in-memory Neon service.
func UseLoginFixture(p *Provider, proof func(context.Context, secrets.Value, string, secrets.Value, bool) (bool, error)) {
	p.proof = proof
}

// SweepCandidates is the cleanup that a refresh starts with.
func SweepCandidates(ctx context.Context, p *Provider) { p.sweepCandidates(ctx) }
