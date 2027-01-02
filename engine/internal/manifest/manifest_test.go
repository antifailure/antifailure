package manifest_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"gopkg.in/yaml.v3"
	"pgregory.net/rapid"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// minimal is the smallest manifest that validates. Tests build on it so that
// each one shows only what it is about.
const minimal = `
version: 1
name: shop
services:
  - name: web
    port: 3000
`

func parse(t *testing.T, body string) (*schema.Manifest, error) {
	t.Helper()
	return manifest.Parse([]byte(body), "antifailure.yaml", "")
}

func mustParse(t *testing.T, body string) *schema.Manifest {
	t.Helper()
	m, err := parse(t, body)
	require.NoError(t, err)
	return m
}

func problems(t *testing.T, err error) []manifest.Problem {
	t.Helper()
	require.Error(t, err)
	var e *manifest.Errors
	require.ErrorAs(t, err, &e, "expected validation problems, got %v", err)
	return e.Problems
}

func messages(ps []manifest.Problem) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.String())
		b.WriteString("\n")
	}
	return b.String()
}

func TestParse_MinimalManifestValidates(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal)
	require.Equal(t, 1, m.Version)
	require.Equal(t, "shop", m.Name)
	require.Len(t, m.Services, 1)
}

func TestOnlyAWrittenUIDurationIsALimit(t *testing.T) {
	m := mustParse(t, minimal)
	require.Empty(t, m.UI.Duration)
	require.Contains(t, manifest.Explain(m, 100), "3m, up to 12m to finish page checks")
	body, err := yaml.Marshal(m.UI)
	require.NoError(t, err)
	require.NotContains(t, string(body), "duration")

	m = mustParse(t, minimal+"ui: {duration: 3m}\n")
	require.Equal(t, "3m", m.UI.Duration)
	require.Contains(t, strings.Join(strings.Fields(manifest.Explain(m, 100)), " "), "Interface limit 3m")
	_, err = parse(t, minimal+"ui: {duration: 0s}\n")
	require.Contains(t, messages(problems(t, err)), "ui.duration")
}

// The single most important validation rule. A typo that is silently ignored
// produces an environment that is subtly not what the user asked for, and they
// find out in production.
func TestParse_UnknownKeyIsAnErrorWithALineAndASuggestion(t *testing.T) {
	t.Parallel()
	_, err := parse(t, `
version: 1
services:
  - name: web
    port: 3000
    healthpath: /healthz
`)
	ps := problems(t, err)
	require.Len(t, ps, 1)
	require.Contains(t, ps[0].Message, "healthpath")
	require.Contains(t, ps[0].Hint, "health_path", "a near miss must be suggested")
	require.Equal(t, 6, ps[0].Line, "the problem must name the line to edit")
}

func TestParse_UnknownTopLevelKeyIsRejected(t *testing.T) {
	t.Parallel()
	_, err := parse(t, minimal+"\nsevices: []\n")
	ps := problems(t, err)
	require.Contains(t, messages(ps), "sevices")
	require.Contains(t, messages(ps), "services")
}

func TestParse_CollectsEveryProblemAtOnce(t *testing.T) {
	t.Parallel()
	// Fixing a manifest by rerunning the command once per problem is an
	// experience a validator can trivially avoid.
	_, err := parse(t, `
version: 1
name: shop
services:
  - name: web
    kind: web
  - name: web
    kind: web
    port: 3000
  - name: api
    kind: cron
`)
	ps := problems(t, err)
	require.GreaterOrEqual(t, len(ps), 4, "got:\n%s", messages(ps))
	all := messages(ps)
	require.Contains(t, all, "no port")
	require.Contains(t, all, `Two services are both named "web"`)
	require.Contains(t, all, "no schedule")
	require.Contains(t, all, "neither a command nor a path")
}

func TestParse_ProblemsAreOrderedByLine(t *testing.T) {
	t.Parallel()
	_, err := parse(t, `
version: 1
name: shop
services:
  - name: alpha
    kind: web
  - name: beta
    kind: web
`)
	ps := problems(t, err)
	require.GreaterOrEqual(t, len(ps), 2)
	for i := 1; i < len(ps); i++ {
		require.LessOrEqual(t, ps[i-1].Line, ps[i].Line, "problems must be ordered by line")
	}
}

func TestParse_RejectsANewerSchemaVersion(t *testing.T) {
	t.Parallel()
	_, err := parse(t, "version: 99\nservices:\n  - name: web\n    port: 3000\n")
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFMAN003))
	require.Contains(t, err.Error(), "99")
}

func TestParse_AssumesVersionOneWhenAbsent(t *testing.T) {
	t.Parallel()
	// The field has only ever had one value. Refusing would be pedantic.
	m := mustParse(t, "name: shop\nservices:\n  - name: web\n    port: 3000\n")
	require.Equal(t, 1, m.Version)
}

func TestParse_RejectsVersionZeroAndNegative(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"0", "-3"} {
		_, err := parse(t, "version: "+v+"\nservices:\n  - name: web\n    port: 3000\n")
		require.Error(t, err, "version %s must be rejected", v)
	}
}

func TestParse_RejectsAnEmptyDocument(t *testing.T) {
	t.Parallel()
	_, err := parse(t, "")
	ps := problems(t, err)
	require.Contains(t, ps[0].Message, "empty")
	require.Contains(t, ps[0].Hint, "af init")
}

// YAML anchors let a small document expand into a very large one. A manifest
// has no legitimate use for them.
func TestParse_RejectsAnchorsAndAliases(t *testing.T) {
	t.Parallel()
	_, err := parse(t, `
version: 1
name: shop
x: &base
  a: b
services:
  - name: web
    port: 3000
    env: *base
`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "anchors and aliases")
}

func TestParse_RejectsDuplicateKeys(t *testing.T) {
	t.Parallel()
	_, err := parse(t, "version: 1\nname: a\nname: b\nservices:\n  - name: web\n    port: 3000\n")
	require.Error(t, err)
}

func TestParse_RejectsAManifestAboveTheSizeLimit(t *testing.T) {
	t.Parallel()
	big := minimal + "\n# " + strings.Repeat("x", manifest.MaxSize)
	_, err := parse(t, big)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFMAN005))
}

func TestParse_RejectsExcessiveNesting(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("version: 1\ndeep:\n")
	for i := 0; i < 60; i++ {
		b.WriteString(strings.Repeat("  ", i+1) + "a:\n")
	}
	b.WriteString(strings.Repeat("  ", 61) + "b: c\n")
	_, err := parse(t, b.String())
	require.Error(t, err)
}

// Path confinement. A manifest is committed and shared, so a path that escapes
// the repository or depends on one machine's layout is refused.
func TestParse_RejectsPathsOutsideTheRepository(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"../secrets", "/etc", "../../../root", "a/../../b"} {
		_, err := parse(t, "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    path: "+p+"\n")
		ps := problems(t, err)
		require.Contains(t, messages(ps), "outside the repository", "path %q must be refused", p)
	}
}

