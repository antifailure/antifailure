// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package main_test

// The required masking rule, asked by the binary a customer runs, of columns
// read from a real Postgres.
//
// The package test beside the rule hands it two lists. Here nothing is handed
// over: the seed creates the tables, the engine reads the catalogue and assigns
// the masking rules to it, and the registered hook decides whether a golden is
// published. The case is the one no test noticed: several columns match the
// required pattern and only the last of them is left readable, so a check that
// asked about the first one alone would publish the golden.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// maskingSeedEnv makes this test binary create the tables instead of testing.
//
// The manifest's seed is a shell command, and a command that called psql would
// need a client installed on every machine that runs this suite. The test
// binary is already there and already has a driver.
const maskingSeedEnv = "AF_TEST_SEED_MASKING_POLICY"

// maskingSeedDone is printed by the seed once the tables exist.
const maskingSeedDone = "the masking policy tables were created"

const maskingTables = `
	CREATE TABLE accounts (id int PRIMARY KEY, email text NOT NULL);
	CREATE TABLE contacts (id int PRIMARY KEY, email text NOT NULL);
	CREATE TABLE users    (id int PRIMARY KEY, email text NOT NULL);
	INSERT INTO accounts VALUES (1, 'ada@example.com');
	INSERT INTO contacts VALUES (1, 'grace@example.com');
	INSERT INTO users    VALUES (1, 'joan@example.com');`

// TestSeedForTheMaskingPolicy is the seed command and proves nothing when it
// runs as a test.
func TestSeedForTheMaskingPolicy(t *testing.T) {
	if os.Getenv(maskingSeedEnv) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(ctx, maskingTables)
	require.NoError(t, err)
	fmt.Println(maskingSeedDone)
}

// policyServer returns the Postgres the goldens are made on, and its major
// version. With none it skips, unless one was said to be there.
func policyServer(t *testing.T) (string, int) {
	t.Helper()
	dsn := os.Getenv("AF_TEST_DATABASE_URL")
	required := dsn != "" || os.Getenv("AF_REQUIRE_DATABASE") == "1"
	if dsn == "" {
		dsn = "postgres://postgres:test@127.0.0.1:15432/antifailure"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		if required {
			t.Fatalf("a database was required and none could be reached: %v", err)
		}
		t.Skipf("no Postgres to make a golden on: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var version int
	require.NoError(t, conn.QueryRow(ctx,
		"SELECT current_setting('server_version_num')::int / 10000").Scan(&version))
	return dsn, version
}

// policyProject is a repository whose golden is filled by the seed above.
type policyProject struct {
	root string
	env  []string
}

func newPolicyProject(t *testing.T, name, dsn string, version int, rules string) *policyProject {
	t.Helper()
	root := t.TempDir()
	manifest := fmt.Sprintf(`version: 1
name: %s
services:
  - name: api
    kind: web
    path: .
    port: 3000
    health_path: /health
database:
  provider: pgurl
  version: %d
  api_key_env: AF_TEST_POLICY_SERVER
  seed: '"$AF_TEST_POLICY_BINARY" -test.run "^TestSeedForTheMaskingPolicy$"'
  masking_rules: masking.yaml
`, name, version)
	require.NoError(t, os.WriteFile(filepath.Join(root, "antifailure.yaml"), []byte(manifest), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "masking.yaml"), []byte(rules), 0o600))

	self, err := os.Executable()
	require.NoError(t, err)
	env := append(os.Environ(),
		"GOWORK=off",
		maskingSeedEnv+"=1",
		"AF_TEST_POLICY_BINARY="+self,
		"AF_TEST_POLICY_SERVER="+dsn,
		"AF_MASKING_KEY=a-project-key-long-enough-to-be-accepted",
		"AF_ORG_POLICY_FILE="+policyFile(t, "required_masked_columns: ['*.email']\n"),
	)
	for k, v := range mintLicence(t, "policy_enforcement") {
		env = append(env, k+"="+v)
	}
	p := &policyProject{root: root, env: env}
	t.Cleanup(func() { p.dropGoldens(t, dsn) })
	return p
}

// af runs the binary in the project and returns its two streams.
func (p *policyProject) af(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, enterpriseBinary(t), append([]string{"-C", p.root}, args...)...)
	cmd.Env = p.env
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

// goldens lists the versions this project has published.
func (p *policyProject) goldens(t *testing.T) []string {
	t.Helper()
	out, errOut, err := p.af(t, "golden", "list", "-o", "json")
	require.NoError(t, err, errOut)
	var listed []struct {
		Version string `json:"version"`
		Mine    bool   `json:"mine"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &listed), out)
	var mine []string
	for _, g := range listed {
		if g.Mine {
			mine = append(mine, g.Version)
		}
	}
	return mine
}

// dropGoldens removes what this project published, so the server is left as it
// was found.
func (p *policyProject) dropGoldens(t *testing.T, dsn string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	for _, version := range p.goldens(t) {
		name := pgx.Identifier{"af_g_" + version}.Sanitize()
		_, err := conn.Exec(ctx, "ALTER DATABASE "+name+" IS_TEMPLATE false")
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		require.NoError(t, err)
	}
}

func TestAGoldenIsNotPublishedWhenOnlyALaterRequiredColumnIsUnmasked(t *testing.T) {
	t.Parallel()
	dsn, version := policyServer(t)

	for _, tc := range []struct {
		name string
		// preserved are the tables whose email a rule leaves as production had
		// it. Every other email column is masked by the built in rules.
		preserved []string
	}{
		{"none", nil},
		{"the-last", []string{"users"}},
		{"all-but-the-first", []string{"contacts", "users"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rules := "rules: []\n"
			if len(tc.preserved) > 0 {
				rules = "rules:\n"
				for _, table := range tc.preserved {
					rules += fmt.Sprintf(
						"  - {table: %s, column: email, transform: preserve, why: a test}\n", table)
				}
			}
			// The process identifier, so that two runs on one server do not
			// read each other's goldens as their own.
			p := newPolicyProject(t, fmt.Sprintf("policy-%s-%d", tc.name, os.Getpid()), dsn, version, rules)

			out, errOut, err := p.af(t, "golden", "refresh")
			// On one line, because a refusal is wrapped to the terminal's width.
			text := strings.Join(strings.Fields(out+errOut), " ")
			require.Contains(t, text, maskingSeedDone,
				"the seed never made the tables, so nothing was asked about them")

			if len(tc.preserved) == 0 {
				require.NoError(t, err, "a golden with every email column masked was refused:\n%s", text)
				require.Len(t, p.goldens(t), 1)
				return
			}
			require.Error(t, err, "a golden was published with the email of %v as production had it:\n%s",
				tc.preserved, text)
			require.Contains(t, text, "organization policy required masking refuses")
			for _, table := range tc.preserved {
				require.Contains(t, text, "public."+table+".email")
			}
			require.NotContains(t, text, "public.accounts.email", "a masked column was named as unmasked")
			require.Empty(t, p.goldens(t), "the refused golden was published anyway")
		})
	}
}
