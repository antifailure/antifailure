package local

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// A failing test prints the address it could not reach. The report must not.
func TestContained_ThePasswordOfTheCopyIsNotReported(t *testing.T) {
	r := &Runtime{redactor: redact.New()}
	r.hideDatabasePassword([]string{"HTTP_PROXY=http://proxy:3128", "DATABASE_URL=postgresql://role:npg_4fJ9sLq82kdPx7@db:5432/shop"})
	require.NotContains(t, r.redactor.Blob("role with npg_4fJ9sLq82kdPx7 was refused"), "npg_4fJ9sLq82kdPx7")
}
