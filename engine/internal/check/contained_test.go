package check

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeContainer writes down what it was asked and answers as told.
type fakeContainer struct {
	calls    []string
	scripts  []string
	prepare  ExecResult
	prepErr  error
	exec     ExecResult
	execErr  error
	closed   int
	onHandle func()
}

func (f *fakeContainer) Prepare(_ context.Context, image, script, dir string, _ time.Duration) (string, ExecResult, error) {
	f.calls = append(f.calls, "prepare "+image+" "+dir)
	f.scripts = append(f.scripts, script)
	if f.onHandle != nil {
		f.onHandle()
	}
	return "volume", f.prepare, f.prepErr
}

func (f *fakeContainer) Exec(_ context.Context, handle, image string, argv []string, dir string, _ time.Duration) (ExecResult, error) {
	f.calls = append(f.calls, "exec "+handle+" "+image+" "+displayCommand(argv[0], argv[1:])+" "+dir)
	return f.exec, f.execErr
}

func (f *fakeContainer) Close() { f.closed++ }

func containedProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	return root
}

func imageSpec(image, command, cwd string, args ...string) Spec {
	return Spec{Name: command, Command: command, Args: args, Cwd: cwd, Image: image, Timeout: time.Minute}
}

// Checks of one project share one install, another image or project has its
// own, and everything is removed once at the end.
func TestContained_InstalledOnceForEachImageAndProject(t *testing.T) {
	root := containedProject(t, map[string]string{
		"package.json": `{"devDependencies":{"jest":"30"}}`, "package-lock.json": "{}", "web/package.json": "{}",
		"api/requirements.txt": "pytest\n",
	})
	f := &fakeContainer{}
	res := (&Runner{Root: root, Container: f}).Run(t.Context(), []Spec{
		imageSpec("node:24", "npm", "", "test"), imageSpec("node:24", "npm", "web", "run", "lint"),
		imageSpec("node:22", "npm", "", "test"), imageSpec("python:3.13", "pytest", "api"),
	})
	for _, r := range res {
		require.Equal(t, VerdictPass, r.Verdict, r.Detail)
	}
	require.Equal(t, []string{
		"prepare node:24 /work/src", "exec volume node:24 npm test /work/src", "exec volume node:24 npm run lint /work/src/web",
		"prepare node:22 /work/src", "exec volume node:22 npm test /work/src",
		"prepare python:3.13 /work/src/api", "exec volume python:3.13 pytest /work/src/api",
	}, f.calls)
	require.Equal(t, 1, f.closed)
}

func TestContained_WhatEachProjectInstalls(t *testing.T) {
	const pkg = `{"devDependencies":{"jest":"30"}}`
	corepack := "npm install --silent --prefix /work/tools corepack\nmkdir -p /work/tools/bin\ncorepack enable --install-directory /work/tools/bin pnpm yarn\n"
	fetch := func(tool string) string {
		return "python3 -m venv /work/env\npython3 -m venv /work/tools\n/work/tools/bin/pip install " + tool + "\n"
	}
	const pytest = "\n[ -e /work/env/bin/pytest ] || exit 97"
	for name, tc := range map[string]struct {
		command string
		files   map[string]string
		script  string
	}{
		"npm":          {"npm", map[string]string{"package.json": pkg, "package-lock.json": ""}, "npm ci --no-audit --no-fund"},
		"npx":          {"npx", map[string]string{"package.json": pkg, "package-lock.json": ""}, "npm ci --no-audit --no-fund"},
		"pnpm":         {"pnpm", map[string]string{"package.json": pkg, "pnpm-lock.yaml": ""}, corepack + "pnpm install --frozen-lockfile"},
		"yarn 4":       {"yarn", map[string]string{"package.json": pkg, "yarn.lock": "", ".yarnrc.yml": ""}, corepack + "yarn install --immutable"},
		"bun":          {"bun", map[string]string{"package.json": pkg, "bun.lock": ""}, "command -v bun || npm install --silent --prefix /work/tools bun\nbun install --frozen-lockfile"},
		"nothing":      {"npm", map[string]string{"package.json": "{}"}, ""},
		"requirements": {"pytest", map[string]string{"requirements.txt": ""}, "python3 -m venv /work/env\npip install -r requirements.txt" + pytest},
		"manage.py":    {"python", map[string]string{"requirements.txt": ""}, "python3 -m venv /work/env\npip install -r requirements.txt"},
		"poetry":       {"pytest", map[string]string{"poetry.lock": ""}, fetch("poetry") + "poetry install --all-extras --no-interaction" + pytest},
		"go":           {"go", map[string]string{"go.mod": ""}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeContainer{}
			res := one(t, &Runner{Root: containedProject(t, tc.files), Container: f}, imageSpec("image", tc.command, ""))
			require.Equal(t, VerdictPass, res.Verdict, res.Detail)
			require.Equal(t, []string{tc.script}, f.scripts)
		})
	}
}