func TestParse_AcceptsPathsInsideTheRepository(t *testing.T) {
	t.Parallel()
	m := mustParse(t, "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    path: apps/web\n")
	require.Equal(t, "apps/web", m.Services[0].Path)
}

func TestParse_ReportsAMissingServiceDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	_, err := manifest.Parse([]byte(
		"version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    path: apps/web\n"),
		"antifailure.yaml", root)
	ps := problems(t, err)
	require.Contains(t, messages(ps), "does not exist")

	require.NoError(t, os.MkdirAll(filepath.Join(root, "apps", "web"), 0o755))
	_, err = manifest.Parse([]byte(
		"version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    path: apps/web\n"),
		"antifailure.yaml", root)
	require.NoError(t, err)
}

// Two services on one port is an ordinary manifest, not a collision. A port is
// what the service listens on inside its own container, and images pick the
// same few: a Next.js application and PostgREST both listen on 3000. The
// validator refused the pair, which made a property of placement into a rule of
// the manifest and made af init refuse a compose file both runtimes run. The
// runtime conformance suite is where a shared port is checked now, in
// Up_ServicesOnOnePortAreEachReachable.
func TestParse_AcceptsTwoServicesOnOnePort(t *testing.T) {
	t.Parallel()
	m, err := parse(t, `
version: 1
name: shop
services:
  - name: web
    port: 3000
  - name: api
    port: 3000
`)
	require.NoError(t, err)
	require.Len(t, m.Services, 2)
	require.Equal(t, 3000, m.Services[0].Port)
	require.Equal(t, 3000, m.Services[1].Port)
}

func TestParse_RejectsADependencyCycle(t *testing.T) {
	t.Parallel()
	_, err := parse(t, `
version: 1
name: shop
services:
  - name: web
    port: 3000
    depends_on: [api]
  - name: api
    port: 3001
    depends_on: [worker]
  - name: worker
    kind: worker
    depends_on: [web]
`)
	msg := messages(problems(t, err))
	require.Contains(t, msg, "cycle")
	require.Contains(t, msg, "Nothing could start first")
}

func TestParse_RejectsASelfDependency(t *testing.T) {
	t.Parallel()
	_, err := parse(t, "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    depends_on: [web]\n")
	require.Contains(t, messages(problems(t, err)), "depends on itself")
}

func TestParse_RejectsAnUndeclaredDependency(t *testing.T) {
	t.Parallel()
	_, err := parse(t, "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    depends_on: [ghost]\n")
	require.Contains(t, messages(problems(t, err)), `depends on "ghost"`)
}

func TestParse_AcceptsAValidDependencyOrder(t *testing.T) {
	t.Parallel()
	mustParse(t, `
version: 1
name: shop
services:
  - name: web
    port: 3000
    depends_on: [api]
  - name: api
    port: 3001
`)
}

// A build argument is recorded in image metadata and readable by anyone who can
// pull the image.
func TestParse_RejectsASecretShapedBuildArgument(t *testing.T) {
	t.Parallel()
	_, err := parse(t, `
version: 1
name: shop
services:
  - name: web
    port: 3000
    build:
      args:
        STRIPE_SECRET_KEY: something
`)
	msg := messages(problems(t, err))
	require.Contains(t, msg, "named like a secret")
	require.Contains(t, msg, "readable by anyone who can pull the image")
}

func TestParse_RejectsACredentialShapedLiteralValue(t *testing.T) {
	t.Parallel()
	// A manifest is committed, so a literal credential in it is a leak.
	body := "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    env:\n      - name: URL\n        value: " +
		"postgres://user:supersecretpassword@db:5432/app\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "shaped like a credential")
}

// The evasion that got a real private key into this repository's own manifest.
//
// The prefix list reads the first characters of the value, so a literal
// beginning with BEGIN is refused and the same key base64 encoded is not. That
// is not a hypothesis about what somebody might do: antifailure.yaml carried a
// 2048 bit RSA key encoded exactly that way, and the comment beside it named
// the encoding as the way past this check.
func TestParse_RejectsAPrivateKeyThatWasEncodedToGetPastTheCheck(t *testing.T) {
	t.Parallel()
	pem := "-----BEGIN " + "PRIVATE KEY-----\n" + strings.Repeat("MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj", 4) +
		"\n-----END " + "PRIVATE KEY-----\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(pem))
	body := "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    env:\n" +
		"      - name: AF_GITHUB_APP_PRIVATE_KEY\n        value: " + encoded + "\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "shaped like a credential")

	// And the same key written plainly, which the prefix list already caught
	// and which must keep being caught.
	plain := "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    env:\n" +
		"      - name: AF_GITHUB_APP_PRIVATE_KEY\n        value: |\n" +
		"          " + strings.ReplaceAll(strings.TrimSuffix(pem, "\n"), "\n", "\n          ") + "\n"
	require.Contains(t, messages(problems(t, mustFail(t, plain))), "shaped like a credential")
}

func TestParse_RejectsBothValueAndFrom(t *testing.T) {
	t.Parallel()
	body := "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    env:\n      - name: A\n        value: x\n        from: doppler\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "both value and from")
}

func TestParse_RejectsADuplicateEnvironmentVariable(t *testing.T) {
	t.Parallel()
	body := "version: 1\nname: s\nservices:\n  - name: web\n    port: 3000\n    env:\n      - name: A\n      - name: A\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "declared twice")
}

func TestParse_WarnsWhenEgressDefaultIsAllow(t *testing.T) {
	t.Parallel()
	body := minimal + "\negress:\n  default: allow\n"
	msg := messages(problems(t, mustFail(t, body)))
	require.Contains(t, msg, "reach the whole internet")
	require.Contains(t, msg, "emails a real customer")
}

func TestParse_RejectsAWildcardRuleThatIsNotBlock(t *testing.T) {
	t.Parallel()
	body := minimal + "\negress:\n  rules:\n    - host: '*'\n      mode: allow\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "Only block may match everything")
}

func TestParse_AcceptsAWildcardBlockRule(t *testing.T) {
	t.Parallel()
	mustParse(t, minimal+"\negress:\n  rules:\n    - host: '*'\n      mode: block\n")
}

func TestParse_RejectsASandboxRuleWithNoCredential(t *testing.T) {
	t.Parallel()
	body := minimal + "\negress:\n  rules:\n    - host: api.stripe.com\n      mode: sandbox\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "names no credential")
}

func TestParse_ReportsARuleThatCanNeverApply(t *testing.T) {
	t.Parallel()
	body := minimal + `
egress:
  rules:
    - host: api.example.com
      mode: allow
    - host: api.example.com
      mode: block
`
	require.Contains(t, messages(problems(t, mustFail(t, body))), "never applies")
}

