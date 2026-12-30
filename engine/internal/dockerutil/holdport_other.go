//go:build !linux

package dockerutil

import (
	"context"
	"net/netip"
)

// HoldPorts does nothing here. On macOS a client of a held port waits instead of
// being refused, so holding it would slow down everything that is checked while a
// database is stopped. A new run leaves out the ports of our containers there too.
func HoldPorts(context.Context, ...netip.AddrPort) (release func()) { return func() {} }
