package env

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// Cloud branches sit outside the application's contained network. A fixed
// listener goes only to the branch's address, and passes on only a connection
// that asks for the host name written into the route. shared is what the
// provider says about its addresses, see provider.Caps.SharedAddress.
func relayDatabaseURLs(application, migration secret.Value, egress *schema.Egress, shared bool) (secret.Value, secret.Value, []provider.DatabaseRoute, error) {
	used := map[int]bool{}
	if egress != nil {
		for _, rule := range egress.Rules {
			_, port, err := net.SplitHostPort(rule.Host)
			if err == nil {
				if number, err := strconv.Atoi(port); err == nil {
					used[number] = true
				}
			}
		}
	}
	var routes []provider.DatabaseRoute
	ports := map[string]int{}
	next := 45000
	rewrite := func(value secret.Value) (secret.Value, error) {
		if value.IsZero() {
			return value, nil
		}
		address, err := url.Parse(value.ServiceDatabaseURL().Reveal())
		if err != nil || (address.Scheme != "postgres" && address.Scheme != "postgresql") || address.Hostname() == "" {
			return secret.Value{}, fmt.Errorf("a remote database needs a PostgreSQL connection URL")
		}
		host := address.Hostname()
		port := address.Port()
		if port == "" {
			port = "5432"
		}
		query := address.Query()
		target := host
		if pinned := query.Get("hostaddr"); pinned != "" {
			target = pinned
			query.Del("hostaddr")
		}
		upstream := net.JoinHostPort(target, port)
		// By name as well as by address: two databases behind one address are
		// two routes, each open for its own.
		key := strings.ToLower(host) + " " + upstream
		listen, exists := ports[key]
		if !exists {
			for next <= 65535 && used[next] {
				next++
			}
			if next > 65535 {
				return secret.Value{}, fmt.Errorf("no unclaimed port remains for the database relay")
			}
			listen = next
			used[listen] = true
			ports[key] = listen
			routes = append(routes, provider.DatabaseRoute{
				Port: listen, Upstream: upstream, ServerName: host,
				Shared: shared || sharedDatabaseHost(host),
			})
		}
		if net.ParseIP(host) != nil {
			if query.Get("sslmode") == "verify-full" {
				return secret.Value{}, fmt.Errorf("a database using hostname verification needs a DNS hostname rather than an IP address")
			}
			host = fmt.Sprintf("database-%d.af-database.invalid", listen)
			for i := range routes {
				if routes[i].Port == listen {
					routes[i].ServerName = host
				}
			}
		}
		address.Host = net.JoinHostPort(host, strconv.Itoa(listen))
		address.RawQuery = query.Encode()
		return secret.New(address.String()), nil
	}
	app, err := rewrite(application)
	if err != nil {
		return secret.Value{}, secret.Value{}, nil, err
	}
	migrate, err := rewrite(migration)
	if err != nil {
		return secret.Value{}, secret.Value{}, nil, err
	}
	if err := provider.ValidateDatabaseRoutes(routes); err != nil {
		return secret.Value{}, secret.Value{}, nil, err
	}
	return app, migrate, routes, nil
}

// sharedDatabaseHost recognises Neon by its host names, for a manifest that
// reaches a Neon database through the provider for any Postgres.
func sharedDatabaseHost(host string) bool {
	host = "." + strings.ToLower(strings.TrimSuffix(host, "."))
	return strings.HasSuffix(host, ".neon.tech") || strings.HasSuffix(host, ".neon.build")
}
