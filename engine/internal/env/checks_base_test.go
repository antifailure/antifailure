package env

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// RunChecks exercises the default manifest order without an observer.
func (o *Orchestrator) RunChecks(ctx context.Context, only []string) ([]check.Result, error) {
	return o.RunPlannedChecks(ctx, only, check.Plan{})
}

// baseWithSecret is the base branch's manifest. It declares FOO_BAR_BAZ as the
// database key. The name matches no credential prefix or suffix, so only the
// base can say it is a secret.
const baseWithSecret = "version: 1\nname: shopfront\nservices:\n  - name: web\n    kind: web\n" +
	"    command: npm start\n    port: 3000\ndatabase:\n  provider: neon\n  version: 17\n" +
	"  project: dawn-river-12345678\n  api_key_env: FOO_BAR_BAZ\n  max_branches: 5\n"

// envCheckManifest is the manifest under review. The pull request has removed
// the database key and lists FOO_BAR_BAZ in a check's env. The check would
// create a marker file if it ran.
func envCheckManifest(marker string) *schema.Manifest {
	return &schema.Manifest{
		Name: "shopfront",
		Checks: []schema.Check{{
			Name:    "uses-base-secret",
			Command: "sh",
			Args:    []string{"-c", "touch " + marker},
			Env:     []string{"FOO_BAR_BAZ"},
		}},
	}
}

func skipWithoutSh(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fixture command is a POSIX shell")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh is not on PATH: %v", err)
	}
}

func getenvOf(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{
		"-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false",
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v: %s", args, out)
}

// baseGitOutput runs git in dir and returns its trimmed standard output.
func baseGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoErrorf(t, err, "git %v", args)
	return strings.TrimSpace(string(out))
}

// baseRepo makes a repository whose only branch is branch. When manifestBody is
// not empty it is committed as the manifest, so the base carries it. A README is
// always committed, so the commit is never empty.
func baseRepo(t *testing.T, branch, manifestBody string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	if manifestBody != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, manifest.FileName), []byte(manifestBody), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("shop\n"), 0o600))
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "base")
	return dir
}

func newBaseOrchestrator(t *testing.T, root string, m *schema.Manifest, vars map[string]string) *Orchestrator {
	t.Helper()
	o, err := New(Options{Root: root, Manifest: m, Redactor: redact.New(), Getenv: getenvOf(vars)})
	require.NoError(t, err)
	return o
}

// A pull request that removes a base secret and lists it in a check's env is
// blocked, and the check never starts.
func TestRunChecks_BaseSecretNameIsBlockedWhenThePullRequestRemovesIt(t *testing.T) {
	skipWithoutSh(t)
	t.Setenv("FOO_BAR_BAZ", "base-secret-value-0002")
	dir := baseRepo(t, "main", baseWithSecret)
	marker := filepath.Join(t.TempDir(), "ran")

	o := newBaseOrchestrator(t, dir, envCheckManifest(marker), map[string]string{"GITHUB_BASE_REF": "main"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, "FOO_BAR_BAZ")

	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "a blocked check must not start")
}

// Outside a pull request the base is still found, through the local main, so the
// same refusal holds for a local run.
func TestRunChecks_BaseSecretNameIsBlockedWithoutAPullRequestWhenTheLocalMainHasIt(t *testing.T) {
	skipWithoutSh(t)
	t.Setenv("FOO_BAR_BAZ", "base-secret-value-0003")
	dir := baseRepo(t, "main", baseWithSecret)
	marker := filepath.Join(t.TempDir(), "ran")

	o := newBaseOrchestrator(t, dir, envCheckManifest(marker), map[string]string{})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, "FOO_BAR_BAZ")

	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "a blocked check must not start")
}

