package build

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// mapFS is a build context described inline, so a buildpack test states
// exactly the files it depends on and nothing else.
type mapFS map[string]string

func (m mapFS) Has(p string) bool { _, ok := m[p]; return ok }
func (m mapFS) Read(p string) ([]byte, bool) {
	v, ok := m[p]
	return []byte(v), ok
}

func detect(t *testing.T, fs mapFS, dir, command string, port int) *Buildpack {
	t.Helper()
	bp, ok := DetectBuildpack(fs, dir, command, port)
	require.True(t, ok, "no buildpack matched")
	return bp
}

func TestBuildpack_NoneMatchesAnEmptyContext(t *testing.T) {
	t.Parallel()
	_, ok := DetectBuildpack(mapFS{"README.md": "# hi"}, "", "", 0)
	require.False(t, ok, "a repository with no build evidence must say so rather than guess")
}

func TestNodeBuildpack_PicksTheManagerFromTheLockfile(t *testing.T) {
	t.Parallel()
	for lock, want := range map[string]string{
		"pnpm-lock.yaml":    "pnpm install --frozen-lockfile",
		"yarn.lock":         "yarn install --frozen-lockfile",
		"bun.lockb":         "bun install --frozen-lockfile",
		"package-lock.json": "npm ci",
	} {
		fs := mapFS{"package.json": `{"scripts":{"start":"node server.js"}}`, lock: "x"}
		bp := detect(t, fs, "", "", 3000)
		require.Equal(t, "node", bp.Name)
		require.Contains(t, bp.Dockerfile, want, "lockfile %s", lock)
		require.Contains(t, bp.Why, lock)
	}
}

func TestNodeBuildpack_PrefersPnpmOverAStrayNpmLock(t *testing.T) {
	t.Parallel()
	// pnpm and yarn repositories often carry a package-lock.json somebody
	// generated once by accident. Installing from it resolves versions
	// production does not have, which is exactly the class of bug a preview
	// environment exists to catch and would instead introduce.
	fs := mapFS{
		"package.json":      `{"scripts":{"start":"node server.js"}}`,
		"pnpm-lock.yaml":    "x",
		"package-lock.json": "x",
	}
	bp := detect(t, fs, "", "", 3000)
	require.Contains(t, bp.Dockerfile, "pnpm install --frozen-lockfile")
	require.NotContains(t, bp.Dockerfile, "npm ci")
}

func TestNodeBuildpack_PackageManagerFieldOverridesTheLockfile(t *testing.T) {
	t.Parallel()
	fs := mapFS{
		"package.json":      `{"packageManager":"yarn@4.1.0","scripts":{"start":"node s.js"}}`,
		"package-lock.json": "x",
	}
	bp := detect(t, fs, "", "", 0)
	require.Contains(t, bp.Dockerfile, "yarn install --frozen-lockfile")
}

func TestNodeBuildpack_SaysSoWhenThereIsNoLockfile(t *testing.T) {
	t.Parallel()
	// Not a warning to be tidy. Without a lockfile the install resolves fresh
	// versions, so the environment is not running the application production
	// runs, and a result from it means less than it appears to.
	bp := detect(t, mapFS{"package.json": `{"scripts":{"start":"node s.js"}}`}, "", "", 0)
	require.Contains(t, bp.Why, "No lockfile")
	require.Contains(t, bp.Why, "versions production does not have")
}

func TestNodeBuildpack_WithoutALockfileUsesAnInstallThatCanRun(t *testing.T) {
	// The version of this that shipped checked only the sentence above and
	// never the command, so the Dockerfile said "npm ci" while the sentence
	// said what "npm install" does. npm ci refuses to start without a
	// lockfile, so every repository that had not committed one got a build
	// that could not succeed, and the error it printed was npm's usage text.
	//
	// Testing the explanation and not the command is how that happened. This
	// tests the command.
	bp := detect(t, mapFS{"package.json": `{"scripts":{"start":"node s.js"}}`}, "", "", 0)
	require.NotContains(t, bp.Dockerfile, "npm ci",
		"npm ci cannot run without a lockfile, and there is no lockfile here")
	require.Contains(t, bp.Dockerfile, "npm install")
}

func TestNodeBuildpack_WithALockfileStillUsesTheReproducibleInstall(t *testing.T) {
	// The negative control for the change above. A lockfile is the whole
	// reason to use a frozen install, and quietly loosening every build to
	// npm install would swap a real guarantee for a convenience.
	for lock, want := range map[string]string{
		"package-lock.json": "npm ci",
		"pnpm-lock.yaml":    "--frozen-lockfile",
		"yarn.lock":         "--frozen-lockfile",
	} {
		bp := detect(t, mapFS{
			"package.json": `{"scripts":{"start":"node s.js"}}`,
			lock:           "x",
		}, "", "", 0)
		require.Contains(t, bp.Dockerfile, want, "with %s present", lock)
	}
}

