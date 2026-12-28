package env

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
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