// In a pull request whose base cannot be found, a check that declares env is
// blocked with the fetch-depth reason, and a check that declares no env still runs.
func TestRunChecks_PullRequestWithoutABaseBlocksOnlyChecksThatDeclareEnv(t *testing.T) {
	skipWithoutSh(t)
	// The only branch is trunk, so none of the usual base refs resolve.
	dir := baseRepo(t, "trunk", "")
	envMarker := filepath.Join(t.TempDir(), "env-ran")
	plainMarker := filepath.Join(t.TempDir(), "plain-ran")

	m := envCheckManifest(envMarker)
	m.Checks = append(m.Checks, schema.Check{
		Name: "no-env", Command: "sh", Args: []string{"-c", "touch " + plainMarker},
	})
	o := newBaseOrchestrator(t, dir, m, map[string]string{"GITHUB_BASE_REF": "nope"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 2)

	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, "fetch-depth")
	_, statErr := os.Stat(envMarker)
	require.True(t, os.IsNotExist(statErr), "an env check must not start without a base")

	require.Equal(t, check.VerdictPass, results[1].Verdict, results[1].Detail)
	_, statErr = os.Stat(plainMarker)
	require.NoError(t, statErr, "a check with no env still runs")
}

// A change that adds the manifest has no base manifest to compare with. The
// names are empty, nothing is refused, and the check runs.
func TestRunChecks_ManifestAbsentAtTheBaseRefusesNothing(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "")
	marker := filepath.Join(t.TempDir(), "ran")

	o := newBaseOrchestrator(t, dir, envCheckManifest(marker), map[string]string{"GITHUB_BASE_REF": "main"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictPass, results[0].Verdict, results[0].Detail)
	_, statErr := os.Stat(marker)
	require.NoError(t, statErr, "the check runs when the base has no manifest")
}

// A base manifest that does not parse, in a pull request, blocks the checks that
// declare env with the could-not-be-read reason.
func TestRunChecks_UnparsableBaseManifestInAPullRequestBlocksEnvChecks(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "version: [unclosed\n")
	marker := filepath.Join(t.TempDir(), "ran")

	o := newBaseOrchestrator(t, dir, envCheckManifest(marker), map[string]string{"GITHUB_BASE_REF": "main"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, "could not be read")
	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "an env check must not start on an unreadable base")
}

// A base manifest that the tree lists but git cannot read is a failure, not an
// absence. The blob object is removed from the repository, so git show fails
// while ls-tree still lists the file. In a pull request that blocks the env
// checks with the could-not-be-read reason, and the check does not start.
func TestRunChecks_UnreadableBaseManifestBlobBlocksInAPullRequest(t *testing.T) {
	skipWithoutSh(t)
	t.Setenv("FOO_BAR_BAZ", "base-secret-value-0004")
	dir := baseRepo(t, "main", baseWithSecret)

	blob := baseGitOutput(t, dir, "rev-parse", "main:"+manifest.FileName)
	require.NoError(t, os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])),
		"the base manifest must be a loose object so the test can make it unreadable")

	marker := filepath.Join(t.TempDir(), "ran")
	o := newBaseOrchestrator(t, dir, envCheckManifest(marker), map[string]string{"GITHUB_BASE_REF": "main"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, "could not be read")
	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "an env check must not start when the base cannot be read")
}

// The same for a project in a subfolder, where git has to be asked for the
// folder from the top of the tree.
func TestRunChecks_UnreadableBaseManifestInASubfolderBlocksInAPullRequest(t *testing.T) {
	skipWithoutSh(t)
	t.Setenv("FOO_BAR_BAZ", "base-secret-value-0004")
	dir := baseRepo(t, "main", "")
	root := filepath.Join(dir, "services", "shop")
	require.NoError(t, os.MkdirAll(root, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, manifest.FileName), []byte(baseWithSecret), 0o600))
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "project")
	blob := baseGitOutput(t, dir, "rev-parse", "main:services/shop/"+manifest.FileName)
	require.NoError(t, os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])))

	marker := filepath.Join(t.TempDir(), "ran")
	o := newBaseOrchestrator(t, root, envCheckManifest(marker), map[string]string{"GITHUB_BASE_REF": "main"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, "could not be read")
	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "an env check must not start when the base cannot be read")
}