func TestNodeBuildpack_InstallsBeforeCopyingSource(t *testing.T) {
	t.Parallel()
	// The layer that makes a rebuild fast. If COPY . . came first, every
	// source edit would reinstall the dependency graph.
	fs := mapFS{"package.json": `{"scripts":{"start":"node s.js"}}`, "pnpm-lock.yaml": "x"}
	d := detect(t, fs, "", "", 0).Dockerfile
	require.Less(t,
		strings.Index(d, "pnpm install"),
		strings.Index(d, "COPY . ."),
		"the dependency install must not depend on the source")
	require.Contains(t, d, "COPY package.json pnpm-lock.yaml ./")
	require.Contains(t, d, "mkdir -p /app/node_modules",
		"the runtime stage copies it unconditionally, so it has to exist even when "+
			"the application has no dependencies yet")
}

func TestNodeBuildpack_RunsTheBuildScriptWhenThereIsOne(t *testing.T) {
	t.Parallel()
	with := detect(t, mapFS{
		"package.json":   `{"scripts":{"build":"next build","start":"next start"}}`,
		"pnpm-lock.yaml": "x",
	}, "", "", 3000)
	require.Contains(t, with.Dockerfile, "RUN pnpm run build")
	require.Contains(t, with.Why, "build script")

	without := detect(t, mapFS{
		"package.json":   `{"scripts":{"start":"node s.js"}}`,
		"pnpm-lock.yaml": "x",
	}, "", "", 3000)
	require.NotContains(t, without.Dockerfile, "run build")
}

func TestNodeBuildpack_TakesTheVersionFromEnginesThenNvmrc(t *testing.T) {
	t.Parallel()
	engines := detect(t, mapFS{
		"package.json": `{"engines":{"node":">=20.9.0"},"scripts":{"start":"node s.js"}}`,
	}, "", "", 0)
	require.Contains(t, engines.Dockerfile, "FROM node:20-bookworm-slim")

	nvmrc := detect(t, mapFS{
		"package.json": `{"scripts":{"start":"node s.js"}}`,
		".nvmrc":       "v18.19.0\n",
	}, "", "", 0)
	require.Contains(t, nvmrc.Dockerfile, "FROM node:18-bookworm-slim")

	bare := detect(t, mapFS{"package.json": `{}`}, "", "", 0)
	require.Contains(t, bare.Dockerfile, "FROM node:22-bookworm-slim")
}

func TestNodeBuildpack_UsesTheRootLockfileForAMonorepoPackage(t *testing.T) {
	t.Parallel()
	// The package's dependencies are installed from the workspace root. A
	// buildpack that looked only beside package.json would find no lockfile
	// and fall back to a fresh resolve.
	fs := mapFS{
		"pnpm-lock.yaml":            "x",
		"pnpm-workspace.yaml":       "packages:\n  - packages/*\n",
		"packages/web/package.json": `{"scripts":{"start":"next start"}}`,
	}
	bp := detect(t, fs, "packages/web", "", 3000)
	require.Contains(t, bp.Dockerfile, "pnpm install --frozen-lockfile")
}

// workspaceFS is the shape of the design partner's repository that af up could
// not build: a pnpm workspace whose root package.json patches a dependency,
// with the app depending on another member.
func workspaceFS() mapFS {
	return mapFS{
		"package.json":                 `{"name":"root","pnpm":{"patchedDependencies":{"fastify@5.12.5":"patches/fastify@5.12.5.patch"}}}`,
		"pnpm-lock.yaml":               "x",
		"pnpm-workspace.yaml":          "packages:\n  - apps/*\n  - packages/*\n",
		"patches/fastify@5.12.5.patch": "diff",
		"apps/web/package.json":        `{"name":"@argus/web","scripts":{"build":"next build","start":"next start"},"dependencies":{"@argus/ui":"workspace:*"}}`,
		"packages/ui/package.json":     `{"name":"@argus/ui","scripts":{"build":"tsc"}}`,
	}
}

func TestNodeBuildpack_AWorkspaceMemberInstallsTheWholeWorkspace(t *testing.T) {
	t.Parallel()
	// The failure: the app's package.json and the root lockfile copied into
	// one directory, so pnpm saw a workspace with its members and its patch
	// files missing and stopped on ERR_PNPM_PATCH_NOT_FOUND.
	bp := detect(t, workspaceFS(), "apps/web", "", 3000)
	df := bp.Dockerfile
	require.NotContains(t, df, "COPY apps/web/package.json", "a member's manifest copied alone flattens the workspace")
	copyAll := strings.Index(df, "COPY . .")
	install := strings.Index(df, "pnpm install --frozen-lockfile")
	require.GreaterOrEqual(t, copyAll, 0, df)
	require.Greater(t, install, copyAll, "the install must see every member and every patch file:\n%s", df)
}

