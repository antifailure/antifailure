package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// These two print a document of their own and then end silently, so the document has
// to say why they failed. Neither case gets as far as asking the provider.
func TestGolden_TheDocumentSaysWhyItFailed(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		code aferrors.Code
		says string
	}{
		"refresh, with the flag":   {[]string{"golden", "refresh", "--json"}, aferrors.AFDB016, "SHOP_PRODUCTION_URL"},
		"refresh, with the format": {[]string{"golden", "refresh", "-o", "json"}, aferrors.AFDB016, "SHOP_PRODUCTION_URL"},
		"pull":                     {[]string{"golden", "pull", "-o", "json"}, aferrors.AFDB011, "database.golden.storage"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(`version: 1
name: shop
services:
  - {name: web, kind: web, port: 8000}
database:
  provider: neon
  version: 17
  project: test-project
  api_key_env: NEON_API_KEY
  source_url_env: SHOP_PRODUCTION_URL
`), 0o600))
			var out, errs bytes.Buffer
			code := Execute(t.Context(), append(tc.args, "--branch", "test"), Options{
				Stdout: &out, Stderr: &errs, Clock: clock.New(), WorkDir: dir,
				Getenv: func(k string) string { return map[string]string{"NEON_API_KEY": "test-key"}[k] },
			})
			var doc struct{ Error *ErrorJSON }
			require.NoError(t, json.Unmarshal(out.Bytes(), &doc), out.String()+errs.String())
			require.NotNil(t, doc.Error, out.String())
			require.Equal(t, string(tc.code), doc.Error.Code)
			require.Contains(t, doc.Error.Message+doc.Error.NextStep, tc.says)
			require.NotEmpty(t, doc.Error.NextStep)
			require.Equal(t, code, doc.Error.ExitCode)
		})
	}
}

func TestRefreshJSON(t *testing.T) {
	e := testEnv()
	secret := errors.New("cannot connect to postgres://admin:hunter2secret@db.example.test/shop")
	failed := refreshJSON(e, &env.GoldenResult{}, aferrors.Wrap(secret, aferrors.AFDB011, "detail", secret.Error()))
	require.Equal(t, string(aferrors.AFDB011), failed.Error.Code)
	require.Contains(t, failed.Error.Message, "db.example.test")
	require.NotContains(t, failed.Error.Message, "hunter2secret")
	require.Contains(t, failed.Error.Cause, "db.example.test")
	require.NotContains(t, failed.Error.Cause, "hunter2secret")

	require.Nil(t, refreshJSON(e, &env.GoldenResult{}, nil).Error)

	// Without a scan nothing says that the copy is clean.
	printed, err := json.Marshal(failed)
	require.NoError(t, err)
	require.NotContains(t, string(printed), "verification")
	require.NotContains(t, string(printed), "clean")
	// A scan that found nothing, also in an empty database and before a later failure.
	scanned := &env.GoldenResult{Report: verify.Report{FinishedAt: time.Unix(1, 0)}}
	for _, after := range []error{nil, secret} {
		doc := refreshJSON(e, scanned, after)
		require.NotNil(t, doc.Verify)
		require.True(t, doc.Verify.Clean)
		require.Equal(t, after != nil, doc.Error != nil)
	}

	// The scan says itself why it refused a copy.
	found := &env.GoldenResult{Report: verify.Report{Findings: []verify.Finding{{Table: "users", Column: "email"}}}}
	refused := refreshJSON(e, found, verifyFailure(found.Report))
	require.Nil(t, refused.Error)
	require.False(t, refused.Verify.Clean)
}

// A refresh works on production data, and a database quotes a value in its error.
func TestRefreshJSON_InCINoValueOfTheDatabase(t *testing.T) {
	said := errors.New(`load orders: invalid input syntax for type integer: "made-up-value"`)
	res := &env.GoldenResult{PublishError: said.Error()}
	for name, err := range map[string]error{
		"with a code":    aferrors.Wrap(said, aferrors.AFDB011, "detail", said.Error()),
		"without a code": said,
	} {
		for _, ci := range []string{"", "1"} {
			t.Run(name+", CI="+ci, func(t *testing.T) {
				e := testEnv()
				e.Getenv = func(k string) string { return map[string]string{"CI": ci}[k] }
				doc := refreshJSON(e, res, err)
				whole := ErrorDocument(err)
				require.Equal(t, whole.Code, doc.Error.Code)
				require.Equal(t, whole.NextStep, doc.Error.NextStep)
				texts := map[string]string{"message": doc.Error.Message, "publish_error": doc.PublishError}
				if whole.Cause != "" {
					texts["cause"] = doc.Error.Cause
				}
				for field, text := range texts {
					require.Contains(t, text, "load orders: invalid input syntax for", field)
					if ci == "" {
						require.Contains(t, text, "made-up-value", field)
					} else {
						require.Contains(t, text, redact.LeftOut, field)
					}
				}
				if ci != "" {
					printed, err := json.Marshal(doc)
					require.NoError(t, err)
					require.NotContains(t, string(printed), "made-up-value")
				}
			})
		}
	}
}
