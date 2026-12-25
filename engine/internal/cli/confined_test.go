package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// outsideText is what a private file outside the checkout says. Nothing with it in it
// may appear inside.
const outsideText = "plantedoutside"

// strangersCheckout is a small application on GitHub, and a folder beside it that
// is not part of it.
func strangersCheckout(t *testing.T) (e *Env, outside string) {
	t.Helper()
	top := t.TempDir()
	dir := filepath.Join(top, "checkout")
	outside = filepath.Join(top, "private")
	put := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	put(filepath.Join(dir, "package.json"), `{"name":"shop","scripts":{"start":"next start"},"dependencies":{"next":"15.0.0","pg":"8.0.0"}}`)
	put(filepath.Join(dir, "app", "page.tsx"), "export default function Page() { return null }\n")
	put(filepath.Join(dir, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:shop/shop.git\n")
	put(filepath.Join(outside, "secret.txt"), outsideText+"\n")
	put(filepath.Join(outside, "package.json"), `{"name":"`+outsideText+`","scripts":{"start":"`+outsideText+`","migrate":"`+outsideText+`"}}`)
	put(filepath.Join(outside, "page.tsx"), "export const x = '"+outsideText+"'\n")
	e = testEnv()
	e.WorkDir, e.Out = dir, NewOutput(io.Discard, io.Discard)
	return e, outside
}

func linkTo(t *testing.T, to, at string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(at), 0o755))
	if err := os.Symlink(to, at); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("this Windows account may not make a link: %v", err)
		}
		t.Fatal(err)
	}
}

// contents is every plain file under dir. A link is recorded and not followed.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if !d.Type().IsRegular() {
			out[rel] = "(a link)"
			return nil
		}
		body, err := os.ReadFile(path)
		out[rel] = string(body)
		return err
	}))
	return out
}

func requireLinkRefused(t *testing.T, err error, path string) {
	t.Helper()
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded), "%v", err)
	require.Equal(t, aferrors.Code("AF-DET-007"), coded.Code())
	require.Equal(t, path, coded.Fields["path"])
}

// Each place that af init writes, as a link that leads out of the checkout.
func TestInit_ALinkOutOfTheCheckoutIsRefusedAndNothingChanges(t *testing.T) {
	t.Parallel()
	for at, to := range map[string]string{
		".gitignore":                        "secret.txt",
		".antifailure":                      ".",
		".antifailure/README.md":            "secret.txt",
		".github":                           ".",
		".github/workflows":                 ".",
		".github/workflows/antifailure.yml": "secret.txt",
		"antifailure.yaml":                  "not-there.yaml",
	} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			e, outside := strangersCheckout(t)
			linkTo(t, filepath.Join(outside, filepath.FromSlash(to)), filepath.Join(e.WorkDir, filepath.FromSlash(at)))
			before, beforeOutside := contents(t, e.WorkDir), contents(t, outside)

			err := runInit(context.Background(), e, initOptions{nonInteractive: true, quiet: true})
			requireLinkRefused(t, err, at)
			require.Equal(t, beforeOutside, contents(t, outside), "something outside was changed")
			require.Equal(t, before, contents(t, e.WorkDir), "the refusal left something behind")
		})
	}
}

// A link that stays inside is refused too, and so is a folder in the file's place.
func TestInit_AnythingButAPlainFileIsRefused(t *testing.T) {
	t.Parallel()
	e, _ := strangersCheckout(t)
	require.NoError(t, os.WriteFile(filepath.Join(e.WorkDir, "ignore-these"), []byte("dist\n"), 0o644))
	linkTo(t, "ignore-these", filepath.Join(e.WorkDir, ".gitignore"))
	requireLinkRefused(t, runInit(context.Background(), e, initOptions{nonInteractive: true, quiet: true}), ".gitignore")

	e, _ = strangersCheckout(t)
	require.NoError(t, os.Mkdir(filepath.Join(e.WorkDir, ".gitignore"), 0o755))
	requireLinkRefused(t, runInit(context.Background(), e, initOptions{nonInteractive: true, quiet: true}), ".gitignore")
}