func TestNodeBuildpack_AWorkspaceMemberBuildsItsDependenciesFirst(t *testing.T) {
	t.Parallel()
	bp := detect(t, workspaceFS(), "apps/web", "", 3000)
	require.Contains(t, bp.Dockerfile, `RUN pnpm --filter "@argus/web..." run build`)

	turbo := workspaceFS()
	turbo["turbo.json"] = "{}"
	turbo["package.json"] = `{"name":"root","devDependencies":{"turbo":"^2"}}`
	bp = detect(t, turbo, "apps/web", "", 3000)
	require.Contains(t, bp.Dockerfile, `RUN pnpm exec turbo run build --filter="@argus/web..."`)
}

func TestNodeBuildpack_AWorkspaceMemberStartsFromItsOwnDirectory(t *testing.T) {
	t.Parallel()
	// From the root, `pnpm run start` is the root's start script, or none.
	bp := detect(t, workspaceFS(), "apps/web", "", 3000)
	df := bp.Dockerfile
	workdir := strings.LastIndex(df, "WORKDIR ")
	require.Equal(t, "WORKDIR /app/apps/web", df[workdir:workdir+len("WORKDIR /app/apps/web")], df)
	require.Less(t, workdir, strings.Index(df, "CMD "), df)
	require.Contains(t, df, `CMD ["pnpm", "run", "start"]`)
	require.Contains(t, df, "USER node")
}

func TestNodeBuildpack_AnNpmWorkspaceIsRecognisedFromPackageJSON(t *testing.T) {
	t.Parallel()
	fs := mapFS{
		"package.json":          `{"workspaces":["apps/*"]}`,
		"apps/api/package.json": `{"name":"api","scripts":{"start":"node server.js"}}`,
	}
	bp := detect(t, fs, "apps/api", "", 0)
	require.Contains(t, bp.Dockerfile, "COPY . .\nRUN npm install")
	require.Contains(t, bp.Dockerfile, "WORKDIR /app/apps/api")
}

func TestNodeBuildpack_ANestedAppWithItsOwnLockfileInstallsInItsDirectory(t *testing.T) {
	t.Parallel()
	fs := mapFS{
		"tools/site/package.json":      `{"scripts":{"start":"node index.js"}}`,
		"tools/site/package-lock.json": "x",
	}
	bp := detect(t, fs, "tools/site", "", 0)
	df := bp.Dockerfile
	require.Contains(t, df, "WORKDIR /app/tools/site\n")
	require.Contains(t, df, "COPY tools/site/package.json tools/site/package-lock.json ./")
	require.Contains(t, df, "COPY --from=deps /app/tools/site/node_modules ./tools/site/node_modules")
	require.Less(t, strings.LastIndex(df, "WORKDIR /app/tools/site"), strings.Index(df, "CMD "))
}

func TestNodeBuildpack_DoesNotRunAsRoot(t *testing.T) {
	t.Parallel()
	// A container running as root is a container whose escape is a root
	// escape, and the base image already ships a user for this.
	bp := detect(t, mapFS{"package.json": `{}`}, "", "", 0)
	require.Contains(t, bp.Dockerfile, "USER node")
}

func TestNodeBuildpack_SurvivesAPackageJSONThatDoesNotParse(t *testing.T) {
	t.Parallel()
	// It is still evidence this is a Node service. Falling through to another
	// buildpack would produce an error about the wrong thing entirely.
	bp := detect(t, mapFS{"package.json": `{"scripts": {`}, "", "", 0)
	require.Equal(t, "node", bp.Name)
}

func TestGoBuildpack_BuildsStaticAndShipsNoToolchain(t *testing.T) {
	t.Parallel()
	bp := detect(t, mapFS{"go.mod": "module example.com/x\n\ngo 1.24\n"}, "", "", 8080)
	require.Equal(t, "go", bp.Name)
	require.Contains(t, bp.Dockerfile, "FROM golang:1.24 AS build")
	require.Contains(t, bp.Dockerfile, "CGO_ENABLED=0")
	require.Contains(t, bp.Dockerfile, "gcr.io/distroless/static-debian12:nonroot")
	require.Contains(t, bp.Dockerfile, "USER nonroot")
	require.NotContains(t, bp.Dockerfile, "FROM golang:1.24 AS runtime")
	require.Contains(t, bp.Dockerfile, "EXPOSE 8080")
}

