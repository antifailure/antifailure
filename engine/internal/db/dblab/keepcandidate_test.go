package dblab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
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
			var deleted atomic.Bool
			p := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/snapshots":
					_ = json.NewEncoder(w).Encode([]Snapshot{{ID: "raw"}})
				case r.URL.Path == "/clones":
					_, _ = w.Write([]byte("[]"))
				case r.Method == http.MethodDelete:
					deleted.Store(true)
				case deleted.Load():
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"code":"NOT_FOUND","message":"clone not found"}`))
				default:
					_, _ = w.Write([]byte(`{"id":"a-clone","status":{"code":"OK"},"db":{"host":"127.0.0.1","port":"1"}}`))
				}
			}))
			asked := 0
			touched := func(context.Context, secrets.Value) error {
				t.Error("the candidate was written to")
				return nil
			}
			_, err := p.RefreshGolden(ctx, provider.GoldenSpec{
				Version: p.Capabilities().SupportedVersions[0], RulesHash: "abcd1234", Mask: touched,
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
			require.Equal(t, errors.Is(refusal, provider.ErrKeepDatabase), !deleted.Load())
		})
	}
}