func TestParse_ReportsThatSynthNeverProducesAPass(t *testing.T) {
	t.Parallel()
	body := minimal + "\negress:\n  rules:\n    - host: api.example.com\n      mode: synth\n"
	msg := messages(problems(t, mustFail(t, body)))
	require.Contains(t, msg, "unverified rather than pass")
}

func TestParse_RejectsAnInvalidHostPattern(t *testing.T) {
	t.Parallel()
	for _, h := range []string{
		"not a host", "-leading.com", "trailing-.com", "a..b.com", ".leading",
		// A star is a whole label or nothing. Reading web-*.example.com as a
		// prefix match would match hosts nobody wrote down, and a pattern of
		// stars alone is a match all wearing the clothes of a named rule.
		"web-*.example.com", "api.*com", "*.exa*mple.com", "*.*", "*.*.*",
	} {
		body := minimal + "\negress:\n  rules:\n    - host: '" + h + "'\n      mode: block\n"
		require.Contains(t, messages(problems(t, mustFail(t, body))), "not a valid hostname",
			"host %q must be rejected", h)
	}
}

func TestParse_AcceptsValidHostPatterns(t *testing.T) {
	t.Parallel()
	for _, h := range []string{
		"api.stripe.com", "*.stripe.com", "10.0.0.1", "localhost", "api.example.com:8443",
		// The shape the cloud catalog needs. Refusing it here while the policy
		// engine compiles it would mean af up fails on a manifest af init
		// wrote, which is the worst version of a disagreement between two
		// implementations of one rule.
		"email.*.amazonaws.com", "*.s3.*.amazonaws.com", "sts.*.amazonaws.com",
	} {
		body := minimal + "\negress:\n  rules:\n    - host: '" + h + "'\n      mode: block\n"
		_, err := parse(t, body)
		require.NoError(t, err, "host %q must be accepted", h)
	}
}

func TestParse_RejectsAnInvalidRateLimit(t *testing.T) {
	t.Parallel()
	body := minimal + "\negress:\n  rules:\n    - host: a.example.com\n      mode: allow\n      rate_limit: fast\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "not valid")
}

// Invariants run inside a read only transaction, so Postgres refuses a write
// regardless. Catching it at validation means the author finds out when they
// write the manifest rather than when the first workflow finishes.
func TestParse_RejectsAnInvariantThatCouldWrite(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"update":            "UPDATE users SET email = 'x'",
		"delete":            "DELETE FROM users",
		"insert":            "INSERT INTO users (id) VALUES (1)",
		"drop":              "DROP TABLE users",
		"truncate":          "TRUNCATE users",
		"two statements":    "SELECT 1; DELETE FROM users",
		"comment smuggling": "SELECT 1 -- ok\n; DROP TABLE users",
		"function call":     "SELECT pg_sleep(30)",
		"file read":         "SELECT pg_read_file('/etc/passwd')",
		"set":               "SET session_replication_role = replica",
		"not a query":       "VACUUM FULL",
	}
	for name, sql := range cases {
		body := minimal + "\ninvariants:\n  - name: check\n    sql: \"" + strings.ReplaceAll(sql, "\n", "\\n") + "\"\n"
		require.Contains(t, messages(problems(t, mustFail(t, body))), "not read only",
			"invariant %s must be rejected", name)
	}
}

func TestParse_AcceptsReadOnlyInvariants(t *testing.T) {
	t.Parallel()
	// Including ones whose column names contain forbidden keywords, which a
	// naive substring check would reject.
	cases := []string{
		"SELECT id FROM orders WHERE total < 0",
		"WITH bad AS (SELECT 1) SELECT * FROM bad",
		"SELECT id, created_at, updated_at FROM users WHERE deleted_at IS NULL AND id > 0",
		"SELECT 1 FROM subscriptions s LEFT JOIN customers c ON c.id = s.customer_id WHERE c.id IS NULL",
		"SELECT id FROM t; ",
	}
	for _, sql := range cases {
		body := minimal + "\ninvariants:\n  - name: check\n    sql: \"" + sql + "\"\n"
		_, err := parse(t, body)
		require.NoError(t, err, "invariant %q must be accepted", sql)
	}
}

func TestParse_RejectsAWorkflowNamingAnUnknownPersona(t *testing.T) {
	t.Parallel()
	body := minimal + `
personas:
  - name: owner
workflows:
  - name: sign-up
    description: Create an account and confirm the welcome email arrives.
    persona: ghost
`
	require.Contains(t, messages(problems(t, mustFail(t, body))), "not a declared test user")
}

func TestParse_RejectsAWorkflowWithNoPersonaAtAll(t *testing.T) {
	t.Parallel()
	body := minimal + `
workflows:
  - name: sign-up
    description: Create an account and confirm the welcome email arrives.
`
	require.Contains(t, messages(problems(t, mustFail(t, body))), "names no test user")
}

func TestParse_RejectsATooShortWorkflowDescription(t *testing.T) {
	t.Parallel()
	body := minimal + "\npersonas:\n  - name: owner\nworkflows:\n  - name: w\n    description: do it now\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "too short to plan from")
}

func TestParse_RejectsPersonasSharingAnAddress(t *testing.T) {
	t.Parallel()
	body := minimal + "\npersonas:\n  - name: a\n    email: same@example.test\n  - name: b\n    email: same@example.test\n"
	msg := messages(problems(t, mustFail(t, body)))
	require.Contains(t, msg, "share the address")
	require.Contains(t, msg, "routes messages by recipient")
}

func TestParse_RejectsAnInvalidCronExpression(t *testing.T) {
	t.Parallel()
	for _, expr := range []string{"* * *", "99 * * * *", "* 25 * * *", "not a cron", "*/0 * * * *"} {
		body := "version: 1\nname: s\nservices:\n  - name: job\n    kind: cron\n    command: run\n    schedule: \"" + expr + "\"\n"
		require.Contains(t, messages(problems(t, mustFail(t, body))), "not valid",
			"cron %q must be rejected", expr)
	}
}

func TestParse_AcceptsValidCronExpressions(t *testing.T) {
	t.Parallel()
	for _, expr := range []string{"0 3 * * *", "*/15 * * * *", "0 0 1 1 0", "0,30 * * * 1-5", "CRON_TZ=Europe/London 0 3 * * *"} {
		body := "version: 1\nname: s\nservices:\n  - name: job\n    kind: cron\n    command: run\n    schedule: \"" + expr + "\"\n"
		_, err := parse(t, body)
		require.NoError(t, err, "cron %q must be accepted", expr)
	}
}

func TestParse_RejectsBothASourceAndASeed(t *testing.T) {
	t.Parallel()
	body := minimal + "\ndatabase:\n  source_url_env: PROD_URL\n  seed: npm run seed\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "not both")
}

func TestParse_RejectsRemoteGoldenStorageWithNoURL(t *testing.T) {
	t.Parallel()
	body := minimal + "\ndatabase:\n  golden:\n    storage: azure_blob\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "no URL is given")
}