func TestGoBuildpack_DownloadsModulesBeforeCopyingSource(t *testing.T) {
	t.Parallel()
	d := detect(t, mapFS{"go.mod": "module x\n\ngo 1.23\n"}, "", "", 0).Dockerfile
	require.Less(t, strings.Index(d, "go mod download"), strings.Index(d, "COPY . /src"))
}

func TestGoBuildpack_BuildsThePackageForTheServiceDirectory(t *testing.T) {
	t.Parallel()
	bp := detect(t, mapFS{"go.mod": "module x\n\ngo 1.23\n"}, "cmd/worker", "", 0)
	require.Contains(t, bp.Dockerfile, "go build -trimpath -o /out/app ./cmd/worker")
}

// The rule the go command follows. A program below its module was refused with
// "No way to build", and one with a go.mod of its own copied a file that is not
// at the root.
func TestGoBuildpack_BuildsFromTheNearestModule(t *testing.T) {
	t.Parallel()
	const module = "module x\n\ngo 1.24\n"
	for name, c := range map[string]struct {
		files mapFS
		dir   string
		want  []string
	}{
		"a program below its module": {
			mapFS{"engine/go.mod": module}, "engine/cmd/proxy",
			[]string{"WORKDIR /src/engine\nCOPY engine/go.mod engine/go.su[m] ./\nRUN go mod download\nCOPY . /src\n", "-o /out/app ./cmd/proxy\n"},
		},
		"a program that is its module": {
			mapFS{"api/go.mod": module}, "api",
			[]string{"WORKDIR /src/api\nCOPY api/go.mod api/go.su[m] ./\n", "-o /out/app .\n"},
		},
		"the nearest of two": {
			mapFS{"go.mod": "module y\n\ngo 1.21\n", "api/go.mod": module}, "./api/cmd/web/",
			[]string{"FROM golang:1.24 AS build", "WORKDIR /src/api\n", "-o /out/app ./cmd/web\n"},
		},
		"a module that uses the folder beside it": {
			mapFS{"api/go.mod": module + "replace y => ../shared\n"}, "api",
			[]string{"WORKDIR /src/api\nCOPY . /src\nRUN go mod download\nRUN CGO_ENABLED=0"},
		},
		"a module replaced by another module": {
			mapFS{"go.mod": module + "replace y => github.com/acme/y v1.0.0\n"}, "",
			[]string{"WORKDIR /src\nCOPY go.mod go.su[m] ./\nRUN go mod download\nCOPY . /src\n"},
		},
	} {
		bp := detect(t, c.files, c.dir, "", 0)
		require.Equal(t, "go", bp.Name, name)
		for _, want := range c.want {
			require.Contains(t, bp.Dockerfile, want, name)
		}
	}
	_, ok := DetectBuildpack(mapFS{"other/go.mod": module}, "engine/cmd/proxy", "", 0)
	require.False(t, ok, "a module beside the program is not its module")
}

// The runtime starts a command through /bin/sh. The image had none, so every Go
// service whose manifest named a command failed to start.
func TestGoBuildpack_TheCommandCanStart(t *testing.T) {
	t.Parallel()
	files := mapFS{"go.mod": "module x\n\ngo 1.24\n"}
	const shell = "/busybox/busybox /bin/sh\n"
	plain := detect(t, files, "", "", 0).Dockerfile
	require.NotContains(t, plain, shell, "without a command the image starts its own program")
	named := detect(t, files, "cmd/web", "./web --verbose", 0).Dockerfile
	require.Contains(t, named, shell)
	require.Contains(t, named, "WORKDIR /srv\nCOPY --from=build /out/app /srv/web\n")
	run := detect(t, files, "", "go run . --verbose", 0).Dockerfile
	require.Contains(t, run, shell)
	require.Contains(t, run, "COPY --from=build /out/go /bin/go\n")
	require.NotContains(t, run, "/srv/", "no program is named")
	odd := detect(t, files, "", "./../up/web; rm x", 0).Dockerfile
	require.NotContains(t, odd, "/srv/", "a path is not a name")
}

