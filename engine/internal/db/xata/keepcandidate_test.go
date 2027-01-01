package xata

import (
	"context"
	"errors"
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
			ctx := context.Background()
			admin := requirePostgres(t)
			p := providerOver(t, newFakeXata(t, admin))
			asked := 0
			touched := func(context.Context, secrets.Value) error {
				t.Error("the candidate was written to")
				return nil
			}
			_, err := p.RefreshGolden(ctx, provider.GoldenSpec{
				Version: localMajor(t, admin), RulesHash: "abcd1234", Mask: touched,
				SourceURL: secrets.New("postgres://production.test/shop"),
				Load:      func(ctx context.Context, _, at secrets.Value) error { return touched(ctx, at) },
				Verify:    func(context.Context, secrets.Value) (string, error) { return "{}", nil },
				MayWrite: func(_ context.Context, at secrets.Value) error {
					asked++
					require.NotEmpty(t, at.Reveal())
					return refusal
				},
			})
			require.ErrorIs(t, err, refusal)
			require.Equal(t, 1, asked)
			left, err := p.Inventory(ctx)
			require.NoError(t, err)
			require.Equal(t, errors.Is(refusal, provider.ErrKeepDatabase), len(left) == 1)
		})
	}
}