// Whatever keeps the tests from running is a check that could not run. Only
// the tests themselves can fail.
func TestContained_OnlyTheTestsCanFail(t *testing.T) {
	files := map[string]string{"requirements.txt": "pytest\n"}
	for name, tc := range map[string]struct {
		container Container
		verdict   string
		detail    string
		output    string
	}{
		"no environment":     {nil, VerdictBlocked, "needs a running environment", ""},
		"a failed install":   {&fakeContainer{prepare: ExecResult{ExitCode: 1, Output: "no matching distribution"}}, VerdictBlocked, "could not be installed: pip install -r requirements.txt failed (exit status 1)", "no matching distribution"},
		"a slow install":     {&fakeContainer{prepare: ExecResult{TimedOut: true}}, VerdictBlocked, "took longer than 10m0s", ""},
		"no pytest":          {&fakeContainer{prepare: ExecResult{ExitCode: 97}}, VerdictBlocked, "pytest is not one of them", ""},
		"no container":       {&fakeContainer{prepErr: errors.New("no such image")}, VerdictBlocked, "no such image", ""},
		"no network":         {&fakeContainer{execErr: errors.New("it is not up")}, VerdictBlocked, "it is not up", ""},
		"no such program":    {&fakeContainer{exec: ExecResult{ExitCode: 125, NotStarted: true}}, VerdictBlocked, "pytest could not be started in image", ""},
		"a program inside":   {&fakeContainer{exec: ExecResult{ExitCode: 127}}, VerdictFail, "exited 127", ""},
		"tests that fail":    {&fakeContainer{exec: ExecResult{ExitCode: 1, Output: "1 failed"}}, VerdictFail, "exited 1", "1 failed"},
		"tests that go long": {&fakeContainer{exec: ExecResult{TimedOut: true}}, VerdictFail, "timed out after 1m0s", ""},
	} {
		t.Run(name, func(t *testing.T) {
			res := one(t, &Runner{Root: containedProject(t, files), Container: tc.container}, imageSpec("image", "pytest", ""))
			require.Equal(t, tc.verdict, res.Verdict, res.Detail)
			require.Contains(t, res.Detail, tc.detail)
			require.Contains(t, res.Output, tc.output)
		})
	}
}

// A failed install is not tried again, and a run that is stopped during one
// says that and still cleans up.
func TestContained_AFailedInstallIsNotRepeatedAndAStoppedRunCleansUp(t *testing.T) {
	root := containedProject(t, map[string]string{"requirements.txt": "pytest\n"})
	f := &fakeContainer{prepare: ExecResult{ExitCode: 1}}
	res := (&Runner{Root: root, Container: f}).Run(t.Context(), []Spec{imageSpec("i", "pytest", ""), imageSpec("i", "pytest", "")})
	require.Equal(t, res[0].Detail, res[1].Detail)
	require.Len(t, f.calls, 1)
	require.Equal(t, 1, f.closed)

	ctx, stop := context.WithCancel(t.Context())
	f = &fakeContainer{onHandle: stop, prepErr: context.Canceled}
	res = (&Runner{Root: root, Container: f}).Run(ctx, []Spec{imageSpec("i", "pytest", "")})
	require.Equal(t, VerdictBlocked, res[0].Verdict)
	require.Contains(t, res[0].Detail, "was not run")
	require.Equal(t, 1, f.closed)
}

func TestContainedNeedsLiveEnvironmentEvenAfterPass(t *testing.T) {
	root, _, s := cacheRepo(t)
	s.Image = "node:24"
	r, _ := cacheRunner(t, root)
	r.Container = &fakeContainer{}
	require.Equal(t, VerdictPass, one(t, r, s).Verdict)
	r.Container = nil
	require.Equal(t, VerdictBlocked, one(t, r, s).Verdict)
}

func TestContainedSetupDependsOnCommand(t *testing.T) {
	root := containedProject(t, map[string]string{"requirements.txt": "pytest\n"})
	f := &fakeContainer{}
	(&Runner{Root: root, Container: f}).Run(t.Context(), []Spec{imageSpec("image", "sh", ""), imageSpec("image", "pytest", "")})
	require.Len(t, f.scripts, 2)
}

func TestContainedEmptyPytest(t *testing.T) {
	root := containedProject(t, map[string]string{"requirements.txt": "pytest\n"})
	f := &fakeContainer{exec: ExecResult{ExitCode: 5, Output: "no tests ran in 0.02s"}}
	res := one(t, &Runner{Root: root, Container: f}, imageSpec("image", "pytest", ""))
	require.Equal(t, VerdictBlocked, res.Verdict)
}

// slowContainer notices when two installs of one project overlap.
type slowContainer struct {
	fakeContainer
	mu       sync.Mutex
	prepares int
}

func (f *slowContainer) Prepare(context.Context, string, string, string, time.Duration) (string, ExecResult, error) {
	time.Sleep(20 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepares++
	return "volume", ExecResult{}, nil
}

func (f *slowContainer) Exec(context.Context, string, string, []string, string, time.Duration) (ExecResult, error) {
	return ExecResult{}, nil
}

// Checks of one project in one image, side by side, install its packages once.
func TestContained_ChecksBesideEachOtherInstallOnce(t *testing.T) {
	f := &slowContainer{}
	var specs []Spec
	for _, name := range []string{"a", "b", "c", "d"} {
		s := imageSpec("image", "pytest", "")
		s.Name, s.Beside = name, true
		specs = append(specs, s)
	}
	res := (&Runner{Root: containedProject(t, map[string]string{"requirements.txt": "pytest\n"}), Container: f, AtOnce: 4}).Run(t.Context(), specs)
	for _, r := range res {
		require.Equal(t, VerdictPass, r.Verdict, r.Detail)
	}
	require.Equal(t, 1, f.prepares)
	require.Equal(t, 1, f.closed)
}
