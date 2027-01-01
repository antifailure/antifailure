package pgurl

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The provider that made the candidate can have been told a wrong address, and then
// this one may be production. Nothing is written to it, and it is not removed.
func TestACandidateThatMayBeProductionStaysAsItIs(t *testing.T) {
	for name, refusal := range map[string]error{
		"it may be production": provider.ErrKeepDatabase,
		"another refusal":      errors.New("refused"),
	} {
		t.Run(name, func(t *testing.T) {
			p, ctx := newProvider(t)
			var candidate string
			t.Cleanup(func() { _ = p.dropDatabase(context.Background(), candidate) })
			asked := 0
			touched := func(context.Context, secrets.Value) error {
				t.Error("the candidate was written to")
				return nil
			}
			_, err := p.RefreshGolden(ctx, provider.GoldenSpec{
				Version: p.major, RulesHash: "abcd1234", Mask: touched,
				SourceURL: secrets.New("postgres://production.test/shop"),
				Load:      func(ctx context.Context, _, at secrets.Value) error { return touched(ctx, at) },
				Verify:    func(context.Context, secrets.Value) (string, error) { return "{}", nil },
				MayWrite: func(_ context.Context, at secrets.Value) error {
					asked++
					u, err := url.Parse(at.Reveal())
					require.NoError(t, err)
					candidate = strings.TrimPrefix(u.Path, "/")
					return refusal
				},
			})
			require.ErrorIs(t, err, refusal)
			require.Equal(t, 1, asked)
			_, there, err := p.lookup(ctx, candidate)
			require.NoError(t, err)
			require.Equal(t, errors.Is(refusal, provider.ErrKeepDatabase), there)
		})
	}
}
