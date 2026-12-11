package supabase

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// TestDirectConnPicksTheDirectStringUnlessTheMachineIsIPv4Only covers the
// fallback a machine with no IPv6 route needs when a branch's direct host
// publishes only an AAAA record. Every dial there dies with
// "dial tcp [2600:...]:5432: connect: no route to host", which killed every
// golden refresh and every migration there. Supabase serves IPv4 clients
// through the pooler host in session mode on port 5432 as user
// postgres., so that string is the fallback. The injected probes mean
// no DNS lookup and no dial happen in this test.
func TestDirectConnPicksTheDirectStringUnlessTheMachineIsIPv4Only(t *testing.T) {
	pass := secrets.New("branch-p+ass/word")
	detail := Detail{
		Ref:    "abcdef",
		DBHost: "db.abcdef.supabase.co",
		DBPort: 5432,
		DBUser: "postgres",
		DBPass: pass,
	}
	direct := connString(detail).Reveal()
	pooled := "postgres://postgres.abcdef:branch-p+ass%2Fword@aws-0-us-east-1.pooler.supabase.com:5432/postgres?sslmode=require"
	poolerBody := `[{"identifier":"af-primary","database_type":"PRIMARY","db_user":"postgres.abcdef","db_host":"aws-0-us-east-1.pooler.supabase.com","db_port":6543,"db_name":"postgres","pool_mode":"session"}]`
	noPrimary := `[]`

	tests := []struct {
		name      string
		hasIPv4   bool
		hasIPv6   bool
		pooler    string // "primary", "none" or "error"
		want      string
		wantCalls bool
	}{
		{
			name:      "an IPv4 address on the direct host keeps the direct string",
			hasIPv4:   true,
			want:      direct,
			wantCalls: false,
		},
		{
			name:      "an IPv6 route keeps the direct string",
			hasIPv6:   true,
			want:      direct,
			wantCalls: false,
		},
		{
			name:      "no IPv4 and no IPv6 route uses the pooler session string on port 5432",
			pooler:    "primary",
			want:      pooled,
			wantCalls: true,
		},
		{
			name:      "a pooler configuration failure falls back to the direct string",
			pooler:    "error",
			want:      direct,
			wantCalls: true,
		},
		{
			name:      "no primary pooler entry falls back to the direct string",
			pooler:    "none",
			want:      direct,
			wantCalls: true,
		},
	}

	for _, row := range tests {
		t.Run(row.name, func(t *testing.T) {
			f := newFakeAPI(t)
			key := "GET /projects/abcdef/config/database/pooler"
			switch row.pooler {
			case "primary":
				f.statuses[key] = http.StatusOK
				f.bodies[key] = poolerBody
			case "error":
				f.statuses[key] = http.StatusInternalServerError
			case "none":
				f.statuses[key] = http.StatusOK
				f.bodies[key] = noPrimary
			}
			srv := f.serve()
			p := &Provider{
				client: f.client(srv),
				hasIPv4: func(ctx context.Context, host string) bool {
					return row.hasIPv4
				},
				hasIPv6Route: func() bool {
					return row.hasIPv6
				},
			}
			got := p.directConn(context.Background(), detail)
			require.Equal(t, row.want, got.Reveal())
			if row.wantCalls {
				require.GreaterOrEqual(t, f.hits.Load(), int32(1), "the pooler configuration should have been consulted")
			} else {
				require.Zero(t, f.hits.Load(), "no probe and no pooler call should happen when the direct string is used")
			}
		})
	}
}
