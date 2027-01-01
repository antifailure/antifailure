// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package cloudsql_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/ee/engine/db/cloudsql"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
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
			server := newFake(t, seedSQL)
			p := newProvider(t, server)
			cloudsql.SetLoginCatalogForTest(p, func(context.Context, *sql.DB) ([]string, error) {
				t.Error("the logins of the candidate were closed")
				return nil, nil
			})
			asked := 0
			touched := func(context.Context, secret.Value) error {
				t.Error("the candidate was written to")
				return nil
			}
			_, err := p.RefreshGolden(ctx, provider.GoldenSpec{
				Version: 16, RulesHash: "abcd1234", Mask: touched,
				Verify: func(context.Context, secret.Value) (string, error) { return "{}", nil },
				MayWrite: func(_ context.Context, at secret.Value) error {
					asked++
					require.NotEmpty(t, at.Reveal())
					return refusal
				},
			})
			require.ErrorIs(t, err, refusal)
			require.Equal(t, 1, asked)
			left, err := p.Inventory(ctx)
			require.NoError(t, err)
			require.Equal(t, errors.Is(refusal, provider.ErrKeepDatabase), len(left) == 1, "%v", left)
		})
	}
}