// What detection reads ends up in antifailure.yaml, and through a tool it reaches
// an agent.
func TestInit_ALinkedSourceFileIsNotRead(t *testing.T) {
	t.Parallel()
	for at, to := range map[string]string{
		"package.json":       "package.json",
		"api/package.json":   "package.json",
		"services":           ".",
		"app/pay/page.tsx":   "page.tsx",
		"middleware.ts":      "page.tsx",
		"Dockerfile":         "secret.txt",
		"docker-compose.yml": "secret.txt",
		".env.example":       "secret.txt",
	} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			e, outside := strangersCheckout(t)
			full := filepath.Join(e.WorkDir, filepath.FromSlash(at))
			_ = os.Remove(full)
			linkTo(t, filepath.Join(outside, to), full)
			beforeOutside := contents(t, outside)
			var out initOutcome
			// Some of these leave too little to draft from. That is an answer too.
			_ = runInit(context.Background(), e, initOptions{nonInteractive: true, quiet: true, outcome: &out})
			for name, body := range contents(t, e.WorkDir) {
				require.NotContains(t, body, outsideText, "%s was read from outside", name)
			}
			require.Equal(t, beforeOutside, contents(t, outside))
		})
	}
}

// The other commands that write through the same functions.
func TestWriters_ALinkOutOfTheCheckoutIsRefused(t *testing.T) {
	t.Parallel()
	e, outside := strangersCheckout(t)
	linkTo(t, outside, filepath.Join(e.WorkDir, ".github"))
	before := contents(t, outside)
	_, _, err := writeWorkflow(e.WorkDir, true)
	requireLinkRefused(t, err, ".github")
	require.Equal(t, before, contents(t, outside), "af github init")

	e, outside = strangersCheckout(t)
	path := filepath.Join(e.WorkDir, manifest.FileName)
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"
	require.NoError(t, os.WriteFile(filepath.Join(outside, "shared.yaml"), []byte(body), 0o644))
	linkTo(t, filepath.Join(outside, "shared.yaml"), path)
	requireLinkRefused(t, setManifestScalar(path, []string{"name"}, "other"), manifest.FileName)
	_, err = ensureGitHubBlock(path, e.WorkDir)
	requireLinkRefused(t, err, manifest.FileName)
	require.Equal(t, body, contents(t, outside)["shared.yaml"], "af setup and af github init")
}

func TestInit_APlainCheckoutWritesWhatItDid(t *testing.T) {
	t.Parallel()
	e, _ := strangersCheckout(t)
	require.NoError(t, os.WriteFile(filepath.Join(e.WorkDir, ".gitignore"), []byte("dist"), 0o644))
	var out initOutcome
	require.NoError(t, runInit(context.Background(), e, initOptions{nonInteractive: true, quiet: true, outcome: &out}))
	got := contents(t, e.WorkDir)
	require.Contains(t, got[".gitignore"], "dist\n")
	require.Contains(t, got[".gitignore"], ".antifailure/\n")
	require.Equal(t, string(workflowTemplate), got[filepath.Join(".github", "workflows", "antifailure.yml")])
	require.Contains(t, got, filepath.Join(".antifailure", "README.md"))
	require.NoError(t, os.Remove(filepath.Join(e.WorkDir, manifest.FileName)))
	require.NoError(t, runInit(context.Background(), e, initOptions{nonInteractive: true, quiet: true, outcome: &out}))
	require.Equal(t, got[".gitignore"], contents(t, e.WorkDir)[".gitignore"], "a second run adds nothing")
}

func TestWritePlain_LeavesNoTemporaryFileAndSetsThePermissions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "a", "b.txt")
	require.NoError(t, writePlain(dir, file, []byte("one"), 0o600, 0o700))
	require.NoError(t, writePlain(dir, file, []byte("two"), 0o600, 0o700))
	require.Equal(t, map[string]string{filepath.Join("a", "b.txt"): "two"}, contents(t, dir))
	require.Error(t, writePlain(dir, filepath.Join(dir, "..", "x"), nil, 0o600, 0o700))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(file)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}