func TestParse_RejectsSubsettingWithNoSeedTable(t *testing.T) {
	t.Parallel()
	body := minimal + "\ndatabase:\n  subset:\n    enabled: true\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "no seed table")
}

func TestParse_RejectsALoadDurationAboveTheCap(t *testing.T) {
	t.Parallel()
	body := minimal + "\nload:\n  enabled: true\n  duration: 60m\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "fifteen minute cap")
}

func TestParse_RejectsARouteListedAsBothSafeAndUnsafe(t *testing.T) {
	t.Parallel()
	body := minimal + "\nload:\n  enabled: true\n  safe_routes: [/api/items]\n  unsafe_routes: [/api/items]\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "both safe and unsafe")
}

func TestParse_RejectsKubernetesWithTheLocalhostDomain(t *testing.T) {
	t.Parallel()
	body := minimal + "\nruntime:\n  provider: kubernetes\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "still localhost")
}

func mustFail(t *testing.T, body string) error {
	t.Helper()
	_, err := parse(t, body)
	require.Error(t, err, "expected this manifest to be rejected:\n%s", body)
	return err
}

func TestNormalize_AppliesEveryDefault(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal)

	require.Equal(t, schema.ServiceWeb, m.Services[0].Kind)
	require.Equal(t, "/", m.Services[0].HealthPath)
	require.Equal(t, "180s", m.Services[0].HealthTimeout)
	// replicas and resources are deliberately not defaulted. Nothing reads
	// any of the three, validate refuses one an author writes, and a default
	// here would put a refused key into every normalized manifest.
	require.Zero(t, m.Services[0].Replicas)
	require.Nil(t, m.Services[0].Resources)
	require.Equal(t, schema.BuildAuto, m.Services[0].Build.Strategy)

	require.Equal(t, schema.DBDocker, m.Database.Provider)
	require.Equal(t, 17, m.Database.Version)
	require.Equal(t, "DATABASE_URL", m.Database.URLEnv)
	require.Equal(t, "masking.yaml", m.Database.MaskingRules)
	require.Equal(t, 5, m.Database.Golden.Retain)

	// The one default that is a promise rather than a convenience.
	require.Equal(t, schema.ModeBlock, m.Egress.Default)
	require.False(t, m.Egress.AllowIPv6)

	require.Equal(t, schema.RuntimeLocal, m.Runtime.Provider)
	require.Equal(t, "localhost", m.Runtime.Domain)
	// A day, not the week this used to be. The week was chosen when nothing
	// read runtime.ttl, so it cost nothing and expired nothing; now that the
	// reaper enforces it, it is the difference between paying for an
	// environment for a day and paying for it for a week.
	require.Equal(t, "24h", m.Runtime.TTL)
	// The old default is now the ceiling on af env extend, so the environment
	// somebody genuinely needs for a week can still have one, by asking.
	require.Equal(t, "168h", m.Runtime.MaxTTL)
	require.Equal(t, schema.GitHubActions, m.GitHub.Mode)
	require.Equal(t, schema.ForkLabel, m.GitHub.ForkPolicy,
		"a fork must not run with this environment's credentials by default")
	require.True(t, *m.Insights.Enabled)
}

func TestNormalize_DefaultsPersonaEmailToAReservedDomain(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+"\npersonas:\n  - name: owner\n")
	// example.test is reserved by RFC 6761 and can never receive mail, so a
	// persona address cannot become a real one by accident.
	require.Equal(t, "owner@example.test", m.Personas[0].Email)
}

func TestNormalize_DefaultsWorkflowPersonaToTheFirst(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+`
personas:
  - name: owner
  - name: member
workflows:
  - name: sign-up
    description: Create an account and confirm the welcome email arrives.
`)
	require.Equal(t, "owner", m.Workflows[0].Persona)
	require.Equal(t, "/", m.Workflows[0].StartPath)
	require.Equal(t, 60, m.Workflows[0].Budget.Steps)
}

func TestNormalize_IsIdempotent(t *testing.T) {
	t.Parallel()
	// Running normalization twice must change nothing, or a manifest would
	// mean something different depending on how many times it was loaded.
	rapid.Check(t, func(rt *rapid.T) {
		body := genManifestYAML(rt)
		first, err := manifest.Parse([]byte(body), "antifailure.yaml", "")
		if err != nil {
			return // an invalid manifest is not what this property is about
		}
		out, err := yaml.Marshal(first)
		if err != nil {
			rt.Fatalf("marshal: %v", err)
		}
		second, err := manifest.Parse(out, "antifailure.yaml", "")
		if err != nil {
			rt.Fatalf("a normalized manifest failed to reparse: %v\n%s", err, out)
		}
		again, err := yaml.Marshal(second)
		if err != nil {
			rt.Fatalf("marshal: %v", err)
		}
		if string(out) != string(again) {
			rt.Fatalf("normalization is not idempotent:\n--- first ---\n%s\n--- second ---\n%s", out, again)
		}
	})
}

func genManifestYAML(rt *rapid.T) string {
	var b strings.Builder
	b.WriteString("version: 1\nname: app\nservices:\n")
	n := rapid.IntRange(1, 3).Draw(rt, "services")
	for i := 0; i < n; i++ {
		kind := rapid.SampledFrom([]string{"web", "worker"}).Draw(rt, "kind")
		b.WriteString("  - name: svc" + string(rune('a'+i)) + "\n")
		b.WriteString("    kind: " + kind + "\n")
		if kind == "web" {
			b.WriteString("    port: " + itoa(3000+i) + "\n")
		}
		if rapid.Bool().Draw(rt, "haspath") {
			b.WriteString("    path: apps/svc" + string(rune('a'+i)) + "\n")
		}
	}
	if rapid.Bool().Draw(rt, "egress") {
		b.WriteString("egress:\n  rules:\n    - host: api.example.com\n      mode: block\n")
	}
	if rapid.Bool().Draw(rt, "persona") {
		b.WriteString("personas:\n  - name: owner\n")
	}
	return b.String()
}

func itoa(n int) string {
	return string(rune('0'+n/1000)) + string(rune('0'+(n/100)%10)) +
		string(rune('0'+(n/10)%10)) + string(rune('0'+n%10))
}

func TestParseDuration(t *testing.T) {
	t.Parallel()
	cases := map[string]time.Duration{
		"30s":   30 * time.Second,
		"5m":    5 * time.Minute,
		"168h":  168 * time.Hour,
		"7d":    7 * 24 * time.Hour,
		"500ms": 500 * time.Millisecond,
	}
	for in, want := range cases {
		got, err := manifest.ParseDuration(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	for _, bad := range []string{"", "7 days", "d", "abc", "1y"} {
		_, err := manifest.ParseDuration(bad)
		require.Error(t, err, "%q must be rejected", bad)
	}
}

func TestParseRate(t *testing.T) {
	t.Parallel()
	n, unit, err := manifest.ParseRate("600/m")
	require.NoError(t, err)
	require.Equal(t, 600, n)
	require.Equal(t, "m", unit)
	for _, bad := range []string{"", "/s", "10/", "0/s", "-1/s", "10/d", "ten/s"} {
		_, _, err := manifest.ParseRate(bad)
		require.Error(t, err, "%q must be rejected", bad)
	}
}

func TestFind_WalksUpFromASubdirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, manifest.FileName), []byte(minimal), 0o600))
	deep := filepath.Join(root, "apps", "web", "src")
	require.NoError(t, os.MkdirAll(deep, 0o755))

	// Commands are run from wherever the developer happens to be.
	got, err := manifest.Find(deep)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, manifest.FileName), got)
}

