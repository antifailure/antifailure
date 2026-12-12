package detect

import "strings"

// notAppDirs are directory names that hold something other than the code a web
// service runs: operator scripts, background workers in another language,
// tests, documentation, database migrations and build output. A variable read
// or a host called from there is not a fact about the application's
// environment, and listing it buries the ones that are.
var notAppDirs = map[string]bool{
	"scripts": true, "script": true, "worker": true, "workers": true,
	"tests": true, "test": true, "__tests__": true, "e2e": true,
	"docs": true, "doc": true, "tools": true, "tool": true,
	"benchmarks": true, "examples": true, "example": true,
	"fixtures": true, "fixture": true, "supabase": true, "infra": true,
	"deploy": true, "node_modules": true, "vendor": true, "dist": true,
}

// isAppSourcePath reports whether a file belongs to the application itself.
// A hidden directory (.github, .port-ref, .claude) never does.
func isAppSourcePath(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if strings.HasPrefix(seg, ".") || notAppDirs[strings.ToLower(seg)] {
			return false
		}
	}
	return true
}
