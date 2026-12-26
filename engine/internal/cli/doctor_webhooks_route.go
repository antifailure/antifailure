package cli

import (
	"fmt"
	"path/filepath"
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
	// routeUnclear is code that was read and adds routes whose paths the text
	// does not give, so a route that was not seen may still be there.
	routeUnclear = "unclear"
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
	app := readApplication(root, m)
	for name, entry := range routing {
		if entry.Routed == "" {
			continue
		}
		entry.RouteState = app.routeState(entry.Routed)
		routing[name] = entry
	}
}

// applicationRoutes is what the code says about the routes that can answer a
// delivery.
type applicationRoutes struct {
	served []coverage.Route
	// services are the directories of the services a delivery can go to, and
	// byFile the ones whose framework makes a route out of a file.
	services []string
	byFile   map[string]bool
	code     routesInCode
}

func readApplication(root string, m *schema.Manifest) applicationRoutes {
	root = filepath.Clean(root)
	app := applicationRoutes{services: deliveredTo(root, m), byFile: map[string]bool{}}
	// A platform cron is a route the platform calls, not one the application
	// serves, so it cannot answer a delivery. It is left out of the match
	// rather than checked afterwards: when a cron and a catch-all both cover the
	// path, the catch-all is the route Next would run, and a cron that won the
	// match would report a route that is not there.
	inv := coverage.Enumerate(root, m, coverage.DefaultDetectors()...)
	for _, r := range inv.Routes {
		if r.Kind != coverage.KindCron {
			app.served = append(app.served, r)
		}
	}
	for _, dir := range app.services {
		found := inv.Detected
		if dir != root {
			found = coverage.Enumerate(dir, nil, coverage.DefaultDetectors()...).Detected
		}
		app.byFile[dir] = len(found) > 0
	}
	app.code = readRoutesInCode(root, app.services)
	app.served = append(app.served, app.code.posts...)
	return app
}

// routeState is the state of one webhook_path.
//
// A route is missing only when the code of every service a delivery can go to
// was read. A framework somewhere else in the repository says nothing about the
// service that receives the delivery.
func (a applicationRoutes) routeState(webhookPath string) string {
	if len(coverage.Match(a.served, "POST", stripWebhookQuery(webhookPath))) > 0 {
		return routeFound
	}
	state := routeMissing
	for _, dir := range a.services {
		switch {
		case !a.byFile[dir] && !a.code.read[dir]:
			return routeUnchecked
		case a.code.unclear[dir]:
			state = routeUnclear
		}
	}
	return state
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
	case routeUnclear:
		return fmt.Sprintf("%s at %s (route not checked: the application adds some of its "+
			"routes in a way that cannot be read from the code)", name, entry.Routed)
	default:
		return name + " at " + entry.Routed
	}
}
