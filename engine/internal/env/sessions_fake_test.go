package env

import (
	"context"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/personas"
)

// Most tests here bring an environment up on a database that is only an address. The
// tests of the emptying itself use a real one; see sessions_postgres_test.go.
func init() {
	real := emptySessionsAt
	emptySessionsAt = func(ctx context.Context, url string, rules personas.SessionRules) (personas.EmptiedSessions, error) {
		for _, fake := range []string{"postgres://fake/", "postgres://direct.fake:", "postgres://database/", ".invalid", ".test"} {
			if strings.Contains(url, fake) {
				return personas.EmptiedSessions{}, nil
			}
		}
		return real(ctx, url, rules)
	}
}
