package supabase

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// TestConnStringGoesThroughDirectConn proves ConnString in direct mode reaches
// the same IPv4 fallback as directConn itself. The machine has no IPv4 address
// on the direct host and no IPv6 route, so Supabase's pooler host is the
// fallback. With an IPv4 address on the direct host the pooler endpoint is
// never consulted.
func TestConnStringGoesThroughDirectConn(t *testing.T) {
	detailBody := `{"ref":"abcdef","status":"ACTIVE_HEALTHY","db_host":"db.abcdef.supabase.co","db_port":5432,"db_user":"postgres","db_pass":"branch-p+ass/word"}`
	poolerBody := `[{"identifier":"af-primary","database_type":"PRIMARY","db_user":"postgres","db_host":"pooler.example.test","db_port":5432,"db_name":"postgres","pool_mode":"session"}]`
	poolerPath := "GET /projects/abcdef/config/database/pooler"

	tests := []struct {
		name     string
		hasIPv4  bool
		wantHost string
		// pooler reports whether the pooler endpoint should have been consulted.
		pooler bool
	}{
		{
			name:     "no IPv4 and no IPv6 route uses the pooler string on port 5432",
			hasIPv4:  false,
			wantHost: "pooler.example.test:5432",
			pooler:   true,
		},
		{
			name:     "an IPv4 address on the direct host keeps the direct string",
			hasIPv4:  true,
			wantHost: "db.abcdef.supabase.co:5432",
			pooler:   false,
		},
	}

	for _, row := range tests {
		t.Run(row.name, func(t *testing.T) {
			f := newFakeAPI(t)
			f.statuses["GET /branches/abcdef"] = http.StatusOK
			f.bodies["GET /branches/abcdef"] = detailBody
			f.statuses[poolerPath] = http.StatusOK
			f.bodies[poolerPath] = poolerBody
			srv := f.serve()
			p := &Provider{
				client: f.client(srv),
				hasIPv4: func(ctx context.Context, host string) bool {
					return row.hasIPv4
				},
				hasIPv6Route: func() bool {
					return false
				},
			}
			got, err := p.ConnString(context.Background(), provider.Branch{ProviderRef: "abcdef"}, provider.ConnDirect)
			require.NoError(t, err)
			u, err := url.Parse(got.Reveal())
			require.NoError(t, err)
			require.Equal(t, row.wantHost, u.Host)
			require.Equal(t, "postgres", u.User.Username())
			calls := 0
			for _, c := range f.calls {
				if c == poolerPath {
					calls++
				}
			}
			if row.pooler {
				require.Greater(t, calls, 0, "the pooler configuration should have been consulted")
			} else {
				require.Zero(t, calls, "the pooler configuration should not have been consulted")
			}
		})
	}
}

// TestBranchConnGoesThroughDirectConn proves branchConn reaches the same
// fallback: WaitReady reads the branch detail and directConn turns it into the
// pooler string when the machine has neither IPv4 on the host nor an IPv6
// route. branchConn is called by goldenConn, which Attestation uses.
func TestBranchConnGoesThroughDirectConn(t *testing.T) {
	detailBody := `{"ref":"abcdef","status":"ACTIVE_HEALTHY","db_host":"db.abcdef.supabase.co","db_port":5432,"db_user":"postgres","db_pass":"branch-p+ass/word"}`
	poolerBody := `[{"identifier":"af-primary","database_type":"PRIMARY","db_user":"postgres","db_host":"pooler.example.test","db_port":5432,"db_name":"postgres","pool_mode":"session"}]`

	f := newFakeAPI(t)
	f.statuses["GET /branches/abcdef"] = http.StatusOK
	f.bodies["GET /branches/abcdef"] = detailBody
	f.statuses["GET /projects/abcdef/config/database/pooler"] = http.StatusOK
	f.bodies["GET /projects/abcdef/config/database/pooler"] = poolerBody
	srv := f.serve()
	p := &Provider{
		client: f.client(srv),
		hasIPv4: func(ctx context.Context, host string) bool {
			return false
		},
		hasIPv6Route: func() bool {
			return false
		},
	}
	got, err := p.branchConn(context.Background(), "abcdef")
	require.NoError(t, err)
	u, err := url.Parse(got.Reveal())
	require.NoError(t, err)
	require.Equal(t, "pooler.example.test:5432", u.Host)
	require.Equal(t, "postgres", u.User.Username())
}
