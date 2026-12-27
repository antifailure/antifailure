package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// What a failed command quotes stands in here for what a database would say: the
// name of a masking transform that does not exist is quoted back in the error.
const (
	quotedBack = `reading orders at postgres://admin:hunter2secret@db.example.test/shop, invalid input syntax for type integer: made-up-value`
	neonShop   = `version: 1
name: shop
services:
  - {name: web, kind: web, port: 8000}
database:
  provider: neon
  version: 17
  project: test-project
  api_key_env: NEON_API_KEY
  source_url_env: SHOP_PRODUCTION_URL
  masking_rules: ./masking.yaml
`
)

func TestAFailedCommandIsCleanedBeforeItIsPrinted(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(neonShop), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "masking.yaml"),
		[]byte("rules:\n  - {table: orders, column: total, transform: '"+quotedBack+"'}\n"), 0o600))
	entry := aferrors.Coded(aferrors.AFMSK010)
	for _, format := range []string{"text", "json"} {
		for _, ci := range []string{"", "1"} {
			t.Run(format+", CI="+ci, func(t *testing.T) {
				var out, errs bytes.Buffer
				code := Execute(t.Context(), []string{"golden", "refresh", "--branch", "test", "-v", "-o", format}, Options{
					Stdout: &out, Stderr: &errs, Clock: clock.New(), WorkDir: dir,
					Getenv: func(k string) string { return map[string]string{"NEON_API_KEY": "test-key", "CI": ci}[k] },
				})
				require.Equal(t, int(entry.ExitCode()), code)
				said := out.String() + errs.String()
				if format == "json" {
					var doc ErrorJSON
					require.NoError(t, json.Unmarshal(out.Bytes(), &doc), said)
					require.Equal(t, code, doc.ExitCode)
					require.NotEmpty(t, doc.Cause)
				}
				// The text form breaks its lines at the width of the terminal.
				said = strings.Join(strings.Fields(said), " ")
				require.Contains(t, said, string(aferrors.AFMSK010))
				require.Contains(t, said, "Masking could not run: ")
				require.Contains(t, said, entry.NextStep())
				require.Contains(t, said, "db.example.test/shop, invalid input syntax for")
				require.NotContains(t, said, "hunter2secret")
				if ci == "" {
					require.Contains(t, said, "made-up-value")
					require.NotContains(t, said, redact.LeftOut)
				} else {
					require.NotContains(t, said, "made-up-value")
					require.Contains(t, said, redact.LeftOut)
				}
			})
		}
	}
}

func TestAProgressLineIsCleanedBeforeItIsPrinted(t *testing.T) {
	for _, ci := range []string{"", "1"} {
		t.Run("CI="+ci, func(t *testing.T) {
			var out bytes.Buffer
			e := testEnv()
			e.Out, e.Clock = NewOutput(&out, &out), clock.New()
			e.Getenv = func(k string) string { return map[string]string{"CI": ci}[k] }
			progressEmitter(e, lifecycleOptions{}, e.Redactor)("could not be published: " + quotedBack)
			e.Progress.Close()
			said := out.String()
			require.Contains(t, said, "could not be published: reading orders at")
			require.NotContains(t, said, "hunter2secret")
			require.Equal(t, ci == "", strings.Contains(said, "made-up-value"), said)
		})
	}
}

// What is wrong beside the error is printed with it.
func TestADegradedLineIsCleanedBeforeItIsPrinted(t *testing.T) {
	for _, ci := range []string{"", "1"} {
		t.Run("CI="+ci, func(t *testing.T) {
			var out bytes.Buffer
			e := testEnv()
			e.Out = NewOutput(&out, &out)
			e.Getenv = func(k string) string { return map[string]string{"CI": ci}[k] }
			err := withDegraded(e, []string{quotedBack}, aferrors.Coded(aferrors.AFMSK010, "detail", "x"))
			require.Equal(t, ci == "", strings.Contains(out.String(), "made-up-value"), out.String())
			require.NotContains(t, out.String(), "hunter2secret")
			doc := errorIn(e, err)
			require.Len(t, doc.Degraded, 1)
			require.Equal(t, ci == "", strings.Contains(doc.Degraded[0], "made-up-value"), doc.Degraded[0])
			require.NotContains(t, doc.Degraded[0], "hunter2secret")
			// The document of an app copy that did start has the same lines.
			require.Equal(t, doc.Degraded, degradedOrEmpty(e, []string{quotedBack}))
		})
	}
}

// Our own words are not what a database says, so all of them have to arrive in CI.
func TestAManifestErrorKeepsEveryProblemInCI(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(`version: 1
name: shop
services:
  - {name: web, kind: web, port: 8000}
github:
  mode: sideways
  fork_policy: nevr
runtime:
  ttl: soon
`), 0o600))
	printed := map[string]string{}
	for _, ci := range []string{"", "1"} {
		var out, errs bytes.Buffer
		Execute(t.Context(), []string{"golden", "refresh", "--branch", "test"}, Options{
			Stdout: &out, Stderr: &errs, Clock: clock.New(), WorkDir: dir,
			Getenv: func(k string) string { return map[string]string{"CI": ci}[k] },
		})
		printed[ci] = errs.String()
	}
	for _, words := range []string{`"sideways" is not one of`, `"nevr" is not one of`, `"soon" is not a duration`} {
		require.Contains(t, strings.Join(strings.Fields(printed["1"]), " "), words)
	}
	require.Equal(t, printed[""], printed["1"])
}