// A pull request that adds a project in a folder the base branch does not have.
// The base has no manifest there, so there is nothing to compare with.
func TestRunChecks_AProjectInANewFolderRefusesNothing(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "")
	root := filepath.Join(dir, "services", "shop")
	require.NoError(t, os.MkdirAll(root, 0o750))

	marker := filepath.Join(t.TempDir(), "ran")
	o := newBaseOrchestrator(t, root, envCheckManifest(marker), map[string]string{"GITHUB_BASE_REF": "main"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictPass, results[0].Verdict, results[0].Detail)
	_, statErr := os.Stat(marker)
	require.NoError(t, statErr, "the check runs")
}

// A folder of the base branch that git cannot read is no new folder, whichever
// of the folders on the way to the manifest is the unreadable one.
func TestRunChecks_AnUnreadableFolderAtTheBaseBlocksInAPullRequest(t *testing.T) {
	skipWithoutSh(t)
	for _, folder := range []string{"services", "services/shop"} {
		t.Run(folder, func(t *testing.T) {
			dir := baseRepo(t, "main", "")
			root := filepath.Join(dir, "services", "shop")
			require.NoError(t, os.MkdirAll(root, 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(root, manifest.FileName), []byte(baseWithSecret), 0o600))
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-qm", "project")
			tree := baseGitOutput(t, dir, "rev-parse", "main:"+folder)
			require.NoError(t, os.Remove(filepath.Join(dir, ".git", "objects", tree[:2], tree[2:])))

			requireBlocked(t, root, "main", "could not be read")
		})
	}
}

// A link or a submodule at the base holds files that its tree does not list. A
// pull request that puts a real folder there is not one that adds a project.
func TestRunChecks_AFolderThatWasALinkOrASubmoduleBlocksInAPullRequest(t *testing.T) {
	skipWithoutSh(t)
	for name, atBase := range map[string]func(t *testing.T, dir string){
		"a folder on the way is a link": func(t *testing.T, dir string) {
			require.NoError(t, os.Symlink("packages", filepath.Join(dir, "apps")))
			gitIn(t, dir, "add", "-A")
		},
		"the project's folder is a link": func(t *testing.T, dir string) {
			require.NoError(t, os.Mkdir(filepath.Join(dir, "apps"), 0o750))
			require.NoError(t, os.Symlink("../packages/shop", filepath.Join(dir, "apps", "shop")))
			gitIn(t, dir, "add", "-A")
		},
		"a folder on the way is a submodule": func(t *testing.T, dir string) {
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+baseGitOutput(t, dir, "rev-parse", "HEAD")+",apps")
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := baseRepo(t, "main", "")
			real := filepath.Join(dir, "packages", "shop")
			require.NoError(t, os.MkdirAll(real, 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(real, manifest.FileName), []byte(baseWithSecret), 0o600))
			atBase(t, dir)
			gitIn(t, dir, "commit", "-qm", "project")

			require.NoError(t, os.RemoveAll(filepath.Join(dir, "apps")))
			root := filepath.Join(dir, "apps", "shop")
			require.NoError(t, os.MkdirAll(root, 0o750))
			requireBlocked(t, root, "main", "could not be read")
		})
	}
}

// Git reads a leading colon as the start of a pattern, not as part of a name.
func TestRunChecks_AFolderWithAColonIsLookedUpByItsName(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "")
	root := filepath.Join(dir, ":shop")
	require.NoError(t, os.Mkdir(root, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, manifest.FileName), []byte(baseWithSecret), 0o600))
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "project")
	blob := baseGitOutput(t, dir, "rev-parse", "main::shop/"+manifest.FileName)
	require.NoError(t, os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])))
	requireBlocked(t, root, "main", "could not be read")
}

// The pull request goes to a branch other than main. Only that branch can say
// what was a secret, so main is no stand-in for it when it was not fetched.
func TestRunChecks_OnlyThePullRequestsOwnBaseIsComparedWith(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "")
	requireBlocked(t, dir, "release/2", "could not be found")

	require.NoError(t, os.WriteFile(filepath.Join(dir, manifest.FileName), []byte(baseWithSecret), 0o600))
	gitIn(t, dir, "checkout", "-q", "-b", "elsewhere")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "project")
	gitIn(t, dir, "update-ref", "refs/remotes/origin/release/2", "elsewhere")
	requireBlocked(t, dir, "release/2", "FOO_BAR_BAZ")
}