// This repository's own API is in web/apps/api, and its workspace is in web.
func TestNodeBuildpack_InstallsFromAWorkspaceBelowTheRoot(t *testing.T) {
	t.Parallel()
	files := mapFS{
		"web/package.json":          `{"workspaces":["apps/*"]}`,
		"web/package-lock.json":     "{}",
		"web/apps/api/package.json": `{"name":"api","scripts":{"start":"node .","build":"tsc"},"dependencies":{"db":"*"}}`,
	}
	bp := detect(t, files, "web/apps/api", "", 3000)
	require.Contains(t, bp.Dockerfile, "WORKDIR /app\nCOPY . .\nWORKDIR /app/web\nRUN npm ci --include=dev\n")
	require.Contains(t, bp.Dockerfile, "RUN cd \"apps/api\" && npm run build\nWORKDIR /app/web/apps/api\n")
	require.Contains(t, bp.Why, "web/apps/api/package.json and the npm workspace in web")

	files["web/apps/api/package-lock.json"] = "{}"
	own := detect(t, files, "web/apps/api", "", 3000).Dockerfile
	require.Contains(t, own, "WORKDIR /app/web/apps/api\nCOPY web/apps/api/package.json web/apps/api/package-lock.json ./\n")

	delete(files, "web/apps/api/package-lock.json")
	files["web/package.json"] = `{}`
	require.NotContains(t, detect(t, files, "web/apps/api", "", 3000).Dockerfile, "WORKDIR /app/web\n",
		"a folder that declares no workspace has no members")
}

func TestGoBuildpack_WinsOverNodeWhenBothArePresent(t *testing.T) {
	t.Parallel()
	// A Go service with a small frontend has both. The go.mod is the one that
	// says what the service is.
	bp := detect(t, mapFS{
		"go.mod":       "module x\n\ngo 1.23\n",
		"package.json": `{"scripts":{"build":"vite build"}}`,
	}, "", "", 0)
	require.Equal(t, "go", bp.Name)
}

func TestPythonBuildpack_PicksTheInstallerFromTheLockfile(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]string{
		"uv.lock":          "uv sync --frozen",
		"poetry.lock":      "poetry install",
		"Pipfile.lock":     "pipenv install --deploy",
		"requirements.txt": "pip install --no-cache-dir -r requirements.txt",
	} {
		bp := detect(t, mapFS{file: "x", "pyproject.toml": "[project]\n"}, "", "", 8000)
		require.Equal(t, "python", bp.Name, "file %s", file)
		require.Contains(t, bp.Dockerfile, want, "file %s", file)
	}
}

func TestPythonBuildpack_TakesTheVersionFromPythonVersionThenPyproject(t *testing.T) {
	t.Parallel()
	pinned := detect(t, mapFS{"requirements.txt": "flask\n", ".python-version": "3.11.7\n"}, "", "", 0)
	require.Contains(t, pinned.Dockerfile, "FROM python:3.11-slim")

	fromProject := detect(t, mapFS{
		"pyproject.toml": "[project]\nrequires-python = \">=3.10\"\n",
	}, "", "", 0)
	require.Contains(t, fromProject.Dockerfile, "FROM python:3.10-slim")

	bare := detect(t, mapFS{"requirements.txt": "flask\n"}, "", "", 0)
	require.Contains(t, bare.Dockerfile, "FROM python:3.12-slim")
}

func TestPythonBuildpack_KeepsOutputUnbuffered(t *testing.T) {
	t.Parallel()
	// A crash with a buffered stream loses the traceback that explains it,
	// which is the one thing somebody needs when a preview environment fails.
	bp := detect(t, mapFS{"requirements.txt": "flask\n"}, "", "", 0)
	require.Contains(t, bp.Dockerfile, "PYTHONUNBUFFERED=1")
	require.Contains(t, bp.Dockerfile, "USER app")
}

func TestRubyBuildpack_InstallsInDeploymentMode(t *testing.T) {
	t.Parallel()
	bp := detect(t, mapFS{
		"Gemfile": "source 'https://rubygems.org'\n", ".ruby-version": "3.2.2\n",
	}, "", "bundle exec puma", 3000)
	require.Equal(t, "ruby", bp.Name)
	require.Contains(t, bp.Dockerfile, "FROM ruby:3.2.2-slim")
	require.Contains(t, bp.Dockerfile, "BUNDLE_DEPLOYMENT=1")
	require.Contains(t, bp.Dockerfile, "BUNDLE_WITHOUT=development:test")
	require.Contains(t, bp.Dockerfile, `CMD ["bundle", "exec", "puma"]`)
}

func TestShellForm_UsesExecFormWhenItCan(t *testing.T) {
	t.Parallel()
	// The exec form keeps the process as PID 1, so a stop signal reaches it
	// rather than the shell in front of it, and the container stops in a
	// second instead of after a ten second kill timeout.
	require.Equal(t, `["node", "server.js"]`, shellForm("node server.js"))
	require.Equal(t, `["pnpm", "run", "start"]`, shellForm(" pnpm run start "))
}

func TestShellForm_FallsBackToAShellWhenTheCommandNeedsOne(t *testing.T) {
	t.Parallel()
	require.Equal(t, `["/bin/sh", "-c", "npm run migrate && npm start"]`,
		shellForm("npm run migrate && npm start"))
	require.Contains(t, shellForm("sh -c 'echo $PORT'"), "/bin/sh")
}

