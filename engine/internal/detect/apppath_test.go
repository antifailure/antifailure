package detect

import "testing"

func TestIsAppSourcePath(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{
		"src/app/api/stripe/webhook/route.ts": true,
		"src/lib/email.ts":                    true,
		"app/page.tsx":                        true,
		"pages/api/hook.ts":                   true,
		"worker/preset.py":                    false,
		"scripts/qa/run.ts":                   false,
		".port-ref/page.js":                   false,
		".github/workflows/ci.yml":            false,
		"src/tests/helper.ts":                 false,
		"docs/guide.md":                       false,
		"supabase/migrations/1.sql":           false,
		"node_modules/x/index.js":             false,
		"apps/web/src/lib/env.ts":             true,
	} {
		if got := isAppSourcePath(path); got != want {
			t.Errorf("isAppSourcePath(%q) = %v, want %v", path, got, want)
		}
	}
}