// A manifest that the base does not have can be a project that is new, and it can be
// one that was moved. A name is a secret for it when any manifest of the base says so.
func TestRunChecks_AManifestTheBaseDoesNotHaveIsComparedWithAllOfThem(t *testing.T) {
	skipWithoutSh(t)
	const other = "version: 1\nname: other\n"
	withDockerfile := strings.Replace(baseWithSecret, "    command: npm start\n", "    build:\n      dockerfile: Dockerfile\n", 1)
	for name, tc := range map[string]struct {
		base   map[string]string // the base's manifest in each folder
		change func(t *testing.T, dir string)
		says   string // empty when the check runs
	}{
		"moved": {map[string]string{"apps/shop": baseWithSecret}, func(t *testing.T, dir string) {
			require.NoError(t, os.RemoveAll(filepath.Join(dir, "apps")))
		}, "FOO_BAR_BAZ in env, which apps/shop/antifailure.yaml on the base branch uses as a secret"},
		"copied, and the old one is left":                            {map[string]string{"apps/shop": baseWithSecret}, nil, "apps/shop/antifailure.yaml"},
		"beside one with names of its own":                           {map[string]string{"apps/shop": strings.ReplaceAll(baseWithSecret, "FOO_BAR_BAZ", "SOMETHING_ELSE")}, nil, ""},
		"beside one that does not parse":                             {map[string]string{"apps/broken": "version: [unclosed\n"}, nil, ""},
		"beside one that does not parse and one that has the secret": {map[string]string{"apps/broken": "version: [unclosed\n", "apps/shop": baseWithSecret}, nil, "apps/shop/antifailure.yaml"},
		"in a folder with a name that git quotes":                    {map[string]string{"apps/caf\u00e9": baseWithSecret}, nil, "apps/caf\u00e9/antifailure.yaml"},
		"copied, and the Dockerfile of the old one is left":          {map[string]string{"apps/shop": withDockerfile}, nil, "apps/shop/antifailure.yaml"},
		"moved, and the Dockerfile of the old one is gone": {map[string]string{"apps/shop": withDockerfile}, func(t *testing.T, dir string) {
			require.NoError(t, os.Remove(filepath.Join(dir, "apps", "shop", "Dockerfile")))
		}, "apps/shop/antifailure.yaml"},
		"beside one without a name": {map[string]string{"apps/shop": strings.Replace(baseWithSecret, "name: shopfront\n", "", 1)}, nil, "apps/shop/antifailure.yaml"},
		"beside one that git cannot show": {map[string]string{"apps/shop": baseWithSecret}, func(t *testing.T, dir string) {
			blob := baseGitOutput(t, dir, "rev-parse", "main:apps/shop/"+manifest.FileName)
			require.NoError(t, os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])))
		}, "could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := baseRepo(t, "main", other)
			for folder, body := range tc.base {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, folder), 0o750))
				require.NoError(t, os.WriteFile(filepath.Join(dir, folder, manifest.FileName), []byte(body), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, folder, "Dockerfile"), []byte("FROM scratch\n"), 0o600))
			}
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-qm", "projects")
			if tc.change != nil {
				tc.change(t, dir)
			}
			root := filepath.Join(dir, "other", "new")
			require.NoError(t, os.MkdirAll(root, 0o750))
			if tc.says != "" {
				requireBlocked(t, root, "main", tc.says)
				return
			}
			requireRuns(t, root)
		})
	}
}

