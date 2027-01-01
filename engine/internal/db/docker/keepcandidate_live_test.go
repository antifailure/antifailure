package docker_test

import (
	"context"
	"errors"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	dockerdb "github.com/antifailure/antifailure/engine/internal/db/docker"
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
			requireDocker(t)
			p, err := dockerdb.New(dockerdb.Options{Version: 17, Clock: clock.New(), PortFrom: 47600})
			require.NoError(t, err)
			defer func() { _ = p.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			var port string
			asked := 0
			touched := func(context.Context, secrets.Value) error {
				t.Error("the candidate was written to")
				return nil
			}
			_, err = p.RefreshGolden(ctx, provider.GoldenSpec{
				Version: 17, RulesHash: "abcd1234", Mask: touched,
				SourceURL: secrets.New("postgres://production.test/shop"),
				Load:      func(ctx context.Context, _, at secrets.Value) error { return touched(ctx, at) },
				Verify:    func(context.Context, secrets.Value) (string, error) { return "{}", nil },
				MayWrite: func(_ context.Context, at secrets.Value) error {
					asked++
					u, err := url.Parse(at.Reveal())
					require.NoError(t, err)
					port = u.Port()
					return refusal
				},
			})
			require.ErrorIs(t, err, refusal)
			require.Equal(t, 1, asked)
			name := containerOnPort(t, port)
			require.Equal(t, errors.Is(refusal, provider.ErrKeepDatabase), name != "")
			if name != "" {
				require.NoError(t, exec.Command("docker", "rm", "-f", "-v", name).Run())
			}
		})
	}
}

func containerOnPort(t *testing.T, port string) string {
	t.Helper()
	require.NotEmpty(t, port)
	out, err := exec.Command("docker", "ps", "-aq", "--filter", "publish="+port).Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}
