package env

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain points the user's home, cache and configuration directories at a
// temporary tree for the whole package run. The check cache keeps its key and its
// entries under those directories, so the tests that run checks must not write
// to the real per-user locations on a developer's machine.
func TestMain(m *testing.M) {
	// Playwright finds its browsers under the user's cache directory. Pin that
	// location to the original one before the cache moves, so the browser tests
	// still find the browsers they were run with.
	if os.Getenv("PLAYWRIGHT_BROWSERS_PATH") == "" {
		if cache, err := os.UserCacheDir(); err == nil {
			os.Setenv("PLAYWRIGHT_BROWSERS_PATH", filepath.Join(cache, "ms-playwright"))
		}
	}
	dir, err := os.MkdirTemp("", "af-env-tests-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "env tests: cannot create a temporary home:", err)
		os.Exit(1)
	}
	home := filepath.Join(dir, "home")
	env := map[string]string{
		"HOME":            home,
		"XDG_CACHE_HOME":  filepath.Join(dir, "cache"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"),
	}
	for k, v := range env {
		if err := os.MkdirAll(v, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "env tests: cannot create", v, ":", err)
			os.RemoveAll(dir)
			os.Exit(1)
		}
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, "env tests: cannot set", k, ":", err)
			os.RemoveAll(dir)
			os.Exit(1)
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