// The base's manifest names a Dockerfile that the pull request deletes. That makes
// neither the base unreadable nor its secret an ordinary variable.
func TestRunChecks_AFileTheBaseManifestNamesMayBeDeleted(t *testing.T) {
	skipWithoutSh(t)
	for says, body := range map[string]string{
		"which antifailure.yaml on the base branch uses as a secret": baseWithSecret,
		"": strings.ReplaceAll(baseWithSecret, "FOO_BAR_BAZ", "SOMETHING_ELSE"),
	} {
		dir := baseRepo(t, "main", strings.Replace(body, "    command: npm start\n", "    build:\n      dockerfile: Dockerfile\n", 1))
		if says == "" {
			requireRuns(t, dir)
		} else {
			requireBlocked(t, dir, "main", says)
		}
	}
}

// The project's path stays the same, and the pull request makes its folder a link to
// a new one. Git is asked about the folder behind the link.
func TestRunChecks_AFolderThatBecomesALinkIsComparedWithAllOfThem(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "")
	root := filepath.Join(dir, "apps", "shop")
	require.NoError(t, os.MkdirAll(root, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, manifest.FileName), []byte(baseWithSecret), 0o600))
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "project")
	require.NoError(t, os.RemoveAll(root))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "other", "shop"), 0o750))
	require.NoError(t, os.Symlink("../other/shop", root))
	requireBlocked(t, root, "main", "apps/shop/antifailure.yaml")
}

// The base has this project already, and another one beside it that uses FOO_BAR_BAZ
// as a secret. The pull request may not reach for it, and what runs today still runs.
func TestRunChecks_AProjectTheBaseHasIsComparedWithTheOthers(t *testing.T) {
	skipWithoutSh(t)
	const blog = "version: 1\nname: blog\n"
	lists := func(names string) string {
		return blog + "checks:\n  - name: old\n    command: ./old.sh\n    env: [" + names + "]\n"
	}
	const shop = "which apps/shop/antifailure.yaml on the base branch uses as a secret"
	for name, tc := range map[string]struct {
		blog, shop string
		change     func(t *testing.T, dir string)
		says       string // empty when the check runs
	}{
		"the name is new here":                          {blog, baseWithSecret, nil, shop},
		"another check already lists other names":       {lists("SOMETHING_ELSE"), baseWithSecret, nil, shop},
		"a check already lists the name":                {lists("SOMETHING_ELSE, FOO_BAR_BAZ"), baseWithSecret, nil, ""},
		"the name is new and nobody's secret":           {blog, strings.ReplaceAll(baseWithSecret, "FOO_BAR_BAZ", "SOMETHING_ELSE"), nil, ""},
		"a check lists it, and it is this one's secret": {strings.Replace(baseWithSecret, "services:", "checks:\n  - name: old\n    command: ./old.sh\n    env: [FOO_BAR_BAZ]\nservices:", 1), blog, nil, "which apps/blog/antifailure.yaml on the base branch uses as a secret"},
		"both use it, and the message names this one": {baseWithSecret, baseWithSecret, func(t *testing.T, dir string) {
			// A third one that git lists before it.
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "a"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "a", manifest.FileName), []byte(baseWithSecret), 0o600))
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-qm", "a third")
		}, "which apps/blog/antifailure.yaml on the base branch uses as a secret"},
		"the other one is gone in the pull request": {blog, baseWithSecret, func(t *testing.T, dir string) {
			require.NoError(t, os.RemoveAll(filepath.Join(dir, "apps", "shop")))
		}, shop},
		"git cannot show the other one, and the name is new":    {blog, baseWithSecret, hideShop, "apps/shop/antifailure.yaml on the base branch could not be read"},
		"git cannot show the other one, and the name is listed": {lists("FOO_BAR_BAZ"), baseWithSecret, hideShop, ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := baseRepo(t, "main", "")
			for folder, body := range map[string]string{"blog": tc.blog, "shop": tc.shop} {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, "apps", folder), 0o750))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "apps", folder, manifest.FileName), []byte(body), 0o600))
			}
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-qm", "projects")
			if tc.change != nil {
				tc.change(t, dir)
			}
			if tc.says != "" {
				requireBlocked(t, filepath.Join(dir, "apps", "blog"), "main", tc.says)
				return
			}
			requireRuns(t, filepath.Join(dir, "apps", "blog"))
		})
	}
}

