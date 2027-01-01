package env

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/detect"
)

func TestFirstStartIgnoredDockerfile(t *testing.T) {
	var seen build.Request
	o, _ := parallelOrchestrator(t, parallelManifest("web")+"    build: { strategy: dockerfile, dockerfile: web/Dockerfile }\n", 1, false, func(_ context.Context, req build.Request) (build.Result, error) {
		seen = req
		return build.Result{ImageRef: "test"}, nil
	})
	require.NoError(t, os.WriteFile(filepath.Join(o.opts.Root, ".dockerignore"), []byte("web/\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(o.opts.Root, "web", "other"), []byte("ignored"), 0600))
	_, _, _, err := o.buildServices(t.Context(), &session{}, nil, nil)
	require.NoError(t, err)
	require.False(t, seen.Context.Has("web/other"))
	require.Equal(t, "FROM scratch\n", seen.Dockerfile)
}

func TestFirstStartIgnoredLink(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "instructions"), []byte("FROM scratch\n"), 0600))
	require.NoError(t, os.Symlink("instructions", filepath.Join(root, "Dockerfile")))
	ig, err := build.ParseIgnore(strings.NewReader("Dockerfile\n"))
	require.NoError(t, err)
	require.Empty(t, ignoredDockerfile(root, "Dockerfile", ig))
}

func TestReaderDistribution(t *testing.T) {
	var seen build.Request
	o, _ := parallelOrchestrator(t, parallelManifest("web")+"    build: { strategy: dockerfile, dockerfile: web/Dockerfile }\n", 1, false, func(_ context.Context, req build.Request) (build.Result, error) {
		seen = req
		return build.Result{ImageRef: "test"}, nil
	})
	for name, body := range map[string]string{"web/Dockerfile": "# Run npm run build-tools first\nFROM node AS build\nRUN npm ci --omit=dev\n\nCOPY . .\nFROM node AS release\nCOPY --from=build /app /app\n", "package.json": `{"scripts":{"build":"vite build","build-docker":"npm run build && docker build ."}}`, "package-lock.json": "{}"} {
		require.NoError(t, os.WriteFile(filepath.Join(o.opts.Root, name), []byte(body), 0600))
	}
	_, _, _, err := o.buildServices(t.Context(), &session{}, nil, nil)
	require.NoError(t, err)
	require.Empty(t, seen.Dockerfile, "the repository Dockerfile must run unchanged")
}

func TestBuildCopiedGoProgram(t *testing.T) {
	const file = "FROM alpine\nCOPY portal /portal\nUSER nobody\nEXPOSE 8123\nENTRYPOINT [\"/portal\"]\n"
	for _, tc := range []struct {
		name, extra, body string
		build, assets     bool
	}{
		{"embedded", "ui/assets.go", "package ui\nimport \"embed\"\n//go:embed dist/*\nvar FS embed.FS\n", true, true},
		{"no embed", "ui/assets.go", "package ui\n", true, false},
		{"unrelated embed", "main.go", "package main\nfunc main(){}\n", true, false},
		{"two outputs", "main.go", "package main\nimport _ \"example.org/portal/v2/ui\"\nimport \"embed\"\n//go:embed admin/build\nvar FS embed.FS\nfunc main(){}\n", false, false},
		{"multiline setup", "Dockerfile", strings.Replace(file, "COPY portal", "RUN echo one && \\\n    echo two\nCOPY portal", 1), true, true},
		{"other program", "cmd/other/main.go", "package main\nfunc main(){}", false, false},
		{"already built", "portal", "binary", false, false},
		{"another recipe", "Dockerfile.release", file, false, false},
		{"different name", "go.mod", "module example.org/other\ngo 1.24\n", false, false},
		{"library", "main.go", "package portal\n", false, false},
		{"no build script", "ui/package.json", "{}", false, false},
		{"source excluded", ".dockerignore", "main.go\n", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen build.Request
			o, _ := parallelOrchestrator(t, "version: 1\nname: portal\nservices:\n  - name: portal\n    kind: web\n    port: 8123\n    path: .\n    build: {strategy: dockerfile, dockerfile: Dockerfile}\n", 1, false, func(_ context.Context, req build.Request) (build.Result, error) {
				seen = req
				return build.Result{ImageRef: "test"}, nil
			})
			files := map[string]string{
				"Dockerfile":           file,
				"go.mod":               "module example.org/portal/v2\ngo 1.24\n",
				"main.go":              "package main\nimport _ \"example.org/portal/v2/ui\"\nfunc main(){}\n",
				"ui/package.json":      `{"scripts":{"build":"vite build"}}`,
				"ui/package-lock.json": "{}",
				"ui/assets.go":         "package ui\nimport \"embed\"\n//go:embed dist/*\nvar FS embed.FS\n",
				".env":                 "PRIVATE=test",
			}
			if tc.extra != "" {
				files[tc.extra] = tc.body
			}
			for name, body := range files {
				p := filepath.Join(o.opts.Root, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0755))
				require.NoError(t, os.WriteFile(p, []byte(body), 0600))
			}
			_, _, _, err := o.buildServices(t.Context(), &session{}, nil, nil)
			require.NoError(t, err)
			df := seen.Dockerfile
			if !tc.build {
				require.Empty(t, df)
				require.Equal(t, "Dockerfile", seen.DockerfilePath)
				return
			}
			require.Contains(t, df, "FROM golang:1.24 ")
			require.Contains(t, df, "go build -trimpath -o /out/portal .")
			require.True(t, strings.HasSuffix(df, strings.Replace(files["Dockerfile"], "COPY portal", "COPY --from=af-go /out/portal", 1)), df)
			require.False(t, seen.Context.Has(".env"))
			if tc.assets {
				require.Contains(t, df, "npm ci")
				require.Contains(t, df, "npm run build")
				require.Contains(t, df, "COPY --from=runtime /app/ui/dist /src/ui/dist")
				require.Less(t, strings.Index(df, "npm run build"), strings.Index(df, "go build"))
			} else {
				require.NotContains(t, df, "npm")
			}
		})
	}
}

