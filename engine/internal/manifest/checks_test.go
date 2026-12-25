package manifest_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// checksManifest is a manifest with one valid check, and each table case
// replaces the check block with the one it means to break. Keeping the rest of
// the document fixed means a refusal is about the check and not about a
// manifest that was refused for something else.
func checksManifest(checks string) string {
	return "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"checks:\n" + checks
}

const validCheck = `  - name: unit
    description: the unit suite passes on the change
    command: go
    args: [test, ./...]
`

func TestChecks_AValidCheckParsesAndNormalizes(t *testing.T) {
	t.Parallel()
	m := mustParse(t, checksManifest(validCheck))
	require.Len(t, m.Checks, 1)
	c := m.Checks[0]
	require.Equal(t, "unit", c.Name)
	require.Equal(t, "go", c.Command)
	require.Equal(t, []string{"test", "./..."}, c.Args)
	require.Equal(t, schema.DefaultCheckTimeout, c.EffectiveTimeout(),
		"a check that names no timeout runs under the default")
	require.Equal(t, 0, c.ExpectExit, "zero is the status a passing check exits with unless told otherwise")
}

// Each row is one rule. The expected path is where the refusal must land, not
// merely somewhere, because a refusal for the wrong field is not evidence that
// this rule is enforced.
func TestChecks_EachRuleRefusesItsOwnField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		checks  string
		path    string
		message string
	}{
		{
			name: "two checks share a name",
			checks: validCheck + `  - name: unit
    description: a second suite with the same name
    command: go
`,
			path: "checks[1].name", message: "Two checks are both named",
		},
		{
			name: "a check takes a workflow's name",
			checks: `  - name: sign-in
    description: the unit suite passes on the change
    command: go
` + "terminal_workflows:\n  - name: sign-in\n    description: type the sign in command\n    command: cat\n    expect: [ok]\n",
			path: "checks[0].name", message: "has the same name as a workflow",
		},
		{
			name: "a command line instead of a program",
			checks: `  - name: lint
    description: the linter passes on the change
    command: go test
`,
			path: "checks[0].command", message: "is a command line, not a program",
		},
		{
			name: "a pipe in the command",
			checks: `  - name: lint
    description: the linter passes on the change
    command: "go|cat"
`,
			path: "checks[0].command", message: "is a command line, not a program",
		},
		{
			name: "a working directory above the repository",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    cwd: ../elsewhere
`,
			path: "checks[0].cwd", message: "is outside the repository",
		},
		{
			name: "an absolute working directory",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    cwd: /usr/src/app
`,
			path: "checks[0].cwd", message: "is outside the repository",
		},
		{
			name: "a service the manifest does not declare",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    service: worker
`,
			path: "checks[0].service", message: "does not declare",
		},
		{
			name: "a timeout that is not a duration",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    timeout: soon
`,
			path: "checks[0].timeout", message: "is not a duration",
		},
		{
			name: "a timeout longer than two hours",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    timeout: 3h
`,
			path: "checks[0].timeout", message: "at most two hours",
		},
		{
			name: "an input above the repository",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    inputs: ["/etc/*.conf"]
`,
			path: "checks[0].inputs[0]", message: "is not inside the repository",
		},
		{
			name: "an input that climbs out with a parent segment",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    inputs: ["../shared/*.go"]
`,
			path: "checks[0].inputs[0]", message: "is not inside the repository",
		},
		{
			name: "an input that is not a glob",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    inputs: ["src/[unclosed"]
`,
			path: "checks[0].inputs[0]", message: "is not a valid glob",
		},
		{
			name: "an empty argument",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    args: [""]
`,
			path: "checks[0].args[0]", message: "",
		},
		{
			name: "an expected exit status above 255",
			checks: `  - name: unit
    description: the unit suite passes on the change
    command: go
    expect_exit: 300
`,
			path: "checks[0].expect_exit", message: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, checksManifest(c.checks))
			ps := problems(t, err)
			require.True(t, hasProblem(ps, c.path, c.message),
				"expected a refusal at %s containing %q, got:\n%s", c.path, c.message, messages(ps))
		})
	}
}

// A service that is a cron has no container to run a check in, and naming one
// is refused with the reason rather than started as a host command.
func TestChecks_ACronServiceCannotRunACheck(t *testing.T) {
	t.Parallel()
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"  - name: nightly\n    kind: cron\n    schedule: \"0 3 * * *\"\n    health_path: /api/nightly\n" +
		"checks:\n  - name: unit\n    description: the unit suite passes on the change\n    command: go\n    service: nightly\n"
	_, err := parse(t, body)
	ps := problems(t, err)
	require.True(t, hasProblem(ps, "checks[0].service", "is a cron"), messages(ps))
}

// A web service is a container that can run a check, and naming one is accepted.
func TestChecks_AWebServiceCanRunACheck(t *testing.T) {
	t.Parallel()
	m := mustParse(t, checksManifest(`  - name: unit
    description: the unit suite passes on the change
    command: go
    service: web
`))
	require.Equal(t, "web", m.Checks[0].Service)
}

func TestChecks_TheNameSpaceIsSharedWithWorkflows(t *testing.T) {
	t.Parallel()
	// The terminal workflow is the cheapest one a manifest can declare, and a
	// check with its name must be refused whichever of the two was written
	// first.
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"terminal_workflows:\n  - name: unit\n    description: type the sign in command\n    command: cat\n    expect: [ok]\n" +
		"checks:\n" + validCheck
	_, err := parse(t, body)
	ps := problems(t, err)
	require.True(t, hasProblem(ps, "checks[0].name", "same name as a workflow"), messages(ps))
}

func TestChecks_TheListIsCapped(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := 0; i <= 200; i++ {
		fmt.Fprintf(&b, "  - name: check-%d\n    description: the suite number %d passes\n    command: go\n", i, i)
	}
	_, err := parse(t, checksManifest(b.String()))
	ps := problems(t, err)
	require.True(t, hasProblemUnder(ps, "checks"), "201 checks must be refused: %s", messages(ps))
}

func TestPolicy_CheckFailedDefaultsToFail(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal)
	require.Equal(t, schema.PolicyFail, m.Policy.CheckFailed,
		"a declared check that fails stops the merge unless the project says otherwise")
}

func TestPolicy_CheckFailedCanBeSetToWarnAndIgnore(t *testing.T) {
	t.Parallel()
	for _, level := range []schema.PolicyLevel{schema.PolicyWarn, schema.PolicyIgnore} {
		body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
			"policy:\n  check_failed: " + string(level) + "\n"
		m := mustParse(t, body)
		require.Equal(t, level, m.Policy.CheckFailed)
	}
}

func TestPolicy_CheckFailedRefusesANonLevel(t *testing.T) {
	t.Parallel()
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"policy:\n  check_failed: block\n"
	_, err := parse(t, body)
	ps := problems(t, err)
	require.True(t, hasProblemUnder(ps, "policy.check_failed"), messages(ps))
}

// policy.unevaluated is the fail-open gap closed: an invariant nobody could
// evaluate, or a check that never ran. It defaults to fail, takes all three
// levels, and refuses any other word at the line the way every policy key does.
func TestPolicy_UnevaluatedDefaultsToFail(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal)
	require.Equal(t, schema.PolicyFail, m.Policy.Unevaluated,
		"a gap in the run fails the change unless the project says otherwise")
}

func TestPolicy_UnevaluatedAcceptsEachLevel(t *testing.T) {
	t.Parallel()
	for _, level := range []schema.PolicyLevel{schema.PolicyFail, schema.PolicyWarn, schema.PolicyIgnore} {
		body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
			"policy:\n  unevaluated: " + string(level) + "\n"
		m := mustParse(t, body)
		require.Equal(t, level, m.Policy.Unevaluated, "policy.unevaluated: %s", level)
	}
}

func TestPolicy_UnevaluatedRefusesANonLevel(t *testing.T) {
	t.Parallel()
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"policy:\n  unevaluated: block\n"
	_, err := parse(t, body)
	ps := problems(t, err)
	require.True(t, hasProblemUnder(ps, "policy.unevaluated"), messages(ps))
}

func TestPolicy_UnevaluatedIsListedByExplain(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal)
	out := manifest.Explain(m, 100)
	require.Contains(t, out, "unevaluated", "the policy listing names the key that fails an unevaluated gap")
}

// The keys this change adds are in the known list, so a typo gets the
// suggestion every other key gets instead of an unknown-key message with none.
func TestChecks_ATypoOfANewKeyIsSuggested(t *testing.T) {
	t.Parallel()
	_, err := parse(t, checksManifest(`  - name: unit
    description: the unit suite passes on the change
    command: go
    expect_exits: 0
`))
	ps := problems(t, err)
	require.True(t, hasProblemMessage(ps, "expect_exit"),
		"expect_exits must be pointed at expect_exit: %s", messages(ps))
}

func TestChecks_ExplainListsEveryCheck(t *testing.T) {
	t.Parallel()
	m := mustParse(t, checksManifest(validCheck+`  - name: lint
    description: the linter passes on the change
    command: npm
    args: [run, lint]
    service: web
    timeout: 90s
`))
	out := manifest.Explain(m, 100)
	require.Contains(t, out, "Checks\n")
	require.Contains(t, out, "unit")
	require.Contains(t, out, "go test ./...")
	require.Contains(t, out, "on the host")
	require.Contains(t, out, "lint")
	require.Contains(t, out, "npm run lint")
	require.Contains(t, out, "in service web")
	require.Contains(t, out, "up to 1m30s")
	require.Contains(t, out, "check_failed", "the policy listing names the key that fails a check")
}

// A manifest with checks round trips through YAML without losing a field. A
// lossy round trip would mean the report and the explain output disagree about
// what the manifest says.
func TestChecks_YAMLRoundTripIsLossless(t *testing.T) {
	t.Parallel()
	m := mustParse(t, checksManifest(`  - name: unit
    description: the unit suite passes on the change
    command: go
    args: [test, ./...]
    cwd: backend
    service: web
    timeout: 5m
    expect_exit: 3
    beside: true
    inputs: ["**/*.go", "go.mod"]
`))
	raw, err := yaml.Marshal(m)
	require.NoError(t, err)
	var again schema.Manifest
	require.NoError(t, yaml.Unmarshal(raw, &again))
	require.Equal(t, m.Checks, again.Checks)
	require.Equal(t, 3, again.Checks[0].ExpectExit)
	require.True(t, again.Checks[0].Beside)
	require.Equal(t, []string{"**/*.go", "go.mod"}, again.Checks[0].Inputs)
}

// hasProblem reports whether a problem sits at the path and says the words.
func hasProblem(ps []manifest.Problem, path, words string) bool {
	for _, p := range ps {
		if p.Path == path && strings.Contains(p.Message, words) {
			return true
		}
	}
	return false
}

// hasProblemUnder reports whether any problem sits at or below a path, for the
// rules the schema states, whose message is the schema's rather than ours.
func hasProblemUnder(ps []manifest.Problem, path string) bool {
	for _, p := range ps {
		if p.Path == path || strings.HasPrefix(p.Path, path+".") || strings.HasPrefix(p.Path, path+"[") {
			return true
		}
	}
	return false
}

// hasProblemMessage reports whether any problem's message or hint names a word.
func hasProblemMessage(ps []manifest.Problem, words string) bool {
	for _, p := range ps {
		if strings.Contains(p.Message, words) || strings.Contains(p.Hint, words) {
			return true
		}
	}
	return false
}
