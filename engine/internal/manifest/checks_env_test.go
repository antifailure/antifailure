package manifest_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// envManifest is a manifest with one host check that names the given env list.
func envManifest(env string) string {
	return "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"checks:\n  - name: unit\n    command: go\n    env: " + env + "\n"
}

// envRefusals returns the refusals that land on the env list of checks[0], so a
// case cannot pass because some other field was refused.
func envRefusals(ps []manifest.Problem) []manifest.Problem {
	var out []manifest.Problem
	for _, p := range ps {
		if strings.HasPrefix(p.Path, "checks[0].env") {
			out = append(out, p)
		}
	}
	return out
}

func TestChecks_EnvRefusesTheEnginesOwnCredentials(t *testing.T) {
	t.Parallel()
	names := []string{
		"SUPABASE_ACCESS_TOKEN", "AF_TOKEN", "ANTHROPIC_API_KEY", "OPENAI_API_KEY",
		"GITHUB_TOKEN", "GH_TOKEN", "AWS_SECRET_ACCESS_KEY", "DATABASE_URL",
		"MY_APP_TOKEN", "github_token", "PGPASSWORD", "STRIPE_SECRET_KEY",
		"DEPLOY_PRIVATE_KEY", "CUSTOMER_PASSWORD", "SOME_API_KEY",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, envManifest("["+name+"]"))
			refusals := envRefusals(problems(t, err))
			require.NotEmpty(t, refusals, "%s is an engine credential and must be refused", name)
			require.Contains(t, messages(problems(t, err)), "is one of the engine's own credentials")
		})
	}
}

// The variable a manifest names for its database source is a credential the
// engine reads, whatever its name, so a check may not name it either.
func TestChecks_EnvRefusesTheVariableTheManifestNamesAsASecret(t *testing.T) {
	t.Parallel()
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"database:\n  source_url_env: APP_SOURCE_URL\n" +
		"checks:\n  - name: unit\n    command: go\n    env: [APP_SOURCE_URL]\n"
	_, err := parse(t, body)
	ps := problems(t, err)
	require.True(t, hasProblem(ps, "checks[0].env[0]", "is one of the engine's own credentials"), messages(ps))

	m := mustParse(t, "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"+
		"database:\n  source_url_env: APP_SOURCE_URL\n")
	require.Contains(t, manifest.SecretEnvNames(m), "APP_SOURCE_URL")
}

func TestChecks_EnvRefusesMalformedNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"9STARTS_WITH_DIGIT", "HAS-DASH", "HAS.DOT", "HAS SPACE"} {
		_, err := parse(t, envManifest("["+name+"]"))
		require.True(t, hasProblem(problems(t, err), "checks[0].env[0]", "is not an environment variable name"),
			"%q should be refused as a name", name)
	}
	long := strings.Repeat("A", 129)
	_, err := parse(t, envManifest("["+long+"]"))
	require.True(t, hasProblem(problems(t, err), "checks[0].env[0]", "is not an environment variable name"))
}

func TestChecks_EnvRefusesDuplicatesAndTooMany(t *testing.T) {
	t.Parallel()
	_, err := parse(t, envManifest("[FOO_FLAG, FOO_FLAG]"))
	require.True(t, hasProblem(problems(t, err), "checks[0].env[1]", "is named twice"))

	var many []string
	for i := 0; i < 51; i++ {
		many = append(many, "FLAG_"+strings.Repeat("X", i%5)+string(rune('A'+i%26))+strings.Repeat("Y", i/26))
	}
	_, err = parse(t, envManifest("["+strings.Join(many, ", ")+"]"))
	require.True(t, hasProblem(problems(t, err), "checks[0].env", "more than the 50 allowed"))
}

// A service check runs in its container's environment, so a list the engine
// would silently ignore is refused where the author can see it.
func TestChecks_EnvIsRefusedOnAServiceCheck(t *testing.T) {
	t.Parallel()
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"checks:\n  - name: unit\n    command: go\n    service: web\n    env: [FOO_FLAG]\n"
	_, err := parse(t, body)
	require.True(t, hasProblem(problems(t, err), "checks[0].env", "runs in service"))
}

// An image is one place to run a check, beside an environment, with no variable
// of the machine. What contradicts that is refused.
func TestChecks_AnImageStandsAlone(t *testing.T) {
	t.Parallel()
	const service = "services:\n  - name: web\n    port: 3000\n"
	const check = "checks:\n  - name: unit\n    command: pytest\n    image: python:3.13\n"
	m, err := parse(t, "version: 1\nname: shop\n"+service+check)
	require.NoError(t, err)
	require.Equal(t, "python:3.13", m.Checks[0].Image)
	for body, want := range map[string]string{
		service + check + "    service: web\n":    "both an image and a service",
		service + check + "    env: [FOO_FLAG]\n": "asks for environment variables",
		check: "antifailure.yaml has no service",
	} {
		_, err := parse(t, "version: 1\nname: shop\n"+body)
		require.True(t, hasProblem(problems(t, err), "checks[0].image", want), want)
	}
}

func TestChecks_EnvAcceptsOrdinaryFlagNames(t *testing.T) {
	t.Parallel()
	m := mustParse(t, envManifest("[FOO_FLAG, _PRIVATE1, Mixed_Case]"))
	require.Equal(t, []string{"FOO_FLAG", "_PRIVATE1", "Mixed_Case"}, m.Checks[0].Env)
}

// A check may not name a declared variable that holds a secret word, even when
// no credential rule matches it. Each name is refused at its own list position.
func TestChecks_EnvRefusesDeclaredSecretWordNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"MY_TOKEN_COUNT", "MY_AUTH_HEADER"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, envManifest("["+name+"]"))
			refusals := envRefusals(problems(t, err))
			require.NotEmpty(t, refusals, "%s holds a secret word and must be refused", name)
			require.Contains(t, messages(problems(t, err)), "is one of the engine's own credentials")
		})
	}
}

func TestExplainImageLocation(t *testing.T) {
	m := mustParse(t, envManifest("[]")+"    image: python:3.15\n")
	require.Contains(t, manifest.Explain(m, 120), "in image python:3.15")
}