// One check lists what it listed before, and another one asks for a new name. The new
// name makes the engine look at the other projects, which must not stop the old check.
func TestRunChecks_ANewNameDoesNotStopTheCheckBesideIt(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "version: 1\nname: blog\nchecks:\n  - name: old\n    command: ./old.sh\n    env: [FOO_BAR_BAZ]\n")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "shop"), 0o750))
	shop := strings.Replace(baseWithSecret, "services:", "egress:\n  rules:\n    - host: api.example.com\n      mode: sandbox\n      credential: OTHER_THING\nservices:", 1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "shop", manifest.FileName), []byte(shop), 0o600))
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "projects")

	m := envCheckManifest(filepath.Join(t.TempDir(), "ran"))
	for _, name := range []string{"OWN_NAME", "OTHER_THING"} {
		c := m.Checks[0]
		c.Name, c.Env = name, []string{name}
		m.Checks = append(m.Checks, c)
	}
	o := newBaseOrchestrator(t, dir, m, map[string]string{"GITHUB_BASE_REF": "main"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 3)
	require.Equal(t, check.VerdictPass, results[0].Verdict, results[0].Detail)
	require.Equal(t, check.VerdictPass, results[1].Verdict, results[1].Detail)
	require.Equal(t, check.VerdictBlocked, results[2].Verdict, results[2].Detail)
	require.Contains(t, results[2].Detail, "OTHER_THING in env, which shop/antifailure.yaml on the base branch uses as a secret")
}

// hideShop takes the text of the base's apps/shop manifest out of the repository.
func hideShop(t *testing.T, dir string) {
	t.Helper()
	blob := baseGitOutput(t, dir, "rev-parse", "main:apps/shop/"+manifest.FileName)
	require.NoError(t, os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])))
}

// The pull request makes a project's folder a link to a project beside it. What that
// one's checks list at the base counts, and what the linked one listed does not.
func TestRunChecks_AFolderThatBecomesALinkToAnotherProject(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "")
	for folder, body := range map[string]string{
		"blog": "version: 1\nname: blog\nchecks:\n  - name: old\n    command: ./old.sh\n    env: [FOO_BAR_BAZ]\n",
		"docs": "version: 1\nname: docs\n",
		"shop": baseWithSecret,
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "apps", folder), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "apps", folder, manifest.FileName), []byte(body), 0o600))
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "projects")
	root := filepath.Join(dir, "apps", "blog")
	require.NoError(t, os.RemoveAll(root))
	require.NoError(t, os.Symlink("docs", root))
	requireBlocked(t, root, "main", "which apps/shop/antifailure.yaml on the base branch uses as a secret")
}

// Outside a pull request a manifest beside this one may be unreadable. This project's
// own secrets are still known, and the name is still refused.
func TestRunChecks_AnUnreadableNeighbourDoesNotHideThisProjectsOwnSecret(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", baseWithSecret)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "apps", "shop"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "apps", "shop", manifest.FileName), []byte("version: 1\nname: other\n"), 0o600))
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "projects")
	hideShop(t, dir)

	marker := filepath.Join(t.TempDir(), "ran")
	o := newBaseOrchestrator(t, dir, envCheckManifest(marker), map[string]string{})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, "which antifailure.yaml on the base branch uses as a secret")
	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "the check must not start")
}

// The engine counts a variable without a value as a secret, and it can be an ordinary
// one. The message says how to tell the engine, and that way works.
func TestRunChecks_AVariableWithoutAValueIsNoSecretOnceItHasOne(t *testing.T) {
	skipWithoutSh(t)
	const web = "version: 1\nname: shop\nservices:\n  - name: web\n    command: npm start\n    port: 3000\n    env:\n      - name: FOO_BAR_BAZ\n"
	for _, c := range []struct{ body, says string }{{web, "give this one a value in that file"}, {web + "        value: info\n", ""}} {
		dir := baseRepo(t, "main", "")
		for folder, body := range map[string]string{"blog": "version: 1\nname: blog\n", "shop": c.body} {
			require.NoError(t, os.Mkdir(filepath.Join(dir, folder), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(dir, folder, manifest.FileName), []byte(body), 0o600))
		}
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-qm", "projects")
		if c.says == "" {
			requireRuns(t, filepath.Join(dir, "blog"))
			continue
		}
		requireBlocked(t, filepath.Join(dir, "blog"), "main", c.says)
	}
}