func TestGoReleaseContext(t *testing.T) {
	const packaging = "*\n!docker/*\n!healthcheck.sh\n!docker_config.json\n!portal\n"
	for _, tc := range []struct {
		name, ignore string
		want         bool
	}{
		{"packaged binary", packaging, true},
		{"explicit exclusion", packaging + "main.go\n", false},
		{"other artifact", strings.Replace(packaging, "!portal", "!other", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			const runtime = "FROM alpine:latest\nRUN apk add curl \\\n  jq\nCOPY healthcheck.sh /healthcheck.sh\nEXPOSE 80\nCOPY docker_config.json /.portal.json\nCOPY portal /portal\nENTRYPOINT [ \"/portal\" ]\n"
			files := map[string]string{
				"Dockerfile":            runtime,
				"Dockerfile.s6":         "FROM alpine\nCOPY portal /usr/bin/portal\n",
				"Dockerfile.s6.aarch64": "FROM alpine\nCOPY portal /usr/bin/portal\n",
				"healthcheck.sh":        "exit 0", "docker_config.json": "{}",
				".dockerignore":           tc.ignore,
				"go.mod":                  "module example.org/portal/v2\ngo 1.23\n",
				"go.sum":                  "",
				"main.go":                 "package main\nimport _ \"example.org/portal/v2/cmd\"\nfunc main(){}",
				"cmd/root.go":             "package cmd\nimport _ \"example.org/portal/v2/frontend\"",
				"frontend/assets.go":      "//go:build !dev\n\npackage frontend\nimport \"embed\"\n//go:embed dist/*\nvar assets embed.FS",
				"frontend/package.json":   `{"engines":{"node":">=22.0.0"},"scripts":{"build":"pnpm run typecheck && vite build"},"devDependencies":{"vite":"6"},"packageManager":"pnpm@9.15.4+sha512.123"}`,
				"frontend/pnpm-lock.yaml": "lockfileVersion: '9.0'",
				"frontend/src/app.vue":    "", "frontend/public/index.html": "", "frontend/vite.config.ts": "",
				"private.txt":                        "",
				"unrelated/notes.go":                 "package unrelated",
				".env":                               "",
				"frontend/.npmrc":                    "",
				"frontend/.env.local":                "",
				"frontend/node_modules/foo/index.js": "",
				"frontend/src/private.key":           "",
			}
			for name, body := range files {
				p := filepath.Join(root, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0755))
				require.NoError(t, os.WriteFile(p, []byte(body), 0600))
			}
			result, err := detect.Run(t.Context(), os.DirFS(root), "portal", detect.Options{})
			require.NoError(t, err)
			require.Len(t, result.Draft.Services, 1)
			ig, err := readIgnore(root)
			require.NoError(t, err)
			var seen build.Request
			o, progress := parallelOrchestrator(t, parallelManifest("web"), 1, false, func(_ context.Context, req build.Request) (build.Result, error) {
				seen = req
				return build.Result{ImageRef: "test"}, nil
			})
			_, _, err = o.buildOneFrom(t.Context(), &session{}, root, result.Draft.Services[0], ig, nil)
			require.NoError(t, err)
			require.Equal(t, tc.want, strings.Contains(strings.Join(progress.snapshot(), "\n"), "source files excluded by * in .dockerignore"))
			require.True(t, seen.Context.Has("healthcheck.sh"))
			require.True(t, seen.Context.Has("docker_config.json"))
			require.False(t, seen.Context.Has("private.txt"))
			require.False(t, seen.Context.Has("unrelated/notes.go"))
			if !tc.want {
				require.Equal(t, runtime, seen.Dockerfile)
				require.False(t, seen.Context.Has("main.go"))
				return
			}
			require.Contains(t, seen.Dockerfile, "FROM node:22-")
			require.Contains(t, seen.Dockerfile, "pnpm@9.15.4")
			require.Contains(t, seen.Dockerfile, "FROM golang:1.23 AS af-go")
			require.Contains(t, seen.Dockerfile, strings.Replace(runtime, "COPY portal /portal", "COPY --from=af-go /out/portal /portal", 1))
			for _, p := range []string{"main.go", "go.mod", "go.sum", "cmd/root.go", "frontend/assets.go", "frontend/package.json", "frontend/pnpm-lock.yaml", "frontend/src/app.vue", "frontend/public/index.html", "frontend/vite.config.ts"} {
				require.True(t, seen.Context.Has(p), p)
			}
			for _, p := range []string{".env", "frontend/.npmrc", "frontend/.env.local", "frontend/node_modules/foo/index.js", "frontend/src/private.key", ".dockerignore"} {
				require.False(t, seen.Context.Has(p), p)
			}
		})
	}
}
