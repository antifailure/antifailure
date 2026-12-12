package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
)

// envSubjects returns the names detection found as environment variables, and
// whether each came from a declaration or from a read in code.
func envSubjects(res *detect.Result) map[string]string {
	out := map[string]string{}
	for _, f := range res.Findings {
		if f.Kind == detect.KindEnvVar {
			out[f.Subject] = f.Value
		}
	}
	return out
}

// A variable read through an application helper is a read like any other:
// serverEnv("X") is how a lot of Next.js code reads its configuration.
func TestEnvReference_AHelperCallIsARead(t *testing.T) {
	t.Parallel()
	res := run(t, "shop", map[string]string{
		"package.json": `{"name":"shop","dependencies":{"next":"15.0.0"}}`,
		"app/page.tsx": "export default function Page() { return null }",
		"lib/server.ts": "export const seal = serverEnv(\"TOKEN_SEAL_KEY\");\n" +
			"export const hook = requireEnv('STRIPE_WEBHOOK_SECRET');\n" +
			"export const cron = optionalEnv(\"CRON_SECRET\");\n",
	})
	subjects := envSubjects(res)
	for _, name := range []string{"TOKEN_SEAL_KEY", "STRIPE_WEBHOOK_SECRET", "CRON_SECRET"} {
		value, found := subjects[name]
		require.True(t, found, "%s is read through a helper and must be found", name)
		require.Equal(t, "referenced", value)
	}
}

// Reads in scripts, workers, tests and docs are not the application's
// configuration, so they are not reported. A declaration in an example file is
// kept wherever it sits, because the author wrote it down.
func TestEnvReference_ReadsOutsideTheApplicationAreNotReported(t *testing.T) {
	t.Parallel()
	res := run(t, "shop", map[string]string{
		"package.json":        `{"name":"shop","dependencies":{"next":"15.0.0"}}`,
		"app/page.tsx":        "export default function Page() { return null }",
		"scripts/seed.ts":     "const a = process.env.BAD_SCRIPT_ONLY;\n",
		"worker/main.py":      "import os\nb = os.environ['ARM_WORKER_ONLY']\n",
		"tests/unit.test.ts":  "const c = process.env.TEST_ONLY_NAME;\n",
		"docs/guide.ts":       "const d = process.env.DOCS_ONLY_NAME;\n",
		".env.example":        "DECLARED_IN_EXAMPLE=\n",
		"scripts/declared.ts": "const e = process.env.DECLARED_IN_EXAMPLE;\n",
	})
	subjects := envSubjects(res)
	for _, name := range []string{"BAD_SCRIPT_ONLY", "ARM_WORKER_ONLY", "TEST_ONLY_NAME", "DOCS_ONLY_NAME"} {
		_, found := subjects[name]
		require.False(t, found, "%s is read only outside the application and must not be reported", name)
	}
	require.Equal(t, "declared", subjects["DECLARED_IN_EXAMPLE"],
		"a declaration in the example file is kept whatever reads it")
}
