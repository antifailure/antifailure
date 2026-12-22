//go:build !windows

package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// nodeProject is a project with a fake npm, pnpm, yarn and corepack that write
// down how they were called. An install creates node_modules, as a real one does,
// and any other call fails without it, as a missing program would.
func nodeProject(t *testing.T, managers []string, files map[string]string) (root string, calls func() []string) {
	t.Helper()
	root, bin := t.TempDir(), t.TempDir()
	log := filepath.Join(bin, "calls")
	for _, m := range managers {
		script := "#!/bin/sh\necho \"" + m + " $*\" >> '" + log + "'\n" +
			"case \"$*\" in ci*|*install*) [ -e broken ] && exit 1; /bin/mkdir -p node_modules; exit 0;; esac\n" +
			"d=$PWD; while [ \"$d\" != / ]; do [ -d \"$d/node_modules\" ] && exit 0; d=${d%/*}; [ -n \"$d\" ] || d=/; done; exit 127\n"
		require.NoError(t, os.WriteFile(filepath.Join(bin, m), []byte(script), 0o755))
	}
	t.Setenv("PATH", bin)
	for name, body := range files {
		p := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	return root, func() []string {
		b, err := os.ReadFile(log)
		if os.IsNotExist(err) {
			return nil
		}
		require.NoError(t, err)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

func scriptSpec(command, cwd string, args ...string) Spec {
	return Spec{Name: strings.Join(args, "-"), Command: command, Args: args, Cwd: cwd, Timeout: time.Minute}
}

const withPackages = `{"devDependencies":{"jest":"30"}}`

// Two checks of one project in CI: packages are installed once, before the
// first, and both then run.
func TestPackages_InstalledOnceInCI(t *testing.T) {
	root, calls := nodeProject(t, []string{"npm"}, map[string]string{"package.json": withPackages, "package-lock.json": "{}"})
	r := &Runner{Root: root, InstallPackages: true}
	res := r.Run(t.Context(), []Spec{scriptSpec("npm", "", "test"), scriptSpec("npm", "", "run", "lint")})
	require.Equal(t, VerdictPass, res[0].Verdict, res[0].Detail)
	require.Equal(t, VerdictPass, res[1].Verdict, res[1].Detail)
	require.Equal(t, []string{"npm ci --no-audit --no-fund", "npm test", "npm run lint"}, calls())
}

// A failed install is a check that could not run, never a failed change, and
// it is not tried again for the next check.
func TestPackages_AFailedInstallIsNotAFailedTest(t *testing.T) {
	root, calls := nodeProject(t, []string{"npm"}, map[string]string{"package.json": withPackages, "package-lock.json": "{}", "broken": ""})
	r := &Runner{Root: root, InstallPackages: true}
	for _, res := range r.Run(t.Context(), []Spec{scriptSpec("npm", "", "test"), scriptSpec("npm", "", "run", "lint")}) {
		require.Equal(t, VerdictBlocked, res.Verdict)
		require.Contains(t, res.Detail, "could not be installed: npm ci")
	}
	require.Len(t, calls(), 1)
}

// On a person's own machine nothing is installed: the report names the command.
func TestPackages_OutsideCINothingIsInstalled(t *testing.T) {
	root, calls := nodeProject(t, []string{"npm"}, map[string]string{"package.json": withPackages, "package-lock.json": "{}"})
	res := one(t, &Runner{Root: root}, scriptSpec("npm", "", "test"))
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "run npm ci --no-audit --no-fund first")
	require.Empty(t, calls())
}

// Packages that are there are left alone, also when a workspace keeps them at
// its root and the check runs in a member.
func TestPackages_PresentAtTheWorkspaceRoot(t *testing.T) {
	root, calls := nodeProject(t, []string{"npm"}, map[string]string{
		"package.json": withPackages, "package-lock.json": "{}", "node_modules/x": "", "apps/web/package.json": withPackages,
	})
	res := one(t, &Runner{Root: root, InstallPackages: true}, scriptSpec("npm", "apps/web", "test"))
	require.Equal(t, VerdictPass, res.Verdict, res.Detail)
	require.Equal(t, []string{"npm test"}, calls())
}

// A workspace member is installed from the lockfile at the root.
func TestPackages_AMemberInstallsFromTheRootLockfile(t *testing.T) {
	root, calls := nodeProject(t, []string{"pnpm"}, map[string]string{
		"package.json": `{}`, "pnpm-lock.yaml": "", "apps/web/package.json": withPackages,
	})
	res := one(t, &Runner{Root: root, InstallPackages: true}, scriptSpec("pnpm", "apps/web", "test"))
	require.Equal(t, VerdictPass, res.Verdict, res.Detail)
	require.DirExists(t, filepath.Join(root, "node_modules"))
	require.Equal(t, []string{"pnpm install --frozen-lockfile", "pnpm test"}, calls())
}

// A project that names no packages has nothing to install.
func TestPackages_NothingDeclaredNothingInstalled(t *testing.T) {
	root, calls := nodeProject(t, []string{"npm"}, map[string]string{"package.json": `{}`, "package-lock.json": "{}"})
	res := one(t, &Runner{Root: root, InstallPackages: true}, scriptSpec("npm", "", "test"))
	require.Equal(t, VerdictFail, res.Verdict, "the script itself still decides")
	require.Equal(t, []string{"npm test"}, calls())
}

// Without a lockfile there is no saying which packages the project means.
func TestPackages_NoLockfileSaysSo(t *testing.T) {
	root, calls := nodeProject(t, []string{"npm"}, map[string]string{"package.json": withPackages})
	res := one(t, &Runner{Root: root, InstallPackages: true}, scriptSpec("npm", "", "test"))
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "no lockfile")
	require.Empty(t, calls())
}

// A GitHub runner has no pnpm, and Node brings corepack, which does. Yarn 2 and
// later want a different flag.
func TestPackages_CorepackAndModernYarn(t *testing.T) {
	root, calls := nodeProject(t, []string{"corepack"}, map[string]string{
		"package.json": withPackages, "yarn.lock": "", ".yarnrc.yml": "",
	})
	res := one(t, &Runner{Root: root, InstallPackages: true}, scriptSpec("yarn", "", "test"))
	require.Equal(t, VerdictPass, res.Verdict, res.Detail)
	require.Equal(t, []string{"corepack yarn install --immutable", "corepack yarn test"}, calls())
}
