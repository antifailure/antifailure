package env

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A runtime that cannot be asked is said, and never read as nothing crashed.
func TestWatchServices_ARuntimeThatCannotBeAskedIsSaid(t *testing.T) {
	o := orchestratorFor(t, t.TempDir(), &schema.Manifest{
		Name: "app", Runtime: &schema.Runtime{Provider: "nowhere"},
	})
	w := o.WatchServices(context.Background())
	defer w.Close()
	w.Look(context.Background(), servicehealth.Repeated)
	require.Len(t, w.Reading().Unread, 1)
	require.Contains(t, w.Reading().Unread[0].What, "Nobody could see whether a service crashed")
}
