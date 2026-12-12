// Package supabasenames lists the environment variables a Supabase application
// reads and the engine supplies from the environment's own Supabase branch.
//
// It has no dependencies of its own on purpose. The lists are read by the
// Supabase provider, which talks to a real database, and by detection, which
// must decide which variables an init draft can leave to the branch without
// importing the provider's whole dependency tree to find out.
package supabasenames

import (
	"sort"
	"strings"
)

// The variables a Supabase application reads, by what each one holds.
//
// Every framework has its own prefix for a variable the browser may see, and
// Supabase has renamed its keys once, so one value goes by many names. The
// lists are the names Supabase's own quickstarts and templates use. A name
// missing from them is a name an environment keeps production's value under,
// so a new convention belongs here the day it appears.
var (
	// URL is the address of the project's API.
	URL = []string{
		"SUPABASE_URL",
		"NEXT_PUBLIC_SUPABASE_URL",
		"VITE_SUPABASE_URL",
		"PUBLIC_SUPABASE_URL",
		"EXPO_PUBLIC_SUPABASE_URL",
	}
	// Anon are named for the legacy key and Publishable for the newer one.
	// Both hold the key a browser may carry, and either kind of key works
	// under either name, so each list takes its own kind first and the other
	// when the project has only that.
	Anon = []string{
		"SUPABASE_ANON_KEY",
		"NEXT_PUBLIC_SUPABASE_ANON_KEY",
		"VITE_SUPABASE_ANON_KEY",
		"PUBLIC_SUPABASE_ANON_KEY",
		"EXPO_PUBLIC_SUPABASE_ANON_KEY",
	}
	Publishable = []string{
		"SUPABASE_PUBLISHABLE_KEY",
		"NEXT_PUBLIC_SUPABASE_PUBLISHABLE_KEY",
		"NEXT_PUBLIC_SUPABASE_PUBLISHABLE_DEFAULT_KEY",
	}
	// ServiceRole is the same split for the key that bypasses row level security.
	ServiceRole = []string{
		"SUPABASE_SERVICE_ROLE_KEY",
		"SUPABASE_SERVICE_KEY",
	}
	Secret = []string{
		"SUPABASE_SECRET_KEY",
	}
	// PooledURL and DirectURL are the names the Supabase and Vercel
	// integrations, Prisma and the Supabase CLI give a connection string. An
	// application that reads one of these instead of the variable the manifest
	// names would otherwise connect with production's, through a pooler host
	// production and every branch share, where no host rule can tell the two
	// apart.
	PooledURL = []string{"POSTGRES_URL", "POSTGRES_PRISMA_URL"}
	DirectURL = []string{"POSTGRES_URL_NON_POOLING", "SUPABASE_DB_URL", "DIRECT_URL"}
	// Removed are names with no value an environment can be given. The parts
	// of a connection string are no use without the port a contained service
	// connects on, which has no conventional name, and a branch project's JWT
	// secret is not something the Management API hands out. Each is removed,
	// because what it holds is production's.
	Removed = []string{
		"POSTGRES_HOST", "POSTGRES_USER", "POSTGRES_PASSWORD", "POSTGRES_DATABASE",
		"SUPABASE_JWT_SECRET",
	}
)

// ProvidedEnvNames returns every name the engine supplies from the branch, sorted
// and without duplicates. Removed names are not in it: the engine takes them
// away rather than supplying them.
func ProvidedEnvNames() []string {
	var all []string
	for _, list := range [][]string{URL, Anon, Publishable, ServiceRole, Secret, PooledURL, DirectURL} {
		all = append(all, list...)
	}
	return sortedUnique(all)
}

// RemovedEnvNames returns the names the engine removes from an environment, sorted.
func RemovedEnvNames() []string { return sortedUnique(Removed) }

// BrowserPublicEnvNames returns the provided names a browser bundle may read,
// which are the ones a framework prefixes so that it ships them to the page.
// They are public by design, and a draft must never make one of them a
// required secret.
func BrowserPublicEnvNames() []string {
	var out []string
	for _, name := range ProvidedEnvNames() {
		for _, prefix := range []string{"NEXT_PUBLIC_", "VITE_", "PUBLIC_", "EXPO_PUBLIC_"} {
			if strings.HasPrefix(name, prefix) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

func sortedUnique(names []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}
