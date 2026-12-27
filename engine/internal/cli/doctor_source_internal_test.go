package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestDescribeDatabaseSource(t *testing.T) {
	t.Parallel()
	copies := &schema.Manifest{Database: &schema.Database{SourceURLEnv: "SHOP_DATABASE_URL"}}
	look := func(from string, found bool, err error) func(string) (string, bool, error) {
		return func(name string) (string, bool, error) {
			require.Equal(t, "SHOP_DATABASE_URL", name)
			return from, found, err
		}
	}
	unset := describeDatabaseSource(copies, look("", false, nil))
	require.Equal(t, CheckWarn, unset.Status)
	require.Contains(t, unset.Detail, "SHOP_DATABASE_URL has no value")
	require.Contains(t, unset.Remediation, "af secret set SHOP_DATABASE_URL")

	set := describeDatabaseSource(copies, look("the environment", true, nil))
	require.Equal(t, CheckPass, set.Status)
	require.Contains(t, set.Detail, "the environment")

	broken := describeDatabaseSource(copies, look("", false, errors.New("the keyring is locked")))
	require.Equal(t, CheckWarn, broken.Status)
	require.Contains(t, broken.Detail, "the keyring is locked")

	require.Equal(t, CheckSkip, describeDatabaseSource(&schema.Manifest{}, nil).Status)
	require.Equal(t, CheckSkip, describeDatabaseSource(&schema.Manifest{Database: &schema.Database{}}, nil).Status)
}

// The check has to be in the list, read the project's own manifest, and never
// print what the variable holds.
func TestDoctor_SaysTheDatabaseToCopyHasNoValue(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(
		"version: 1\nname: shop\nservices:\n  - name: web\n    kind: web\n    port: 3000\n    command: npm start\n"+
			"database:\n  provider: docker\n  source_url_env: SHOP_DATABASE_URL\n"), 0o600))
	var listed bool
	for _, check := range doctorChecks {
		env, _ := askEnv("")
		env.WorkDir = dir
		env.Ring = &ringForTest{items: map[string]string{}}
		value := ""
		env.Getenv = func(name string) string {
			if name == "SHOP_DATABASE_URL" {
				return value
			}
			return ""
		}
		if reflect.ValueOf(check).Pointer() == reflect.ValueOf(checkDatabaseSource).Pointer() {
			listed = true
			require.Equal(t, CheckWarn, check(context.Background(), env, nil).Status)
			value = "postgres://reader:not-to-be-printed@db/shop"
			got := check(context.Background(), env, nil)
			require.Equal(t, CheckPass, got.Status)
			require.NotContains(t, got.Detail+got.Remediation, "not-to-be-printed")
		}
	}
	require.True(t, listed, "checkDatabaseSource is not in doctorChecks")
}