func TestShellForm_QuotesArgumentsThatNeedIt(t *testing.T) {
	t.Parallel()
	require.Equal(t, `["python", "-m", "uvicorn", "app:app"]`,
		shellForm("python -m uvicorn app:app"))
	require.Contains(t, shellForm(`node "my file.js"`), `"\"my"`)
}

func TestBuildpackNames_ListsEveryOne(t *testing.T) {
	t.Parallel()
	require.Equal(t, []string{"go", "node", "php", "python", "ruby"}, BuildpackNames())
	require.Len(t, buildpacks, len(BuildpackNames()),
		"a buildpack that is not listed cannot be discovered by anybody")
}

func TestQuote_DoesNotHTMLEscape(t *testing.T) {
	t.Parallel()
	// The default encoder turns & < and > into \u0026 and friends. That is
	// correct JSON and a terrible Dockerfile: it is what somebody reads when
	// they open the generated file to find out what it runs.
	require.Equal(t, `"a b"`, quote("a b"))
	require.Equal(t, `"say \"hi\""`, quote(`say "hi"`))
	require.Equal(t, `"a && b"`, quote("a && b"))
	require.Equal(t, `"a > b < c"`, quote("a > b < c"))
	require.NotContains(t, quote("a && b"), `\u0026`)
}

func TestMajorFromRange_TakesTheFloorOfARange(t *testing.T) {
	t.Parallel()
	require.Equal(t, "20", majorFromRange(">=20.9.0"))
	require.Equal(t, "22", majorFromRange("^22"))
	require.Equal(t, "18", majorFromRange("18.x"))
	require.Equal(t, "", majorFromRange(""))
	require.Equal(t, "", majorFromRange("latest"))
	require.Equal(t, "", majorFromRange("4"), "a version before Node had a runtime worth targeting")
}

func TestNodeBuildpack_ThePackageManagerIsInTheImageForTheUserThatStarts(t *testing.T) {
	t.Parallel()
	// Started as node, with egress sealed: a pnpm cached under /root is a
	// pnpm the start command downloads again and is refused.
	single := detect(t, mapFS{"package.json": `{"scripts":{"start":"node a.js"}}`, "pnpm-lock.yaml": "x"}, "", "", 0)
	ws := detect(t, workspaceFS(), "apps/web", "", 0)
	nested := detect(t, mapFS{"tools/x/package.json": `{}`, "tools/x/yarn.lock": "x"}, "tools/x", "", 0)
	for name, df := range map[string]string{"single": single.Dockerfile, "workspace": ws.Dockerfile, "nested": nested.Dockerfile} {
		home := strings.Index(df, "ENV COREPACK_HOME=/opt/corepack")
		require.GreaterOrEqual(t, home, 0, name)
		require.Less(t, home, strings.Index(df, " install"), "%s: the install fills the shared copy\n%s", name, df)
		if name != "workspace" {
			runtime := strings.Index(df, "AS runtime")
			require.Greater(t, strings.Index(df, "COPY --from=deps /opt/corepack /opt/corepack"), runtime,
				"%s: the runtime stage carries the copy\n%s", name, df)
		}
	}
}

func TestReaderPHP(t *testing.T) {
	bp, ok := DetectBuildpack(mapFS{"index.php": "<?php", "composer.json": "{}", "vendor/autoload.php": "<?php"}, "", "", 80)
	require.True(t, ok)
	require.Contains(t, bp.Dockerfile, "php:8.3-apache")
}

func TestStartNodeWithPHP(t *testing.T) {
	bp := detect(t, mapFS{"index.php": "<?php", "composer.json": "{}", "vendor/autoload.php": "<?php", "package.json": "{}"}, "", "node server.js", 3000)
	require.Equal(t, "node", bp.Name)
}

func TestReliableManager(t *testing.T) {
	bp := detect(t, mapFS{"package.json": `{"packageManager":"pnpm@10.7.0","engines":{"node":"26"}}`}, "", "", 3000)
	require.Contains(t, bp.Dockerfile, "npm install -g pnpm@10.7.0")
}
func TestReliableInstall(t *testing.T) {
	bp := detect(t, mapFS{"package.json": `{"scripts":{"postinstall":"build/helper.sh ci"}}`, "build/helper.sh": "true", "package-lock.json": "{}"}, "", "", 3000)
	require.Less(t, strings.Index(bp.Dockerfile, "COPY . ."), strings.Index(bp.Dockerfile, "npm ci"))
}
func TestReliablePython(t *testing.T) {
	bp := detect(t, mapFS{"pyproject.toml": "[project]\ndynamic=['version']", "pkg/__init__.py": "x=1"}, "", "", 8000)
	require.Less(t, strings.Index(bp.Dockerfile, "COPY . ."), strings.Index(bp.Dockerfile, "pip install"))
}

