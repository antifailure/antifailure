package provider

import (
	"context"

	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// ServiceEnvProvider is optionally implemented by a database provider whose
// branch is more than a database: a platform whose every branch has its own
// API address and its own API keys, which an application reads from variables
// of its own beside the connection string.
//
// The engine calls ServiceEnv once the branch exists and before any image is
// built. Without it the only thing an environment is told about its branch is
// the connection string, so every other variable the application reads comes
// from the secret chain, and the secret chain holds production's. That was the
// failure this interface was added for: an environment whose DATABASE_URL
// pointed at its own branch while its sign in, its file storage and its REST
// calls went to the production project, with nothing anywhere saying so.
//
// An error fails the environment. There is no fallback to the secret chain,
// because the fallback is the defect.
type ServiceEnvProvider interface {
	ServiceEnv(ctx context.Context, b Branch) (ServiceEnv, error)
}

// ServiceEnv is what an application needs in order to reach one branch's own
// platform services, and the names it must not be left holding.
type ServiceEnv struct {
	// Vars are set on every service, replacing a value of the same name from
	// the manifest or the secret chain. Replacing is the point: a value that
	// was already there is production's.
	Vars map[string]secret.Value
	// Unset are names the provider owns and has no value for on this branch.
	// They are removed from every service rather than left alone, because
	// what they would be left holding is production's key. An application that
	// reads one finds it missing and says so, which is a failure somebody can
	// read; the alternative is a branch that quietly writes to production.
	Unset []string
	// Public are the names in Vars that a browser bundle may carry. A
	// framework compiles them into the bundle when the image is built, so the
	// engine passes them to the build of a service that reads them. Nothing
	// outside this list is ever a build argument.
	Public []string
	// PooledURL and DirectURL are names an application may read a connection
	// string from, beside the one the manifest names. The engine sets each to
	// the address this environment's services reach the branch at, pooled or
	// direct, and removes it where it has no such address to give. They are
	// names rather than values because the provider's own connection string
	// is not the one a contained service can use.
	PooledURL []string
	DirectURL []string
	// Scope says which hosts are this branch's own and which domains hold
	// every other tenant's. Nil means the provider makes no claim about hosts.
	Scope *HostScope
}

// HostScope confines an environment to its own tenant of a shared platform.
//
// A platform that gives every project a host under one domain makes a rule for
// that domain mean "every customer of the platform", and the host an
// environment must not reach, production's, is one of them. A scope says which
// hosts under those domains are this environment's own. The egress engine
// allows those and refuses every other host under the same domains unless the
// manifest names that host exactly, whatever else the manifest says.
//
// The JSON form is the sidecar's configuration, and the egress engine declares
// a type of the same shape for it because the sidecar image is built from a
// fixed list of files that this one is not on.
type HostScope struct {
	// Platform is the platform's name as a person writes it, for the decision.
	Platform string `json:"platform"`
	// Hosts are this environment's own hosts, exact and lower case.
	Hosts []string `json:"hosts"`
	// Suffixes are the domains every tenant's host sits under, each with its
	// leading dot.
	Suffixes []string `json:"suffixes"`
	// Shared are domains whose hosts every tenant is served from, such as a
	// connection pooler. No host under one is the environment's own, and each
	// is refused unless the manifest names it exactly.
	Shared []string `json:"shared,omitempty"`
	// Origin are hosts of the project the environment was branched from. They
	// are refused like any other tenant's and named in the refusal for what
	// they are, which is production.
	Origin []string `json:"origin,omitempty"`
}