func TestFind_ReportsAF_MAN_001WhenThereIsNone(t *testing.T) {
	t.Parallel()
	_, err := manifest.Find(t.TempDir())
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFMAN001))

	// The message names what is missing; the next step names the fix. The
	// command boundary prints both, so both have to carry their half.
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	require.Contains(t, coded.Message(), "No antifailure.yaml was found")
	require.Contains(t, coded.NextStep(), "af setup")
}

func TestLoad_ReadsFromDisk(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, manifest.FileName)
	require.NoError(t, os.WriteFile(path, []byte(minimal), 0o600))

	m, err := manifest.Load(path)
	require.NoError(t, err)
	require.Equal(t, "shop", m.Name)
}

func TestLoad_ReportsAMissingFile(t *testing.T) {
	t.Parallel()
	_, err := manifest.Load(filepath.Join(t.TempDir(), manifest.FileName))
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFMAN001))
}

func TestLoad_ReportsAFileAboveTheSizeLimit(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), manifest.FileName)
	require.NoError(t, os.WriteFile(path, make([]byte, manifest.MaxSize+1), 0o600))
	_, err := manifest.Load(path)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFMAN005))
}

func TestExplain_RendersEverySection(t *testing.T) {
	t.Parallel()
	m := mustParse(t, `
version: 1
name: shop
services:
  - name: web
    port: 3000
    migrate: npx prisma migrate deploy
    env:
      - name: STRIPE_KEY
        sandbox: true
  - name: worker
    kind: worker
    replicas: 3
    resources:
      cpu: 500m
      memory: 2Gi
  - name: nightly
    kind: cron
    command: node scripts/nightly.js
    schedule: 0 3 * * *
database:
  provider: docker
  source_url_env: PROD_DATABASE_URL
egress:
  rules:
    - host: api.stripe.com
      mode: sandbox
      credential: STRIPE_KEY
      note: Billing runs against the Stripe sandbox.
personas:
  - name: owner
    role: admin
workflows:
  - name: subscribe
    description: Sign in, choose the pro plan, complete checkout, and confirm the plan shows as pro.
invariants:
  - name: no-orphan-subscriptions
    sql: SELECT s.id FROM subscriptions s LEFT JOIN customers c ON c.id = s.customer_id WHERE c.id IS NULL
    description: Every subscription belongs to a customer.
load:
  enabled: true
  source: access_log
  source_config:
    path: traffic/access.log
diversity:
  enabled: true
  agents_per_workflow: 3
  mix: aggressive_diversity
  variance: high
  personalities:
    - id: skeptic
    - id: explorer
chaos:
  enabled: true
  crash_recovery:
    writers: 4
    commits_before_fault: 500
  faults:
    - name: postgres-crash
      kind: process_kill
      target: database
      process: "postgres: checkpointer"
`)
	// Compared with the line breaks collapsed, because what is being asserted
	// is what the page SAYS, not where the renderer happened to wrap it. A
	// phrase split across a wrap is the same phrase to a reader and a
	// different string to strings.Contains, and a test that cannot tell those
	// apart fails every time the wrapping improves.
	out := strings.Join(strings.Fields(manifest.Explain(m, 0)), " ")
	for _, want := range []string{
		"Application shop", "web", "worker", "nightly", "0 3 * * *",
		// A manifest asking for three instances of a worker says so on the
		// page that explains what the environment will be. It is the line
		// that tells a reader they are looking at a topology rather than a
		// single copy of everything.
		"instances 3",
		// And the size, for the same reason. A twin whose heavy datastore
		// cannot be sized is not a twin of a production topology, so the page
		// that explains what the environment will be has to say what each
		// service was given.
		"size 500m CPU, 2Gi memory, requested and capped",
		"npx prisma migrate deploy", "STRIPE_KEY (sandbox)",
		"PROD_DATABASE_URL", "never stored",
		"api.stripe.com", "sandbox", "Billing runs against the Stripe sandbox.",
		"owner@example.test", "subscribe", "no-orphan-subscriptions",
		"Insights", "Runtime", "GitHub", "antifailure:allow", "Load",
		// The diversity block, when enabled, is part of what the environment
		// will be, so the page that explains the effective configuration says
		// how many personality varied agents run and which personalities.
		"Diversity", "3 per task", "aggressive_diversity mix", "high variance",
		"skeptic, explorer",
		// The chaos block, when enabled, is the one part of the effective
		// configuration that says something will be BROKEN, so a reader has
		// to be able to see what and how hard from the page that explains
		// what the run will do.
		"Chaos", "postgres-crash process_kill on database",
		"matching postgres: checkpointer",
		"crash recovery 4 writers, 500 commits before a fault",
	} {
		require.Contains(t, out, want, "Explain must mention %q", want)
	}
	require.NotContains(t, out, "—", "prose must not use an em dash")
}

func TestExplain_SaysNothingAboutSizeWhereNoSizeWasNamed(t *testing.T) {
	t.Parallel()
	// The control on the line above, and the same judgement the instance count
	// gets. Every service that named nothing runs uncapped, and a line saying
	// so on all of them would train the eye past the one manifest where it
	// says 2Gi.
	out := strings.Join(strings.Fields(manifest.Explain(mustParse(t, minimal), 0)), " ")
	require.NotContains(t, out, "size ")
	require.NotContains(t, out, "uncapped")
}

func TestExplain_SaysWhichHalfOfTheSizeWasNamed(t *testing.T) {
	t.Parallel()
	// Both halves are printed together because they are one decision. A
	// service capped on memory and not on CPU is a different environment from
	// one capped on both, and printing only the half that was set would make
	// the two read alike.
	m := mustParse(t, minimal+"    resources:\n      memory: 512Mi\n")
	out := strings.Join(strings.Fields(manifest.Explain(m, 0)), " ")
	require.Contains(t, out, "size 512Mi memory, requested and capped; CPU uncapped")
}

func TestExplain_DoesNotPromiseAMaskingFileThatMayNotBeThere(t *testing.T) {
	t.Parallel()
	// The path is filled in whether or not the file exists, and the engine reads
	// its built in rules when it does not. Naming it alone read as though this
	// had looked.
	out := strings.Join(strings.Fields(manifest.Explain(mustParse(t, minimal), 0)), " ")
	require.Contains(t, out, "masking masking.yaml if present, else the built in rules")
}