func TestLastPython(t *testing.T) {
	bp := detect(t, mapFS{"api/main.py": "", "api/requirements.txt": "", "api/pyproject.toml": "[project]"}, "api", "python api/main.py", 8000)
	require.NotContains(t, bp.Dockerfile, "WORKDIR /app/api")
	require.Contains(t, bp.Dockerfile, `CMD ["python", "api/main.py"]`)
}
func TestLastVersion(t *testing.T) {
	member := detect(t, mapFS{"package.json": `{"workspaces":["app"],"engines":{"node":"26"},"packageManager":"pnpm@12.4.1"}`, "app/package.json": "{}", "pnpm-lock.yaml": ""}, "app", "", 3000)
	require.Contains(t, member.Dockerfile, "FROM node:26-")
	require.Contains(t, member.Dockerfile, "npm install -g pnpm@12.4.1")

	for _, files := range []mapFS{
		{"package.json": `{"engines":{"node":">22 <25"},"packageManager":"pnpm@10.7.0"}`, ".nvmrc": "18"},
		{"package.json": "{}", ".node-version": "24.1.0"},
		{"package.json": "{}", ".tool-versions": "python 3.11\nnodejs 24.1.0\n"},
		{"package.json": `{"volta":{"node":"24.2.0"}}`},
	} {
		require.Contains(t, detect(t, files, "", "", 3000).Dockerfile, "FROM node:24-")
	}
}

func TestLocalPnpmSettings(t *testing.T) {
	files := mapFS{
		"package.json":            `{"packageManager":"yarn@1.22.22"}`,
		"yarn.lock":               "",
		"api/package.json":        `{"packageManager":"pnpm@10.7.0+sha512.abc"}`,
		"api/pnpm-lock.yaml":      "lockfileVersion: '9.0'",
		"api/pnpm-workspace.yaml": "allowBuilds:\n  esbuild: true",
		"api/.npmrc":              "auto-install-peers=false",
	}
	df := detect(t, files, "api", "", 0).Dockerfile
	require.Contains(t, df, "COPY api/package.json api/pnpm-lock.yaml api/.npmrc api/pnpm-workspace.yaml ./\nRUN mkdir -p node_modules && pnpm install")
	require.Contains(t, df, "RUN npm install -g pnpm@10.7.0 --prefix /opt/corepack")
	require.Equal(t, 2, strings.Count(df, "ENV PATH=/opt/corepack/bin:$PATH"))
	files["api/package.json"] = "{}"
	require.Contains(t, detect(t, files, "api", "", 0).Dockerfile, "npm install -g pnpm@10 ")
	files["api/pnpm-lock.yaml"] += "\n    packageManagerDependencies:\n      pnpm:\n        specifier: 12.4.2\n"
	require.Contains(t, detect(t, files, "api", "", 0).Dockerfile, "npm install -g pnpm@12.4.2 ")
}

func TestPnpmServiceInstall(t *testing.T) {
	files := workspaceFS()
	files["pnpm-lock.yaml"] = "lockfileVersion: '9.0'"
	df := detect(t, files, "apps/web", "", 0).Dockerfile
	require.Contains(t, df, "COPY --chown=node:node . .\nUSER node\nRUN pnpm install --frozen-lockfile\n")
	require.Contains(t, df, `RUN pnpm --filter "@argus/web..." run build`)
}

func TestRootWorkspaceInstall(t *testing.T) {
	df := detect(t, workspaceFS(), "", "", 0).Dockerfile
	require.Contains(t, df, "COPY . .\nRUN mkdir -p /app/node_modules && pnpm install")
	require.Contains(t, df, "COPY --from=deps /app /app")
}

func TestBuildTools(t *testing.T) {
	files := mapFS{"package.json": pkgWithBuild, "package-lock.json": "{}", ".npmrc": "omit=dev"}
	require.Contains(t, detect(t, files, "", "", 0).Dockerfile, "npm ci --include=dev")
	files["package.json"] = "{}"
	require.NotContains(t, detect(t, files, "", "", 0).Dockerfile, "--include=dev")
}

func TestKeepInstallOutputs(t *testing.T) {
	for _, dir := range []string{"", "site"} {
		files := mapFS{
			at(dir, "package.json"):      `{"scripts":{"postinstall":"cd ui && npm ci","build":"cd ui && npm run build"}}`,
			at(dir, "package-lock.json"): "{}",
		}
		df := detect(t, files, dir, "", 0).Dockerfile
		require.Contains(t, df, "COPY --from=deps /app /app")
		require.Less(t, strings.Index(df, "COPY --from=deps /app /app"), strings.Index(df, "RUN npm run build"))
	}
}

