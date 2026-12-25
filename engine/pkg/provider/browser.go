package provider

import (
	"context"
	"io"
)

// BrowserTunneler is a runtime that can carry a connection of the test browser's to
// an environment's egress sidecar, which answers it as an HTTP proxy.
//
// It is what puts the browser under the rules the services are under. The browser
// runs beside af and the sidecar publishes no port, so how to get from one to the
// other is the runtime's to know. One call is one connection. Closing it ends
// whatever carried it.
type BrowserTunneler interface {
	BrowserTunnel(ctx context.Context, envID string) (io.ReadWriteCloser, error)
}
