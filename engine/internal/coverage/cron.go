package coverage

import (
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// manifestRoutes reads the crons the manifest declares. They are not found in
// any framework file, so the manifest is the only place they can come from.
//
// A platform cron, one that calls an HTTP path, is a route at that path with the
// method the cron sends. The query string is dropped, because the route is the
// path and a token in the query names the caller, not the route. A process cron,
// one that runs a command, has no path and is inventoried as EXEC under
// "cron:<name>", so it is counted and can never match a request. A cron that
// names neither a path nor a command has nothing to inventory, and a note says
// so. Web and worker services are not routes and are not read here.
func manifestRoutes(m *schema.Manifest) ([]Route, []string) {
	var routes []Route
	var notes []string
	for _, s := range m.Services {
		if s.Kind != schema.ServiceCron {
			continue
		}
		source := "manifest:" + s.Name
		switch {
		case s.IsHTTPCron():
			routes = append(routes, Route{
				Kind:      KindCron,
				Method:    s.CronMethod(),
				Pattern:   canonicalPath(stripQuery(s.HealthPath)),
				Source:    source,
				Framework: "manifest",
			})
		case s.Command != "" || len(s.Args) > 0:
			routes = append(routes, Route{
				Kind:      KindCron,
				Method:    methodEXEC,
				Pattern:   "cron:" + s.Name,
				Source:    source,
				Framework: "manifest",
			})
		default:
			notes = append(notes, fmt.Sprintf("cron %q declares neither a health_path nor a command, so it has no route to inventory", s.Name))
		}
	}
	return routes, notes
}

// stripQuery removes a query string or fragment from a path.
func stripQuery(p string) string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		return p[:i]
	}
	return p
}