func TestWorkspaceNode(t *testing.T) {
	files := workspaceFS()
	files["package.json"] = `{"engines":{"node":">=22.18"}}`
	files["apps/web/package.json"] = `{"engines":{"node":"18 || >=20"}}`
	require.Contains(t, detect(t, files, "apps/web", "", 0).Dockerfile, "FROM node:22-")
	files["apps/web/package-lock.json"] = "{}"
	require.Contains(t, detect(t, files, "apps/web", "", 0).Dockerfile, "FROM node:18-")
}

func TestIndependentNodeVersion(t *testing.T) {
	files := mapFS{
		"package.json":          `{"engines":{"node":"18"}}`,
		"api/package-lock.json": "{}",
		"api/.nvmrc":            "22",
		"api/package.json":      `{"scripts":{"build":"node build.js"}}`,
		"api/build.js":          "require('node:sqlite')",
	}
	require.Equal(t, 2, strings.Count(detect(t, files, "api", "", 0).Dockerfile, "FROM node:22-"))
	files["package.json"] = `{"workspaces":["api"],"engines":{"node":"18"}}`
	require.Contains(t, detect(t, files, "api", "", 0).Dockerfile, "FROM node:22-")
	files["package.json"] = `{"volta":{"node":"18"}}`
	files[".nvmrc"] = "18"
	delete(files, "api/.nvmrc")
	require.Contains(t, detect(t, files, "api", "", 0).Dockerfile, "FROM node:18-")
	files["api/.node-version"] = "24"
	require.Contains(t, detect(t, files, "api", "", 0).Dockerfile, "FROM node:24-")
	delete(files, "api/package-lock.json")
	files["package.json"] = `{"workspaces":["other/*"],"engines":{"node":"18"}}`
	require.Contains(t, detect(t, files, "api", "", 0).Dockerfile, "FROM node:24-")
}

func TestNodeEngineChoices(t *testing.T) {
	for spec, want := range map[string]string{
		">20.0.0 <21": "20", "18": "18", ">=18": "18", "^20.9": "20",
		"18.x || 20.x": "18", "lts/*": "22", ">=20 <23": "20", "20.11.1": "20", "": "22",
		"<=20.x": "20", ">= 18 < 21": "18", ">= 20.0.0 < 21": "20", "16 - 18": "16", ">=18 <=20.x": "18", "20.x.x": "20", "20.*": "20",
		">=18 !=19": "18", "<23": "20",
		">=14": "20", ">= 12.0.0": "20", "^ 20.9": "20", ">= v12 < 23": "20", "14 || 16 || 18 || >= 20.4.0": "16", ">=10 <13": "12", "14": "14", "^14 || ^12": "14",
	} {
		t.Run(spec, func(t *testing.T) {
			files := mapFS{"package.json": "{}", ".npmrc": "engine-strict=true"}
			if spec != "" {
				files["package.json"] = `{"engines":{"node":"` + spec + `"}}`
			}
			require.Equal(t, 2, strings.Count(detect(t, files, "", "", 0).Dockerfile, "FROM node:"+want+"-"))
		})
	}
}

func TestOldNodeUsesAnImageThatExists(t *testing.T) {
	for major, image := range map[string]string{
		"10": "node:10-buster-slim", "12": "node:12-bullseye-slim", "14": "node:14-bullseye-slim",
		"16": "node:16-bookworm-slim", "26": "node:26-bookworm-slim",
	} {
		files := mapFS{"package.json": `{"engines":{"node":"` + major + `"},"scripts":{"start":"node s.js"}}`}
		require.Equal(t, 2, strings.Count(detect(t, files, "", "", 0).Dockerfile, "FROM "+image+" "), major)
	}
}

func TestWorkspaceNodeConflict(t *testing.T) {
	files := workspaceFS()
	files["package.json"] = `{"engines":{"node":"18"}}`
	files["apps/web/package.json"] = `{"engines":{"node":"22"}}`
	bp := detect(t, files, "apps/web", "", 0)
	require.Contains(t, bp.Dockerfile, "FROM node:22-")
	require.Contains(t, bp.Why, "The Node versions do not overlap")
}

func TestNodeBuildpack_RuntimeCanCreateData(t *testing.T) {
	for _, files := range []mapFS{
		{"package.json": `{"scripts":{"build":"vite build","start":"node app.js"}}`},
		{"package.json": `{"scripts":{"postinstall":"node install.js","start":"node app.js"}}`},
	} {
		df := detect(t, files, "", "", 8000).Dockerfile
		require.Contains(t, df, "RUN chown node:node /app\nUSER node\nCMD ")
		require.NotContains(t, df, "chown -R")
		require.Greater(t, strings.Index(df, "RUN chown"), strings.LastIndex(df, "COPY "))
	}
}