// The text of a link is the name of another file, which can hold any secret.
func TestRunChecks_AManifestThatIsALinkAtTheBaseBlocksANewProject(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", "")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "shared.yaml"), []byte(baseWithSecret), 0o600))
	require.NoError(t, os.Symlink("shared.yaml", filepath.Join(dir, manifest.FileName)))
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "project")
	root := filepath.Join(dir, "new")
	require.NoError(t, os.Mkdir(root, 0o750))
	requireBlocked(t, root, "main", "antifailure.yaml on the base branch is a link")
}

// requireRuns is requireBlocked for a check that nothing stops.
func requireRuns(t *testing.T, root string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	o := newBaseOrchestrator(t, root, envCheckManifest(marker), map[string]string{"GITHUB_BASE_REF": "main"})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictPass, results[0].Verdict, results[0].Detail)
	_, statErr := os.Stat(marker)
	require.NoError(t, statErr, "the check runs")
}

// requireBlocked runs a check that names FOO_BAR_BAZ in a pull request to base.
func requireBlocked(t *testing.T, root, base, reason string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	o := newBaseOrchestrator(t, root, envCheckManifest(marker), map[string]string{"GITHUB_BASE_REF": base})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictBlocked, results[0].Verdict, results[0].Detail)
	require.Contains(t, results[0].Detail, reason)
	_, statErr := os.Stat(marker)
	require.True(t, os.IsNotExist(statErr), "the check must not start")
}

// The same unreadable blob is not an error outside a pull request: a local run
// has no pull request to defend against, so the check runs with no reason.
func TestRunChecks_UnreadableBaseManifestBlobIsNotABlockOutsideAPullRequest(t *testing.T) {
	skipWithoutSh(t)
	dir := baseRepo(t, "main", baseWithSecret)
	blob := baseGitOutput(t, dir, "rev-parse", "main:"+manifest.FileName)
	require.NoError(t, os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])))

	marker := filepath.Join(t.TempDir(), "ran")
	o := newBaseOrchestrator(t, dir, envCheckManifest(marker), map[string]string{})
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictPass, results[0].Verdict, results[0].Detail)
}

// A check that declares no env never causes git to start. A fake git on PATH
// records any call, and the check runs with no marker from git.
func TestRunChecks_ACheckWithNoEnvNeverStartsGit(t *testing.T) {
	skipWithoutSh(t)
	shPath, err := exec.LookPath("sh")
	require.NoError(t, err)
	touchPath, err := exec.LookPath("touch")
	require.NoError(t, err)

	root := t.TempDir()
	gitMarker := filepath.Join(t.TempDir(), "git-called")
	fakeBin := t.TempDir()
	// touch is named by absolute path, because PATH is narrowed to the fake git
	// directory below.
	fakeGit := "#!/bin/sh\n" + touchPath + " " + gitMarker + "\nexit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(fakeBin, "git"), []byte(fakeGit), 0o700)) //nolint:gosec // a test fixture that must run

	marker := filepath.Join(t.TempDir(), "ran")
	m := &schema.Manifest{Name: "shopfront", Checks: []schema.Check{{
		Name: "plain", Command: shPath, Args: []string{"-c", touchPath + " " + marker},
	}}}
	o := newBaseOrchestrator(t, root, m, map[string]string{"GITHUB_BASE_REF": "main"})

	t.Setenv("PATH", fakeBin)
	results, err := o.RunChecks(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictPass, results[0].Verdict, results[0].Detail)
	_, statErr := os.Stat(marker)
	require.NoError(t, statErr, "the check with no env runs")
	_, statErr = os.Stat(gitMarker)
	require.True(t, os.IsNotExist(statErr), "git must not be started for a check that declares no env")
}
