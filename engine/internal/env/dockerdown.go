package env

import (
	"context"
	"time"

	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
)

// dockerDown reports that the engine's own Docker did not answer. A daemon that
// is slow, and an address that cannot be read, are not seen to be down.
func dockerDown(ctx context.Context) bool {
	cli, err := dockerutil.Client()
	if err != nil {
		return false
	}
	defer func() { _ = cli.Close() }()
	return client.IsErrConnectionFailed(dockerutil.Alive(ctx, cli, 10*time.Second))
}
