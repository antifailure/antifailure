// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package aurora_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/ee/engine/db/aurora"
	"github.com/antifailure/antifailure/ee/engine/db/aurora/fakerds"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// The provider that made the candidate can have been told a wrong address, and then
// this one may be production. Nothing is written to it, and it is not removed.
func TestACandidateThatMayBeProductionStaysAsItIs(t *testing.T) {
	other := errors.New("refused")
	for name, c := range map[string]struct {
		refusal error
		fault   fakerds.Fault
	}{
		"it may be production":                      {provider.ErrKeepDatabase, ""},
		"it may be, and does not take the password": {provider.ErrKeepDatabase, fakerds.FaultPasswordIsNotRotated},
		"another refusal":                           {other, ""},
	} {
		t.Run(name, func(t *testing.T) {
			refusal := c.refusal
			ctx := context.Background()
			server := newFake(t, seedSQL, c.fault)
			opts := options(t, server)
			opts.ReadyTimeout = 3 * time.Second
			p, err := scopedNew(ctx, opts)
			require.NoError(t, err)
			t.Cleanup(func() { _ = p.Close() })
			aurora.SetLoginCatalogForTest(p, func(context.Context, *sql.DB) ([]string, error) {
				t.Error("the logins of the candidate were closed")
				return nil, nil
			})
			asked := 0
			touched := func(context.Context, secret.Value) error {
				t.Error("the candidate was written to")
				return nil
			}
			_, err = p.RefreshGolden(ctx, provider.GoldenSpec{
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
			require.NotContains(t, strings.Join(server.Actions(), " "), "ModifyDB", "a password was set")
			left, err := p.Inventory(ctx)
			require.NoError(t, err)
			require.Equal(t, errors.Is(refusal, provider.ErrKeepDatabase), len(left) == 1, "%v", left)
		})
	}
}

// iamUntilChanged answers as if logins by IAM were on until the first change.
type iamUntilChanged struct{ changed bool }

func (i *iamUntilChanged) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		sent, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		i.changed = i.changed || strings.Contains(string(sent), "Action=ModifyDB")
		r.Body = io.NopCloser(strings.NewReader(string(sent)))
	}
	answer, err := http.DefaultTransport.RoundTrip(r)
	if err != nil || i.changed {
		return answer, err
	}
	body, err := io.ReadAll(answer.Body)
	_ = answer.Body.Close()
	const id = "</DBClusterIdentifier>" // The fake says nothing of these logins.
	said := strings.ReplaceAll(string(body), id, id+"<IAMDatabaseAuthenticationEnabled>true</IAMDatabaseAuthenticationEnabled>")
	answer.Body, answer.ContentLength = io.NopCloser(strings.NewReader(said)), int64(len(said))
	return answer, err
}

// The question comes before that change, and a healthy refresh does not stop at it.
func TestACandidateWithIAMLoginsStillOnIsAskedAboutAndMade(t *testing.T) {
	p := newProvider(t, newFake(t, seedSQL, ""))
	aurora.SetHTTPForTest(p, &iamUntilChanged{})
	asked := 0
	_, err := p.RefreshGolden(context.Background(), provider.GoldenSpec{
		Version: 16, RulesHash: "abcd1234",
		Mask:     func(context.Context, secret.Value) error { return nil },
		Verify:   func(context.Context, secret.Value) (string, error) { return "{}", nil },
		MayWrite: func(context.Context, secret.Value) error { asked++; return nil },
	})
	require.NoError(t, err)
	require.Equal(t, 1, asked)
}
