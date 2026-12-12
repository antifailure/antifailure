package check

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain points the user's home, cache and configuration directories at a
// temporary tree for the whole package run. CacheLocation writes the user's key
// and the cache entries under those directories, so no test may reach the real
// per-user locations on a developer's machine.
func TestMain(m *testing.M) {
	// A helper child re-runs this binary to print the environment it was given.
	// It must see exactly what its parent passed, so it keeps the parent's home.
	if os.Getenv("AF_CHECK_HELPER") != "" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "af-check-tests-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "check tests: cannot create a temporary home:", err)
		os.Exit(1)
	}
	env := map[string]string{
		"HOME":            filepath.Join(dir, "home"),
		"XDG_CACHE_HOME":  filepath.Join(dir, "cache"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"),
	}
	for k, v := range env {
		if err := os.MkdirAll(v, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "check tests: cannot create", v, ":", err)
			os.RemoveAll(dir)
			os.Exit(1)
		}
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, "check tests: cannot set", k, ":", err)
			os.RemoveAll(dir)
			os.Exit(1)
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