func TestExplain_SaysWhenThereAreNoRules(t *testing.T) {
	t.Parallel()
	out := manifest.Explain(mustParse(t, minimal), 0)
	require.Contains(t, out, "no rules, so every outbound request is refused")
	require.Contains(t, out, "subset       off")
}

func TestSummary(t *testing.T) {
	t.Parallel()
	m := mustParse(t, `
version: 1
name: shop
services:
  - name: web
    port: 3000
  - name: api
    port: 3001
  - name: worker
    kind: worker
personas:
  - name: owner
workflows:
  - name: subscribe
    description: Sign in and complete checkout, then confirm the plan shows as pro.
`)
	require.Equal(t, "shop: 2 webs, 1 worker, docker database, 1 workflow", manifest.Summary(m))
}

func TestHosts_ListsEveryHostSorted(t *testing.T) {
	t.Parallel()
	m := mustParse(t, `
version: 1
name: shop
services:
  - name: web
    port: 3000
    build:
      allow_hosts: [registry.npmjs.org]
egress:
  rules:
    - host: api.stripe.com
      mode: block
    - host: '*.sendgrid.com'
      mode: capture
`)
	require.Equal(t, []string{"*.sendgrid.com", "api.stripe.com", "registry.npmjs.org"}, manifest.Hosts(m))
}

// The alias scan is bounded so that a hostile document cannot make validation
// itself the denial of service. But an unfinished scan cannot claim there are
// no aliases, and the decoder that runs next expands them. Refusing an
// unscannable document is what keeps the alias check meaningful.
func TestParse_RefusesADocumentTooLargeToScanForAliases(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("version: 1\nname: app\nbig:\n")
	for i := 0; i < 60000; i++ {
		b.WriteString("  - a\n")
	}
	_, err := parse(t, b.String())
	require.Error(t, err)
	require.Contains(t, err.Error(), "more than")
	require.Contains(t, err.Error(), "nodes")
}

func TestParse_ReportsAtMostAFixedNumberOfProblems(t *testing.T) {
	t.Parallel()
	// Nobody reads the two hundredth message, and locating each one walks the
	// document, so an unbounded report is quadratic as well as unhelpful.
	var b strings.Builder
	b.WriteString("version: 1\nname: app\nservices:\n")
	for i := 0; i < 200; i++ {
		b.WriteString("  - name: svc\n    kind: web\n")
	}
	_, err := parse(t, b.String())
	ps := problems(t, err)
	require.LessOrEqual(t, len(ps), 41)
	require.Contains(t, messages(ps), "more problems, not listed")
}

// A platform cron, such as the ones vercel.json declares, calls an HTTP path
// on a schedule and has no command at all. Demanding one would make af init
// generate a manifest that af up then refuses.
func TestParse_AcceptsACronServiceThatCallsAPathInsteadOfACommand(t *testing.T) {
	t.Parallel()
	mustParse(t, `
version: 1
name: shop
services:
  - name: web
    port: 3000
  - name: cron-dunning
    kind: cron
    health_path: /api/cron/dunning
    schedule: 0 6 * * *
`)
}

