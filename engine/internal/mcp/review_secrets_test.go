package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/modelcall/modelcalltest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The secrets that the manifest names are known before the model is asked. One that
// nobody has set stops nothing.
func TestReviewChange_TheModelNeverGetsASecretThatTheManifestNames(t *testing.T) {
	t.Parallel()
	const key, named, scoped = "tulip-field-seventeen", "marigold-orchard-plum", "rosebud-meadow-eleven"
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = string(raw)
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"[]"}]}`)
	}))
	t.Cleanup(srv.Close)

	root := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	write := func(text string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "pay.go"), []byte(text), 0o600))
		git("add", ".")
		git("commit", "-qm", "x")
	}
	git("init", "-q", "-b", "main")
	write("package app\n")
	git("checkout", "-qb", "change")
	// The change package says that this is a script, whatever its name.
	require.NoError(t, os.WriteFile(filepath.Join(root, ".env.start"), []byte("#!/bin/sh\nrun tulip\n"), 0o600))
	write("package app\n\nvar a, b, c = \"" + key + "\", \"" + named + "\", \"" + scoped + "\"\n")

	f := &orchestratorFactory{
		project: &Project{ID: "p", Root: root, Gate: report.Configure(nil), Manifest: &schema.Manifest{
			Name: "shop", Services: []schema.Service{{Name: "web", Env: []schema.EnvVar{
				{Name: "ORDERS"}, {Name: "NOBODY_SET_THIS"}, {Name: "LEDGER", From: "SHOP_LEDGER"},
			}}},
		}},
		cfg: Config{Log: io.Discard, Clock: clock.New(), RefuseFork: noFork, Getenv: func(k string) string {
			return map[string]string{
				"ANTHROPIC_API_KEY": key, "ANTHROPIC_BASE_URL": srv.URL, "ORDERS": named, "SHOP_LEDGER": scoped, "AF_SECRET_PASSPHRASE": "made up",
			}[k]
		}},
	}
	res, meta, err := f.reviewChange(context.Background(), "")
	require.NoError(t, err)
	require.True(t, meta.HadKey)
	require.Contains(t, got, "var a, b, c = ", "the control: the file was sent")
	require.Contains(t, got, "run tulip")
	for _, secret := range []string{key, named, scoped} {
		require.NotContains(t, got, secret)
	}
	require.NotContains(t, strings.Join(res.Notes, "\n"), "looked up", "what nobody set is ordinary")

	// A store that cannot be opened could hold the value, and that is said.
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".antifailure"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".antifailure", "secrets.enc"), []byte("no store"), 0o600))
	res, meta, err = f.reviewChange(context.Background(), "")
	require.NoError(t, err)
	const unknown = "the value of NOBODY_SET_THIS could not be looked up, so it was not known when secrets were hidden from the code reviewer's model"
	require.Contains(t, res.Notes, unknown)
	require.False(t, report.HoldsBack(unknown))
	require.True(t, meta.Held, "the change wrote a line in which secrets were hidden")
	require.Contains(t, res.Notes, "these lines of the change could not be reviewed, because a value that can be a secret was hidden in them: pay.go:3")
}

// A password that stands in a file which nobody reviews is hidden in the ones that somebody
// does, or the answer says that the change is held. This is the way of the tool.
func TestReviewChange_ASecretOfAFileThatIsNotReviewedIsHidden(t *testing.T) {
	t.Parallel()
	modelcalltest.MovedSecrets(t, func(t *testing.T, root string) (string, bool) {
		var got struct {
			Messages []struct{ Content string }
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"[]"}]}`)
		}))
		defer srv.Close()
		f := &orchestratorFactory{
			project: &Project{ID: "p", Root: root, Gate: report.Configure(nil), Manifest: &schema.Manifest{Name: "shop"}},
			cfg: Config{Log: io.Discard, Clock: clock.New(), RefuseFork: noFork, Getenv: func(k string) string {
				return map[string]string{"ANTHROPIC_API_KEY": "tulip-field-seventeen", "ANTHROPIC_BASE_URL": srv.URL, "AF_SECRET_PASSPHRASE": "made up"}[k]
			}},
		}
		res, meta, err := f.reviewChange(context.Background(), "")
		require.NoError(t, err)
		require.Len(t, got.Messages, 1)
		return got.Messages[0].Content, meta.Held || slices.ContainsFunc(res.Notes, report.HoldsBack)
	})
}

// The reviewer reads several files at the same time, and the reader of the tool answers each
// call with its own file.
func TestReviewChange_ItsReaderCanBeCalledSideBySide(t *testing.T) {
	t.Parallel()
	modelcalltest.ReadSideBySide(t, func(t *testing.T, root string) modelcalltest.Reader {
		o, err := env.New(env.Options{Root: root, Branch: "change", Clock: clock.New(), Manifest: &schema.Manifest{Name: "shop"}})
		require.NoError(t, err)
		return newMCPReviewReader(t.Context(), o, env.ChangeOptions{Base: "main"})
	})
}
