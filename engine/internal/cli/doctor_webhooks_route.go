package cli

import (
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The states a routed provider's webhook_path can be in. A delivery is a POST
// to that path, so the question is whether the application's code serves one.
const (
	routeFound     = "found"
	routeMissing   = "missing"
	routeUnchecked = "unchecked"
)

// webhookRouteStates asks the application's code whether it serves a route at
// each routed provider's webhook_path. The code is read once, and only when a
// provider has a path to check, so a project with no webhook_path pays nothing.
//
// A path the code does not serve is a delivery that comes back 404 from the
// application, and nothing else in the environment says so until the first
// event is sent. A project with no framework this inventory can read is
// unchecked, not missing: the route may well exist in code that was not read.
func webhookRouteStates(root string, m *schema.Manifest, routing map[string]webhookRouting) {
	anyRouted := false
	for _, entry := range routing {
		if entry.Routed != "" {
			anyRouted = true
			break
		}
	}
	if !anyRouted {
		return
	}
	inv := coverage.Enumerate(root, m, coverage.DefaultDetectors()...)
	for name, entry := range routing {
		if entry.Routed == "" {
			continue
		}
		entry.RouteState = routeStateFor(inv, entry.Routed)
		routing[name] = entry
	}
}

// routeStateFor is the state of one webhook_path against an inventory.
func routeStateFor(inv coverage.Inventory, webhookPath string) string {
	if len(inv.Detected) == 0 {
		return routeUnchecked
	}
	// A platform cron is a route the platform calls, not one the application
	// serves, so it cannot answer a delivery. It is left out of the match
	// rather than checked afterwards: when a cron and a catch-all both cover the
	// path, the catch-all is the route Next would run, and a cron that won the
	// match would report a route that is not there.
	var served []coverage.Route
	for _, r := range inv.Routes {
		if r.Kind != coverage.KindCron {
			served = append(served, r)
		}
	}
	if len(coverage.Match(served, "POST", stripWebhookQuery(webhookPath))) > 0 {
		return routeFound
	}
	return routeMissing
}

// stripWebhookQuery drops a query string or fragment, which a route does not
// have. A token in the query names the sender, not the route.
func stripWebhookQuery(p string) string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		return p[:i]
	}
	return p
}

// routedText is the part of the delivery line for a provider whose route is
// found, or not checked, or was never asked about.
func routedText(name string, entry webhookRouting) string {
	switch entry.RouteState {
	case routeFound:
		return fmt.Sprintf("%s at %s (route found in the code)", name, entry.Routed)
	case routeUnchecked:
		return fmt.Sprintf("%s at %s (route not checked: no supported framework was found, "+
			"so the code was not read)", name, entry.Routed)
	default:
		return name + " at " + entry.Routed
	}
}