func TestErrors_CarryTheManifestErrorCode(t *testing.T) {
	t.Parallel()
	// A typo in somebody's manifest must not be reported as an unclassified
	// failure whose next step is "please report it". Telling a user to file a
	// bug for their own configuration mistake is worse than saying nothing.
	dir := t.TempDir()
	path := filepath.Join(dir, "antifailure.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`version: 1
name: bad
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
database:
  provider: docker
  version: 17
egress:
  default: block
  rules:
    - host: api.example.com
      mode: allow
      credential: EXAMPLE_TOKEN
`), 0o644))

	_, err := manifest.Load(path)
	require.Error(t, err)

	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded), "a validation failure must carry a code")
	require.Equal(t, aferrors.AFMAN002, coded.Code())
	require.Equal(t, aferrors.ExitConfiguration, coded.ExitCode())
	require.Contains(t, coded.Message(), "credential is only used in sandbox mode")
	require.Contains(t, coded.NextStep(), "af doctor")
}

func TestErrors_CountsSeveralProblemsInTheMessage(t *testing.T) {
	t.Parallel()
	e := &manifest.Errors{Path: "x.yaml", Problems: []manifest.Problem{
		{Path: "a", Message: "first thing."},
		{Path: "b", Message: "second thing."},
	}}
	var coded *aferrors.Error
	require.True(t, aferrors.As(e, &coded))
	require.Contains(t, coded.Message(), "2 problems.")
	require.Contains(t, coded.Message(), "first thing.")
	require.Contains(t, coded.Message(), "second thing.")
}

func TestErrors_WithNoProblemsSaysSoRatherThanLying(t *testing.T) {
	t.Parallel()
	// Unreachable through Load, which never builds an empty problem list. If
	// it ever became reachable, an error that renders as "is not valid: " with
	// nothing after it would send somebody looking for a line that does not
	// exist.
	e := &manifest.Errors{Path: "x.yaml"}
	var coded *aferrors.Error
	require.True(t, aferrors.As(e, &coded))
	require.Contains(t, coded.Message(), "itself a bug")
}

// A hosted provider needs two things the manifest did not have a place for:
// which project to create branches in, and which variable holds the key that
// reaches it. The second is named rather than carried, for the same reason
// source_url_env is: a manifest is committed and a key is not.
//
// The JSON Schema refuses a field it does not know about, so the Go type and
// the schema have to agree before a manifest like this loads at all. That is
// what this proves.
func TestParse_AcceptsAHostedDatabaseProvider(t *testing.T) {
	t.Parallel()
	m := mustParse(t, `
version: 1
name: shopfront
services:
  - name: web
    kind: web
    command: npm start
    port: 3000
database:
  provider: neon
  version: 17
  project: dawn-river-12345678
  api_key_env: MY_NEON_KEY
  max_branches: 5
`)
	require.Equal(t, schema.DBNeon, m.Database.Provider)
	require.Equal(t, "dawn-river-12345678", m.Database.Project)
	require.Equal(t, "MY_NEON_KEY", m.Database.APIKeyEnv)
	require.Equal(t, 5, m.Database.MaxBranches)
}

func TestParse_LeavesTheHostedFieldsEmptyForDocker(t *testing.T) {
	t.Parallel()
	// Nothing invents a project for the local provider, which does not have
	// one. A default here would be a value somebody has to notice is wrong.
	m := mustParse(t, minimal)
	require.Empty(t, m.Database.Project)
	require.Empty(t, m.Database.APIKeyEnv)
	require.Zero(t, m.Database.MaxBranches)
}

// One browser, several sessions.
//
// The case that earned `personas` as a list is this repository's own: an
// operator who is also a customer holds the portal cookie and the console
// cookie in one browser, and a check keyed on the first refused every mutation
// made with the second. A workflow that signs in as one persona can never hold
// both, so the failure could not be rehearsed however the workflow was
// written. These pin down what the list means: every name is a persona, the
// last one is who the workflow acts as, and a single `persona` that disagrees
// with it is refused rather than silently outranked.
const twoSessions = minimal + `
personas:
  - name: operator
    email: operator@example.test
    login: password
    sign_in_path: /admin
  - name: owner
    email: owner@example.test
    login: magic_link
`

func TestParse_AWorkflowMaySignInAsSeveralPersonas(t *testing.T) {
	t.Parallel()
	m := mustParse(t, twoSessions+`
workflows:
  - name: both-at-once
    description: Sign in to the portal, then to the console, and open the plan page.
    personas: [operator, owner]
    start_path: /plan
`)
	w := m.Workflows[0]
	require.Equal(t, []string{"operator", "owner"}, w.Personas)
	// The last session is the identity the workflow acts as, so every reader
	// of Persona, the report's "as" column included, sees the console user.
	require.Equal(t, "owner", w.Persona)
	require.Equal(t, "/admin", m.Personas[0].SignInPath)
	require.Equal(t, "", m.Personas[1].SignInPath)
	// And the explanation names every session, because "as owner" would hide
	// the operator one that is the point of the workflow.
	out := strings.Join(strings.Fields(manifest.Explain(m, 0)), " ")
	require.Contains(t, out, "both-at-once as operator+owner")
}

func TestParse_RejectsAWorkflowSigningInAsAnUndeclaredPersonaInTheList(t *testing.T) {
	t.Parallel()
	msg := messages(problems(t, mustFail(t, twoSessions+`
workflows:
  - name: both-at-once
    description: Sign in to the portal, then to the console, and open the plan page.
    personas: [operator, onwer]
`)))
	require.Contains(t, msg, `signs in as "onwer", which is not a declared test user`)
}

func TestParse_RejectsAWorkflowSigningInAsThePersonaTwice(t *testing.T) {
	t.Parallel()
	msg := messages(problems(t, mustFail(t, twoSessions+`
workflows:
  - name: both-at-once
    description: Sign in to the portal, then to the console, and open the plan page.
    personas: [operator, operator]
`)))
	require.Contains(t, msg, `signs in as "operator" twice`)
}

func TestParse_RejectsAPersonaThatDisagreesWithTheListItSignsInAs(t *testing.T) {
	t.Parallel()
	msg := messages(problems(t, mustFail(t, twoSessions+`
workflows:
  - name: both-at-once
    description: Sign in to the portal, then to the console, and open the plan page.
    persona: operator
    personas: [operator, owner]
`)))
	require.Contains(t, msg, `sets persona to "operator" and personas ending in "owner"`)
	// Agreeing is allowed: the author has said the same thing twice.
	mustParse(t, twoSessions+`
workflows:
  - name: both-at-once
    description: Sign in to the portal, then to the console, and open the plan page.
    persona: owner
    personas: [operator, owner]
`)
}

func TestParse_SuggestsSignInPathForATypo(t *testing.T) {
	t.Parallel()
	msg := messages(problems(t, mustFail(t, minimal+`
personas:
  - name: operator
    signin_path: /admin
`)))
	require.Contains(t, msg, "sign_in_path")
}

// A project whose migrate command is its own script names its directory, and
// af explain shows what the rehearsal will do with it. This repository is the
// case: numbered SQL under web/packages/db/migrations, applied by a script,
// and the rehearsal answered INCONCLUSIVE with "no migration tool was
// recognised" while policy.migration_lock declared thresholds for those files.
func TestDatabaseMigrations_DeclaredAndExplained(t *testing.T) {
	t.Parallel()
	m := mustParse(t, `
version: 1
name: shop
services:
  - name: api
    port: 8080
    migrate: node bootstrap.mjs
database:
  migrations:
    dir: ./web/packages/db/migrations/
    table: schema_migrations
`)
	require.NotNil(t, m.Database.Migrations)
	require.Equal(t, "web/packages/db/migrations", m.Database.Migrations.Dir, "normalised like every other path")
	require.Equal(t, "sql", m.Database.Migrations.Format, "the one format is the default")

	out := strings.Join(strings.Fields(manifest.Explain(m, 0)), " ")
	require.Contains(t, out, "migrations web/packages/db/migrations, replayed as sql by the rehearsal, "+
		"pending read from schema_migrations")

	// Undeclared, the page says the tool is recognised from the tree and
	// names the key a project with its own runner should set.
	plain := strings.Join(strings.Fields(manifest.Explain(mustParse(t, minimal), 0)), " ")
	require.Contains(t, plain, "database.migrations.dir")
}

func TestDatabaseMigrations_Validated(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, block, path, want string
	}{
		{"no dir", "    format: sql\n", "database.migrations.dir", "names no directory"},
		{"escapes the repository", "    dir: ../elsewhere/migrations\n", "database.migrations.dir", "not a directory inside the repository"},
		{"the root itself", "    dir: .\n", "database.migrations.dir", "not a directory inside the repository"},
		{"unknown format", "    dir: db/migrations\n    format: python\n", "database.migrations.format", "not one the rehearsal can read"},
		{"a ledger that is not a name", "    dir: db/migrations\n    table: \"schema_migrations; DROP TABLE users\"\n", "database.migrations.table", "not a table name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"+
				"database:\n  migrations:\n"+tc.block)
			ps := problems(t, err)
			found := false
			for _, p := range ps {
				if p.Path == tc.path && strings.Contains(p.Message, tc.want) {
					found = true
				}
			}
			require.True(t, found, "want %s saying %q, got:\n%s", tc.path, tc.want, messages(ps))
		})
	}

	// A typo of the key gets a suggestion, which is what the known keys list
	// is for.
	_, err := parse(t, "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"+
		"database:\n  migration:\n    dir: db/migrations\n")
	require.Contains(t, messages(problems(t, err)), "migrations")
}

func TestServiceArgs(t *testing.T) {
	body := minimal + "    args: [serve, 'a b', '$PORT', '']\n"
	m := mustParse(t, body)
	require.Equal(t, []string{"serve", "a b", "$PORT", ""}, m.Services[0].Args)
	require.Contains(t, manifest.Explain(m, 100), `args ["serve" "a b" "$PORT" ""]`)
	_, err := parse(t, body+"    command: start\n")
	require.ErrorContains(t, err, "Use either args or command")
	cron := mustParse(t, "version: 1\nname: shop\nservices:\n  - name: clean\n    kind: cron\n    schedule: '0 0 * * *'\n    args: [clean]\n")
	require.False(t, cron.Services[0].IsHTTPCron())
}

func TestOptionalServiceRules(t *testing.T) {
	const side = "  - name: helper\n    kind: worker\n    command: run\n    optional: true\n"
	m := mustParse(t, minimal+side)
	require.False(t, m.Services[0].Optional)
	require.True(t, m.Services[1].Optional)
	require.Contains(t, manifest.Explain(m, 90), "optional: keep going")
	_, err := parse(t, minimal+"    optional: true\n")
	require.Contains(t, messages(problems(t, err)), `main web service "web"`)
	_, err = parse(t, minimal+"    depends_on: [helper]\n"+side)
	require.Contains(t, messages(problems(t, err)), `"web" needs "helper"`)
}

func TestServiceWithoutDatabase(t *testing.T) {
	require.True(t, (&schema.Manifest{}).HasPostgres())
	for _, block := range []string{"", "database: {}\n", "database: {provider: none}\n"} {
		m := mustParse(t, minimal+block)
		postgres := !strings.Contains(block, "none")
		require.Equal(t, postgres, m.HasPostgres(), block)
		require.Equal(t, postgres, strings.Contains(manifest.Summary(m), "docker database"))
		require.Equal(t, !postgres, strings.Contains(manifest.Explain(m, 0), "No Postgres copy."))
		if postgres {
			require.Equal(t, schema.DBDocker, m.Database.Provider)
			require.Len(t, m.Datastores, 1)
			require.Equal(t, schema.PrimaryDatastore, m.Datastores[0].Name)
		} else {
			require.Equal(t, &schema.Database{Provider: schema.DBNone}, m.Database)
			require.Empty(t, m.Datastores)
		}
	}
}

func TestNoPostgresConflicts(t *testing.T) {
	const none = "database:\n  provider: none\n"
	for _, c := range []struct{ field, body string }{
		{"services[0].create_if_empty", minimal + "    create_if_empty: bin/create\n    migrate: bin/migrate\n" + none},
		{"database.seed", minimal + none + "  seed: bin/seed\n"},
		{"database.source_url_env", minimal + none + "  source_url_env: SOURCE_URL\n"},
		{"invariants", minimal + none + "invariants:\n  - {name: paid, sql: 'SELECT id FROM orders'}\n"},
		{"datastores[0].name", minimal + none + "datastores:\n  - {name: primary, engine: postgres, stance: golden}\n"},
		{"datastores[0].from", withStore + "    provider: external\n    stance: derived\n    from: primary\n    rebuild: {service: web, command: bin/reindex}\n" + none},
	} {
		t.Run(c.field, func(t *testing.T) {
			ps := problems(t, mustFail(t, c.body))
			require.Len(t, ps, 1)
			require.Equal(t, c.field, ps[0].Path)
			require.Contains(t, ps[0].Message, "database.provider is none")
			require.Empty(t, ps[0].Hint)
		})
	}
	m := mustParse(t, withStore+"    stance: golden\n"+none)
	require.Len(t, m.Datastores, 1)
	require.Equal(t, "events", m.Datastores[0].Name)
}

func TestWorkflowControl(t *testing.T) {
	const menu = `
terminal_workflows:
  - name: reader-open
    description: Open the book and check the chapter list.
    command: ./reader
    control: Open
    expect: ['"Chapter list"']
`
	m := mustParse(t, minimal+menu)
	require.Len(t, m.TerminalWorkflows, 1)
	require.Equal(t, "Open", m.TerminalWorkflows[0].Control)
	require.NotNil(t, m.TerminalWorkflows[0].Screen)
	options := "    alternative_controls: [Pickup, Delivery]\n"
	choices := mustParse(t, minimal+menu+options)
	require.Equal(t, []string{"Pickup", "Delivery"}, choices.TerminalWorkflows[0].AlternativeControls)
	require.Contains(t, manifest.Explain(choices, 80), "try 3 choices separately")
	for _, invalid := range []string{strings.Replace(menu, "    control: Open\n", "", 1) + options, menu + "    follow_controls: [More]\n" + options, menu + strings.Replace(options, "Pickup", "Open", 1), menu + strings.Replace(options, "Pickup", "Delivery", 1), menu + strings.Replace(options, "Pickup", "' '", 1)} {
		_, err := parse(t, minimal+invalid)
		require.ErrorContains(t, err, "alternative_controls")
	}
	nested := "    nested_controls: {Delivery: [Standard, Express]}\n"
	paths := mustParse(t, minimal+menu+options+nested)
	require.Contains(t, manifest.Explain(paths, 80), "try 4 approved paths separately")
	for _, invalid := range []string{strings.Replace(nested, "Delivery", "Missing", 1), strings.Replace(nested, "Express", "Standard", 1), nested + "    follow_controls: [More]\n", strings.Replace(nested, "Standard, Express", "a,b,c,d,e,f,g", 1), strings.Replace(nested, ", Express", "", 1), strings.Replace(nested, "Express]", "Express], Pickup: [Standard, Express]", 1), "    nested_controls: {}\n"} {
		_, err := parse(t, minimal+menu+options+invalid)
		require.ErrorContains(t, err, "nested_controls")
	}
	follow := menu + "    follow_controls: [Index, Contents]\n"
	journey := mustParse(t, minimal+follow)
	require.Equal(t, []string{"Index", "Contents"}, journey.TerminalWorkflows[0].FollowControls)
	require.Contains(t, manifest.Explain(journey, 80), "allow 2 later labels")
	for _, invalid := range []string{strings.Replace(follow, "    control: Open\n", "", 1), strings.Replace(follow, "Index", "Open", 1), strings.Replace(follow, "Index", "Contents", 1)} {
		_, err := parse(t, minimal+invalid)
		require.ErrorContains(t, err, "follow_controls")
	}
	require.Equal(t, []string{`"Chapter list"`}, m.TerminalWorkflows[0].Expect)
	require.Contains(t, manifest.Explain(m, 80), "discover menu choice")
	_, err := parse(t, minimal+menu+"    input: [a]\n")
	require.ErrorContains(t, err, "control")
	_, err = parse(t, minimal+menu+`
platform_goals:
  - name: obsolete
    surface: terminal
    command: ./reader
    control: Open
    expect: ['"Chapter list"']
`)
	for _, guidance := range []string{"platform_goals", "control in workflows", "terminal_workflows", "add expect", "save fresh decisions"} {
		require.ErrorContains(t, err, guidance)
	}
}

func TestWebAlternativeControlsRequireExplicitOptIn(t *testing.T) {
	const task = minimal + `
personas:
  - name: visitor
workflows:
  - name: fulfillment
    description: Check that the order is accepted.
    control: Pickup
    alternative_controls: [Delivery]
    expect: ['"Order accepted"']
`
	m := mustParse(t, task)
	require.Equal(t, []string{"Delivery"}, m.Workflows[0].AlternativeControls)
	for _, remove := range []string{"    control: Pickup", "    alternative_controls: [Delivery]", `    expect: ['"Order accepted"']`} {
		_, err := parse(t, strings.Replace(task, remove, "", 1))
		require.ErrorContains(t, err, "control")
	}
	_, err := parse(t, strings.Replace(task, "Delivery", "Pickup", 1))
	require.ErrorContains(t, err, "alternative_controls")
}
